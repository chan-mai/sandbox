import { createServer } from 'node:http';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { Admin } from '../../src/admin.js';
import { Client } from '../../src/index.js';

import type { Server } from 'node:http';
import type { AddressInfo } from 'node:net';

const vm = {
	id: 'vm-0123abcd',
	owner: 'bob',
	created_at: '2026-12-05T00:00:00Z',
	state: 'running',
	shape: { vcpus: 2, memory_mib: 2048 },
	image: {},
};

let server: Server;
let base: string;
let requests: { method: string; url: string }[];

beforeEach(async () => {
	requests = [];
	server = createServer((req, res) => {
		requests.push({ method: req.method ?? '', url: req.url ?? '' });
		const path = new URL(req.url ?? '', 'http://x').pathname;
		const json = (code: number, v: unknown) => {
			res.writeHead(code, { 'content-type': 'application/json' });
			res.end(JSON.stringify(v));
		};
		if (path === '/v1/admin/vms') return json(200, [vm]);
		if (path === '/v1/admin/vms/vm-0123abcd') return json(200, vm);
		if (path === '/v1/admin/vms/vm-0123abcd/stop') return json(200, { ...vm, state: 'stopped' });
		if (path === '/v1/admin/vms/vm-0123abcd/access') {
			return json(201, {
				token: 't',
				expires_at: new Date(Date.now() + 3600_000).toISOString(),
				agent_url: `${base}/vms/vm-0123abcd/agent`,
			});
		}
		if (path === '/vms/vm-0123abcd/agent/exec') return json(200, { exit_code: 0, stdout: 'ok', stderr: '' });
		if (path === '/v1/admin/snapshots') return json(200, []);
		if (path === '/v1/admin/vms/vm-0123abcd/egress/logs') return json(200, []);
		if (path === '/v1/admin/egress-policies') return json(200, []);
		if (path === '/v1/admin/vms/vm-0123abcd/egress' || path === '/v1/admin/vms/vm-0123abcd/egress-policy') {
			res.writeHead(204).end();
			return;
		}
		const bob = { name: 'bob', role: 'user', disabled: false, created_at: '2026-01-01T00:00:00Z', passkeys: 1, api_keys: 0 };
		if (path === '/v1/admin/users') return json(200, [bob]);
		if (path === '/v1/admin/users/bob.s') return json(200, { ...bob, name: 'bob.s' });
		if (path === '/v1/admin/api-keys') return json(200, []);
		if (path === '/v1/admin/nodes') {
			return json(200, [{ id: 'node-0000000a', name: 'n1', created_at: '2026-01-01T00:00:00Z', status: 'online' }]);
		}
		if (req.method === 'DELETE') {
			res.writeHead(204).end();
			return;
		}
		if (path === '/v1/me') return json(200, { user: 'alice', role: 'admin', via: 'api_key' });
		json(404, { error: 'not found' });
	});
	await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
	base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterEach(() => {
	server.close();
});

describe('Admin', () => {
	const admin = () => new Admin({ apiURL: base, apiToken: 'sbx_key' });

	it('所有者を指定したVMの一覧取得', async () => {
		const vms = await admin().vms.list({ owner: 'bob' });
		expect(vms.map(v => v.info.owner)).toEqual(['bob']);
		expect(requests[0]?.url).toBe('/v1/admin/vms?owner=bob');
	});

	it('所有者とノードを指定したスナップショットの一覧取得', async () => {
		await admin().snapshots.list({ owner: '', node: 'n2' });
		expect(requests[0]?.url).toBe('/v1/admin/snapshots?owner=&node=n2');
	});

	it('ノード一覧の取得', async () => {
		const nodes = await admin().nodes.list();
		expect(nodes.map(n => `${n.name} ${n.status}`)).toEqual(['n1 online']);
		expect(requests[0]?.url).toBe('/v1/admin/nodes');
	});

	it('他ユーザのVMの操作, アクセストークン取得を/v1/admin経由で実行', async () => {
		const sb = await admin().vms.get('vm-0123abcd');
		await sb.stop();
		const res = await sb.exec('true');
		expect(res.stdout).toBe('ok');
		expect(requests.map(r => `${r.method} ${new URL(r.url, 'http://x').pathname}`)).toEqual([
			'GET /v1/admin/vms/vm-0123abcd',
			'POST /v1/admin/vms/vm-0123abcd/stop',
			'POST /v1/admin/vms/vm-0123abcd/access',
			'POST /vms/vm-0123abcd/agent/exec',
		]);
	});

	it('他ユーザのVMのegressポリシ差し替え, 監査ログ取得', async () => {
		const a = admin();
		await a.vms.updateEgress('vm-0123abcd', { rules: [] });
		expect(await a.vms.egressLogs('vm-0123abcd', { limit: 5 })).toEqual([]);
		await a.vms.attachEgressPolicy('vm-0123abcd', 'deny-all');
		expect(await a.egressPolicies.list({ owner: 'bob' })).toEqual([]);
		expect(requests.map(r => `${r.method} ${r.url}`)).toEqual([
			'PUT /v1/admin/vms/vm-0123abcd/egress',
			'GET /v1/admin/vms/vm-0123abcd/egress/logs?limit=5',
			'PUT /v1/admin/vms/vm-0123abcd/egress-policy',
			'GET /v1/admin/egress-policies?owner=bob',
		]);
	});

	it('スナップショット, ユーザ, APIキーの管理APIのパス', async () => {
		const a = admin();
		await a.snapshots.list();
		await a.snapshots.delete('snap-0000000a');
		await a.users.list();
		expect((await a.users.get('bob.s')).name).toBe('bob.s');
		await a.users.deletePasskey('bob', 'cred/1');
		await a.apiKeys.list({ user: 'bob' });
		await a.apiKeys.revoke('k1');
		expect(requests.map(r => `${r.method} ${r.url}`)).toEqual([
			'GET /v1/admin/snapshots',
			'DELETE /v1/admin/snapshots/snap-0000000a',
			'GET /v1/admin/users',
			'GET /v1/admin/users/bob.s',
			'DELETE /v1/admin/users/bob/passkeys/cred%2F1',
			'GET /v1/admin/api-keys?user=bob',
			'DELETE /v1/admin/api-keys/k1',
		]);
	});
});

describe('Client', () => {
	it('APIキーの所有者とロールの取得', async () => {
		const me = await new Client({ apiURL: base, apiToken: 'sbx_key' }).me();
		expect(me).toEqual({ user: 'alice', role: 'admin', via: 'api_key' });
	});
});
