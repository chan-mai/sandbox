import { randomBytes } from 'node:crypto';
import { afterAll, describe, expect, it } from 'vitest';
import { Client, EgressPolicies, EgressPresets, Sandbox, SandboxError } from '../../src/index.js';

import type { EgressPolicy } from '../../src/index.js';

// 要ゲストからのインターネット接続
const client = new Client();
const cleanup: Array<() => Promise<unknown>> = [];
const secret = `sbx-test-${randomBytes(12).toString('hex')}`;

const policy: EgressPolicy = {
	rules: [{ host: 'postman-echo.com', methods: ['GET'], path: '/headers', credential: 'echo' }, { host: 'example.com' }],
	credentials: { echo: { header: 'X-Sandbox-Token', value: secret } },
};

afterAll(async () => {
	for (const fn of cleanup.reverse()) {
		await fn().catch((err: unknown) => {
			if (!(err instanceof SandboxError && err.status === 404)) console.error('cleanup failed', err);
		});
	}
});

describe('egressポリシによる通信制御とクレデンシャル付与', { timeout: 180_000 }, () => {
	let sandbox: Sandbox;
	const sh = async (cmd: string) => sandbox.exec(cmd, { timeout: 30_000 });

	it('ポリシを指定して作成', async () => {
		sandbox = await Sandbox.create({ client, cpu: 2, memory: 2048, egress: policy });
		cleanup.push(() => sandbox.delete());
		expect(sandbox.info.state).toBe('running');
	});

	it('許可したHTTPSリクエストへクレデンシャルを付与, ゲストのCA設定でcurl, Node.js, Pythonから検証成功', async () => {
		const r = await sh('curl -fsS https://postman-echo.com/headers');
		expect(r.exitCode).toBe(0);
		expect(JSON.parse(r.stdout).headers['x-sandbox-token']).toBe(secret);
		const node = await sh(`node -e "fetch('https://example.com/').then(r => console.log(r.status))"`);
		expect(node).toMatchObject({ exitCode: 0, stdout: '200\n' });
		const py = await sh(`python3 -c "import urllib.request; print(urllib.request.urlopen('https://example.com/').status)"`);
		expect(py).toMatchObject({ exitCode: 0, stdout: '200\n' });
	});

	it('条件に一致しないメソッドを403で拒否', async () => {
		const r = await sh(`curl -sS -o /dev/null -w '%{http_code}' -X POST https://postman-echo.com/post`);
		expect(r.stdout).toBe('403');
	});

	it('許可していないホストの名前解決, SSH, 1.1.1.1への直接のDNS, ICMPを拒否', async () => {
		const dns = await sh('dig +short +time=3 +tries=1 example.org; dig +time=3 +tries=1 example.org | grep -o "status: [A-Z]*"');
		expect(dns.stdout).toContain('status: NXDOMAIN');
		for (const cmd of [
			'curl -sS -m 10 https://example.org/',
			'nc -z -w 5 140.82.112.3 22',
			'dig +time=3 +tries=1 @1.1.1.1 example.com',
			'dig +time=3 +tries=1 +tcp @1.1.1.1 example.com',
			'ping -c 1 -W 3 1.1.1.1',
		]) {
			const r = await sh(cmd);
			expect(r.exitCode, `${cmd}\n${r.stdout}${r.stderr}`).not.toBe(0);
		}
	});

	it('監査ログへ判定を記録, クレデンシャルの値は記録しない', async () => {
		const logs = await sandbox.egressLogs({ limit: 1000 });
		expect(logs.some(l => l.host === 'postman-echo.com' && l.decision === 'allow' && l.credential === 'echo')).toBe(true);
		expect(logs.some(l => l.host === 'postman-echo.com' && l.method === 'POST' && l.decision === 'deny')).toBe(true);
		expect(logs.some(l => l.protocol === 'dns' && l.host === 'example.org' && l.decision === 'deny')).toBe(true);
		expect(JSON.stringify(logs)).not.toContain(secret);
	});

	it('ポリシの差し替えを即時反映, nullで全通信拒否', async () => {
		await sandbox.updateEgress({ rules: [{ host: 'example.org' }] });
		expect((await sh('curl -fsS -o /dev/null https://example.org/')).exitCode).toBe(0);
		expect((await sh('curl -sS -m 10 -o /dev/null https://example.com/')).exitCode).not.toBe(0);
		await sandbox.updateEgress(null);
		expect((await sh('curl -sS -m 10 -o /dev/null https://example.org/')).exitCode).not.toBe(0);
	});

	it('保存済みポリシのattach, 編集の即時反映, 削除でDeny all', async () => {
		const name = `it-${randomBytes(3).toString('hex')}`;
		const saved = await EgressPolicies.create(name, { rules: [{ host: 'example.org' }] }, { client });
		cleanup.push(() => EgressPolicies.delete(saved.id, { client }));
		await sandbox.attachEgressPolicy(saved.id);
		expect((await Sandbox.get(sandbox.id, { client })).info.egress_policy).toBe(saved.id);
		expect((await sh('curl -fsS -o /dev/null https://example.org/')).exitCode).toBe(0);
		expect((await sh('curl -sS -m 10 -o /dev/null https://example.com/')).exitCode).not.toBe(0);

		// valueを省略したクレデンシャルは保存済みの値
		await EgressPolicies.update(saved.id, name, policy, { client });
		const header = { header: 'X-Sandbox-Token' };
		const updated = await EgressPolicies.update(saved.id, name, { rules: policy.rules, credentials: { echo: header } }, { client });
		expect(updated.vms).toEqual([sandbox.id]);
		expect(JSON.stringify(await EgressPolicies.get(saved.id, { client }))).not.toContain(secret);
		const r = await sh('curl -fsS https://postman-echo.com/headers');
		expect(JSON.parse(r.stdout).headers['x-sandbox-token']).toBe(secret);

		await EgressPolicies.delete(saved.id, { client });
		expect((await Sandbox.get(sandbox.id, { client })).info.egress_policy).toBe(EgressPresets.denyAll);
		expect((await sh('curl -sS -m 10 -o /dev/null https://example.com/')).exitCode).not.toBe(0);
		await sandbox.attachEgressPolicy(EgressPresets.allowWeb);
		expect((await sh('curl -fsS -o /dev/null https://example.net/')).exitCode).toBe(0);
	});

	it('HTTPSのみ, TCPのポート範囲, UDP, ICMPのタイプ指定を許可, ポリシ変更で許可を破棄', async () => {
		await sandbox.updateEgress({
			rules: [
				{ host: 'example.com', protocol: 'https' },
				{ host: 'portquiz.net', protocol: 'tcp', ports: ['8000-8100'] },
				{ host: 'time.cloudflare.com', protocol: 'udp', ports: [123] },
				{ host: 'one.one.one.one', protocol: 'icmp', icmp_types: ['echo-request'] },
				{ host: '8.8.4.4', protocol: 'icmp', icmp_types: ['timestamp-request'] },
				{ host: '1.0.0.1', protocol: 'icmp' },
			],
		});
		expect((await sh('curl -fsS -o /dev/null https://example.com/')).exitCode).toBe(0);
		expect((await sh(`curl -sS -o /dev/null -w '%{http_code}' http://example.com/`)).stdout).toBe('403');
		expect((await sh('nc -z -w 5 portquiz.net 8080')).exitCode).toBe(0);
		expect((await sh('nc -z -w 5 portquiz.net 8200')).exitCode).not.toBe(0);
		const ntp = await sh(
			`python3 -c "import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(5); s.sendto(b'\\x1b'+bytes(47), ('time.cloudflare.com', 123)); print(len(s.recv(64)))"`,
		);
		expect(ntp).toMatchObject({ exitCode: 0, stdout: '48\n' });
		expect((await sh('ping -c 1 -W 3 one.one.one.one')).exitCode).toBe(0);
		expect((await sh('ping -c 1 -W 3 1.0.0.1')).exitCode).toBe(0);
		expect((await sh('ping -c 1 -W 3 8.8.8.8')).exitCode).not.toBe(0);
		expect((await sh('ping -c 1 -W 3 8.8.4.4')).exitCode).not.toBe(0);
		await sandbox.updateEgress(null);
		expect((await sh('ping -c 1 -W 3 1.0.0.1')).exitCode).not.toBe(0);
	});

	it('全プロトコルのhostで*, *.で始まるサブドメイン, CIDRを判定', async () => {
		await sandbox.updateEgress({
			rules: [
				{ host: '1.1.1.0/24', protocol: 'https' },
				{ host: '*.cloudflare.com', protocol: 'udp', ports: [123] },
				{ host: '*', protocol: 'tcp', ports: ['8000-8100'] },
				{ host: '1.0.0.0/24', protocol: 'icmp' },
			],
		});
		expect((await sh('curl -fsS -o /dev/null https://1.1.1.1/')).exitCode).toBe(0);
		expect((await sh('curl -sS -m 10 -o /dev/null https://1.0.0.1/')).exitCode).not.toBe(0);
		const ntp = await sh(
			`python3 -c "import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(5); s.sendto(b'\\x1b'+bytes(47), ('time.cloudflare.com', 123)); print(len(s.recv(64)))"`,
		);
		expect(ntp).toMatchObject({ exitCode: 0, stdout: '48\n' });
		expect((await sh('nc -z -w 5 portquiz.net 8080')).exitCode).toBe(0);
		expect((await sh('nc -z -w 5 portquiz.net 8200')).exitCode).not.toBe(0);
		expect((await sh('ping -c 1 -W 3 1.0.0.1')).exitCode).toBe(0);
		expect((await sh('ping -c 1 -W 3 8.8.8.8')).exitCode).not.toBe(0);
		await sandbox.updateEgress(null);
		// nftablesの判定も監査ログへ記録
		const logs = await sandbox.egressLogs({ limit: 1000 });
		expect(logs.some(l => l.protocol === 'icmp' && l.host === '8.8.8.8' && l.method === 'echo-request' && l.decision === 'deny')).toBe(
			true,
		);
		expect(logs.some(l => l.protocol === 'icmp' && l.host === '1.0.0.1' && l.decision === 'allow')).toBe(true);
		expect(logs.some(l => l.protocol === 'tcp' && l.port === 8080 && l.decision === 'allow')).toBe(true);
		expect(logs.some(l => l.protocol === 'tcp' && l.port === 8200 && l.decision === 'deny')).toBe(true);
		expect(logs.some(l => l.protocol === 'udp' && l.port === 123 && l.decision === 'allow')).toBe(true);
	});

	it('スナップショットから復元したVMへポリシとCAを適用', async () => {
		const snap = await sandbox.snapshot();
		cleanup.push(() => Sandbox.deleteSnapshot(snap.id, { client }));
		const fork = await Sandbox.restore(snap.id, { client, idleTimeout: 0, egress: policy });
		cleanup.push(() => fork.delete());
		// CA導入は復元後に非同期で実施
		let r = await fork.exec('curl -fsS https://postman-echo.com/headers');
		for (let i = 0; i < 20 && r.exitCode !== 0; i++) {
			await new Promise(res => setTimeout(res, 1000));
			r = await fork.exec('curl -fsS https://postman-echo.com/headers');
		}
		expect(r.exitCode).toBe(0);
		expect(JSON.parse(r.stdout).headers['x-sandbox-token']).toBe(secret);
	});
});
