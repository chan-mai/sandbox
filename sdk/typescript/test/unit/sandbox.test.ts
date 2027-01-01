import { createServer } from 'node:http';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { Client, EgressPolicies, EgressPresets, Sandbox, SandboxError } from '../../src/index.js';

import type { IncomingMessage, Server } from 'node:http';
import type { AddressInfo } from 'node:net';

type Recorded = {
	method: string;
	url: string;
	authorization: string | undefined;
	body: string;
};

const vm = {
	id: 'vm-0123abcd',
	created_at: '2026-12-05T00:00:00Z',
	state: 'running',
	shape: { vcpus: 4, memory_mib: 4096 },
	image: {},
};

let server: Server;
let base: string;
let requests: Recorded[];
let accessIssued: number;
let accessTTL: number;

async function readBody(req: IncomingMessage): Promise<string> {
	const chunks: Buffer[] = [];
	for await (const c of req) chunks.push(c as Buffer);
	return Buffer.concat(chunks).toString();
}

beforeEach(async () => {
	requests = [];
	accessIssued = 0;
	accessTTL = 3600;
	server = createServer(async (req, res) => {
		const body = await readBody(req);
		requests.push({ method: req.method!, url: req.url!, authorization: req.headers.authorization, body });
		const path = new URL(req.url!, 'http://x').pathname;
		const json = (code: number, v: unknown) => {
			res.writeHead(code, { 'content-type': 'application/json' });
			res.end(JSON.stringify(v));
		};
		if (path === '/v1/vms' && req.method === 'POST') return json(201, vm);
		if (path === '/v1/vms/vm-0123abcd/access') {
			accessIssued++;
			const scope = new URL(req.url!, 'http://x').searchParams.get('scopes') ?? '';
			const token = `${scope}-${accessIssued}`;
			const urls: Record<string, string> = {
				desktop: `${base}/vms/vm-0123abcd/desktop/?access_token=${token}`,
				cdp: `${base}/vms/vm-0123abcd/cdp`,
				agent: `${base}/vms/vm-0123abcd/agent`,
			};
			return json(201, {
				token,
				expires_at: new Date(Date.now() + accessTTL * 1000).toISOString(),
				scopes: [scope],
				[`${scope}_url`]: urls[scope],
			});
		}
		if (path === '/vms/vm-0123abcd/agent/exec') {
			return json(200, { exit_code: 3, stdout: 'out', stderr: 'err', timed_out: true });
		}
		if (path === '/vms/vm-0123abcd/agent/files' && req.method === 'PUT') {
			res.writeHead(204).end();
			return;
		}
		const rec = { id: 'rec-00000000000000aa', path: '/root/rec.mp4', state: 'recording', size: 0 };
		if (path === '/vms/vm-0123abcd/agent/desktop/screenshot') {
			res.writeHead(200, { 'content-type': 'image/png' }).end(Buffer.from([0x89, 0x50, 0x4e, 0x47]));
			return;
		}
		if (path === '/vms/vm-0123abcd/agent/desktop/screen') return json(200, { width: 1920, height: 1080 });
		if (/^\/vms\/vm-0123abcd\/agent\/desktop\/(move|click|scroll|drag|type|press|paste)$/.test(path)) {
			res.writeHead(204).end();
			return;
		}
		if (path === '/vms/vm-0123abcd/agent/desktop/recordings' && req.method === 'POST') return json(201, rec);
		if (path === '/vms/vm-0123abcd/agent/desktop/recordings') return json(200, [rec]);
		if (path === '/vms/vm-0123abcd/agent/desktop/recordings/rec-00000000000000aa/stop') {
			return json(200, { ...rec, state: 'stopped', size: 3 });
		}
		if (path === '/vms/vm-0123abcd/agent/files' && req.method === 'GET') {
			res.writeHead(200).end('mp4');
			return;
		}
		if (path === '/vms/vm-0123abcd/agent/desktop/recordings/rec-00000000000000aa' && req.method === 'DELETE') {
			res.writeHead(204).end();
			return;
		}
		if (path === '/v1/vms/vm-0123abcd/ports/3000/access') {
			return json(201, { url: 'http://p3000-vm-0123abcd.localhost/?access_token=t', token: 't', expires_at: '2026-12-05T01:00:00Z' });
		}
		if (path === '/v1/snapshots' && req.method === 'GET') return json(200, [{ id: 'snap-0000000a' }]);
		if (path === '/v1/snapshots/snap-0000000a/restore' && req.method === 'POST') return json(201, vm);
		if (path === '/v1/snapshots/snap-0000000a' && req.method === 'GET') return json(200, { id: 'snap-0000000a' });
		if (path === '/v1/snapshots/snap-0000000a' && req.method === 'DELETE') {
			res.writeHead(204).end();
			return;
		}
		if (path === '/v1/egress-policies' && req.method === 'GET') {
			return json(200, [{ id: 'deny-all', name: 'Deny all', preset: true, policy: null, vms: [] }]);
		}
		if (path === '/v1/egress-policies' && req.method === 'POST') return json(201, { id: 'egp-0000000a', ...JSON.parse(body), vms: [] });
		if (path === '/v1/egress-policies/egp-0000000a' && req.method === 'PUT') {
			return json(200, { id: 'egp-0000000a', ...JSON.parse(body), vms: [] });
		}
		if (path === '/v1/egress-policies/egp-0000000a' && req.method === 'GET') return json(200, { id: 'egp-0000000a', vms: [] });
		if ((path === '/v1/egress-policies/egp-0000000a' && req.method === 'DELETE') || path === '/v1/vms/vm-0123abcd/egress-policy') {
			res.writeHead(204).end();
			return;
		}
		if (path === '/v1/vms/vm-0123abcd/egress' && req.method === 'PUT') {
			res.writeHead(204).end();
			return;
		}
		if (path === '/v1/vms/vm-0123abcd/egress/logs') {
			return json(200, [
				{ time: '2026-12-07T00:00:00Z', protocol: 'https', host: 'api.github.com', decision: 'allow', credential: 'github' },
			]);
		}
		if (path === '/v1/vms/vm-0123abcd' && req.method === 'PATCH') return json(200, { ...vm, ...JSON.parse(body) });
		if (path === '/v1/vms/vm-0123abcd/env') return json(200, { ...vm, env_keys: Object.keys(JSON.parse(body).env).sort() });
		if (path === '/v1/vms/vm-0123abcd') {
			res.writeHead(204).end();
			return;
		}
		json(400, { error: 'shape 8x4096 is not allowed' });
	});
	await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
	base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterEach(() => {
	server.close();
});

describe('Sandbox', () => {
	const client = () => new Client({ apiURL: base + '/', apiToken: 'api-secret' });

	it('vCPU数, メモリ量, 自動休止時間, 名前, 起動完了待ちを指定して作成', async () => {
		const sb = await Sandbox.create({ client: client(), cpu: 4, memory: 4096, idleTimeout: 300, name: 'dev', readyTimeout: 5000 });
		expect(sb.id).toBe('vm-0123abcd');
		const r = requests[0]!;
		expect(r.url).toBe('/v1/vms?wait=ready&timeout=5000ms');
		expect(r.authorization).toBe('Bearer api-secret');
		expect(JSON.parse(r.body)).toEqual({ vcpus: 4, memory_mib: 4096, idle_timeout: 300, name: 'dev' });
	});

	it('自動休止時間と名前を指定してスナップショットから復元', async () => {
		const sb = await Sandbox.restore('snap-0000000a', { client: client(), idleTimeout: 0, name: 'fork' });
		expect(sb.id).toBe('vm-0123abcd');
		expect(requests[0]?.url).toBe('/v1/snapshots/snap-0000000a/restore?wait=ready&timeout=120000ms');
		expect(JSON.parse(requests[0]?.body ?? '')).toEqual({ idle_timeout: 0, name: 'fork' });
	});

	it('egressポリシを指定して作成, 復元', async () => {
		const egress = {
			rules: [{ host: 'api.github.com', methods: ['GET'], credential: 'github' }, { host: 'registry.npmjs.org' }],
			credentials: { github: { header: 'Authorization', value: 'Bearer t' } },
		};
		await Sandbox.create({ client: client(), egress });
		await Sandbox.restore('snap-0000000a', { client: client(), egress });
		expect(JSON.parse(requests[0]!.body)).toEqual({ egress });
		expect(JSON.parse(requests[1]!.body)).toEqual({ egress });
	});

	it('egressポリシの差し替えと監査ログの取得', async () => {
		const sb = await Sandbox.create({ client: client() });
		await sb.updateEgress({ rules: [{ host: '*' }] });
		await sb.updateEgress(null);
		const logs = await sb.egressLogs({ limit: 10 });
		expect(logs[0]?.credential).toBe('github');
		expect(requests.slice(1).map(r => `${r.method} ${r.url} ${r.body}`)).toEqual([
			'PUT /v1/vms/vm-0123abcd/egress {"rules":[{"host":"*"}]}',
			'PUT /v1/vms/vm-0123abcd/egress null',
			'GET /v1/vms/vm-0123abcd/egress/logs?limit=10 ',
		]);
	});

	it('保存済みポリシの管理, 指定して作成, attach', async () => {
		const policy = { rules: [{ host: 'api.github.com', credential: 'github' }], credentials: { github: { header: 'Authorization' } } };
		expect((await EgressPolicies.list({ client: client() }))[0]?.id).toBe(EgressPresets.denyAll);
		expect((await EgressPolicies.create('gh', policy, { client: client() })).id).toBe('egp-0000000a');
		await EgressPolicies.update('egp-0000000a', 'gh2', policy, { client: client() });
		await EgressPolicies.get('egp-0000000a', { client: client() });
		await EgressPolicies.delete('egp-0000000a', { client: client() });
		const sb = await Sandbox.create({ client: client(), egressPolicy: EgressPresets.allowWeb });
		await Sandbox.restore('snap-0000000a', { client: client(), egressPolicy: 'egp-0000000a' });
		await sb.attachEgressPolicy('egp-0000000a');
		expect(sb.info.egress_policy).toBe('egp-0000000a');
		expect(requests.map(r => `${r.method} ${r.url} ${r.body}`)).toEqual([
			'GET /v1/egress-policies ',
			`POST /v1/egress-policies ${JSON.stringify({ name: 'gh', policy })}`,
			`PUT /v1/egress-policies/egp-0000000a ${JSON.stringify({ name: 'gh2', policy })}`,
			'GET /v1/egress-policies/egp-0000000a ',
			'DELETE /v1/egress-policies/egp-0000000a ',
			'POST /v1/vms?wait=ready&timeout=120000ms {"egress_policy":"allow-web"}',
			'POST /v1/snapshots/snap-0000000a/restore?wait=ready&timeout=120000ms {"egress_policy":"egp-0000000a"}',
			'PUT /v1/vms/vm-0123abcd/egress-policy {"policy_id":"egp-0000000a"}',
		]);
	});

	it('名前を変更してinfoを更新', async () => {
		const sb = await Sandbox.create({ client: client() });
		const info = await sb.rename('web');
		expect(requests.at(-1)).toMatchObject({ method: 'PATCH', url: '/v1/vms/vm-0123abcd' });
		expect(JSON.parse(requests.at(-1)!.body)).toEqual({ name: 'web' });
		expect(info.name).toBe('web');
		expect(sb.info.name).toBe('web');
	});

	it('環境変数を作成時に送信, 更新でenv_keysを反映', async () => {
		const sb = await Sandbox.create({ client: client(), env: { API_TOKEN: 'x' } });
		expect(JSON.parse(requests.at(-1)!.body)).toEqual({ env: { API_TOKEN: 'x' } });
		await Sandbox.restore('snap-0000000a', { client: client(), env: { A: '1' } });
		expect(JSON.parse(requests.at(-1)!.body)).toEqual({ env: { A: '1' } });
		const info = await sb.setEnv({ B: '2', A: '1' });
		expect(requests.at(-1)).toMatchObject({ method: 'PUT', url: '/v1/vms/vm-0123abcd/env' });
		expect(info.env_keys).toEqual(['A', 'B']);
		await sb.updateEnv({ A: null });
		expect(requests.at(-1)).toMatchObject({ method: 'PATCH', url: '/v1/vms/vm-0123abcd/env', body: '{"env":{"A":null}}' });
		expect(sb.info.env_keys).toEqual(['A']);
	});

	it('Agent用アクセストークンを1つ発行して共有', async () => {
		const sb = await Sandbox.create({ client: client() });
		const [a, b] = await Promise.all([sb.exec('true'), sb.exec('true', { timeout: 1500, cwd: '/tmp' })]);
		expect(a).toEqual({ exitCode: 3, stdout: 'out', stderr: 'err', stdoutTruncated: false, stderrTruncated: false, timedOut: true });
		expect(b.exitCode).toBe(3);
		expect(accessIssued).toBe(1);
		const execs = requests.filter(r => r.url.endsWith('/agent/exec'));
		expect(execs.map(r => r.authorization)).toEqual(['Bearer agent-1', 'Bearer agent-1']);
		expect(JSON.parse(execs[1]!.body)).toEqual({ command: 'true', cwd: '/tmp', timeout: '1500ms' });
	});

	it('デスクトップ表示, CDP, Agentごとに別スコープのアクセストークンを発行', async () => {
		const sb = await Sandbox.create({ client: client() });
		const url = await sb.desktop.getURL();
		const cdp = await sb.browser.cdpEndpoint();
		await sb.exec('true');
		const issued = requests.filter(r => r.url.startsWith('/v1/vms/vm-0123abcd/access'));
		expect(issued.map(r => new URL(r.url, 'http://x').searchParams.get('scopes'))).toEqual(['desktop', 'cdp', 'agent']);
		expect(url).toBe(`${base}/vms/vm-0123abcd/desktop/?access_token=desktop-1`);
		expect(cdp).toEqual({ url: `${base}/vms/vm-0123abcd/cdp`, headers: { authorization: 'Bearer cdp-2' } });
		expect(requests.at(-1)!.authorization).toBe('Bearer agent-3');
	});

	it('期限切れ前にアクセストークンを再発行', async () => {
		accessTTL = 60;
		const sb = await Sandbox.create({ client: client() });
		await sb.exec('true');
		await sb.exec('true');
		expect(accessIssued).toBe(2);
	});

	it('ファイル書込み, ポート公開, エラー, 削除の要求と応答の変換', async () => {
		const sb = await Sandbox.create({ client: client() });
		await sb.files.write('/root/a b.txt', 'hi', { mode: 0o600 });
		const put = requests.find(r => r.method === 'PUT')!;
		expect(put.url).toBe('/vms/vm-0123abcd/agent/files?path=%2Froot%2Fa+b.txt&mode=0600');
		expect(put.body).toBe('hi');

		const preview = await sb.exposePort(3000);
		expect(preview.url).toContain('p3000-vm-0123abcd');
		expect(preview.expiresAt.toISOString()).toBe('2026-12-05T01:00:00.000Z');
		expect(requests.at(-1)!.url).toBe('/v1/vms/vm-0123abcd/ports/3000/access?ttl=3600s');

		await expect(sb.snapshot()).rejects.toMatchObject({ status: 400, message: 'shape 8x4096 is not allowed' });
		await expect(sb.snapshot()).rejects.toBeInstanceOf(SandboxError);
		await sb.delete();
		expect(requests.at(-1)!.method).toBe('DELETE');
	});

	it('デスクトップの画面取得, ポインタ操作, キー入力の要求と応答の変換', async () => {
		const sb = await Sandbox.create({ client: client() });
		expect(Array.from(await sb.desktop.screenshot())).toEqual([0x89, 0x50, 0x4e, 0x47]);
		expect(Array.from(await sb.desktop.screenshot({ stableTimeout: 3000 }))).toEqual([0x89, 0x50, 0x4e, 0x47]);
		await sb.desktop.screenshot({ region: { x: 10, y: 20, width: 640, height: 360 }, width: 320, format: 'jpeg', quality: 70 });
		expect(await sb.desktop.screenSize()).toEqual({ width: 1920, height: 1080 });
		await sb.desktop.click({ x: 400, y: 200 });
		await sb.desktop.click({ button: 'right', double: true });
		await sb.desktop.move({ x: 1, y: 2 });
		await sb.desktop.scroll({ dy: 3 });
		await sb.desktop.drag({ from: { x: 10, y: 20 }, to: { x: 30, y: 40 }, button: 'middle' });
		await sb.desktop.type('Hello');
		await sb.desktop.press('Ctrl+L');
		await sb.desktop.paste('日本語', { key: 'Ctrl+Shift+V' });
		const calls = requests.filter(r => r.url.includes('/agent/desktop/'));
		expect(calls.map(r => `${r.method} ${r.url.replace('/vms/vm-0123abcd/agent', '')} ${r.body}`)).toEqual([
			'GET /desktop/screenshot ',
			'GET /desktop/screenshot?wait=stable&timeout=3000ms ',
			'GET /desktop/screenshot?region=10%2C20%2C640%2C360&width=320&format=jpeg&quality=70 ',
			'GET /desktop/screen ',
			'POST /desktop/click {"x":400,"y":200}',
			'POST /desktop/click {"button":"right","double":true}',
			'POST /desktop/move {"x":1,"y":2}',
			'POST /desktop/scroll {"dy":3}',
			'POST /desktop/drag {"from":{"x":10,"y":20},"to":{"x":30,"y":40},"button":"middle"}',
			'POST /desktop/type {"text":"Hello"}',
			'POST /desktop/press {"key":"Ctrl+L"}',
			'POST /desktop/paste {"text":"日本語","key":"Ctrl+Shift+V"}',
		]);
		expect(calls.every(r => r.authorization === 'Bearer agent-1')).toBe(true);
	});

	it('録画の開始, 停止, ダウンロード, 削除', async () => {
		const sb = await Sandbox.create({ client: client() });
		const recording = await sb.desktop.startRecording({ framerate: 10 });
		expect(recording.id).toBe('rec-00000000000000aa');
		expect(JSON.parse(requests.at(-1)!.body)).toEqual({ framerate: 10 });
		expect((await sb.desktop.listRecordings()).map(r => r.info.state)).toEqual(['recording']);
		expect(await recording.stop()).toMatchObject({ state: 'stopped', size: 3 });
		expect(new TextDecoder().decode(await recording.download())).toBe('mp4');
		expect(requests.at(-1)!.url).toBe('/vms/vm-0123abcd/agent/files?path=%2Froot%2Frec.mp4');
		expect(await new Response(await recording.stream()).text()).toBe('mp4');
		await recording.delete();
		expect(requests.at(-1)!.method).toBe('DELETE');
	});

	it('スナップショットの一覧取得, 取得, 削除', async () => {
		const c = client();
		expect((await Sandbox.listSnapshots({ client: c })).map(s => s.id)).toEqual(['snap-0000000a']);
		expect((await Sandbox.getSnapshot('snap-0000000a', { client: c })).id).toBe('snap-0000000a');
		await Sandbox.deleteSnapshot('snap-0000000a', { client: c });
		expect(requests.map(r => `${r.method} ${r.url}`)).toEqual([
			'GET /v1/snapshots',
			'GET /v1/snapshots/snap-0000000a',
			'DELETE /v1/snapshots/snap-0000000a',
		]);
		await expect(Sandbox.getSnapshot('snap-missing', { client: c })).rejects.toMatchObject({ status: 400 });
	});

	it('API URL未指定時に例外', () => {
		delete process.env.SANDBOX_API_URL;
		expect(() => new Client({ apiToken: 'x' })).toThrow(/SANDBOX_API_URL/);
	});
});
