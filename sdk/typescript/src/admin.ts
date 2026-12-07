import { attachSandbox, clientOf } from './sandbox.js';

import type { Client } from './client.js';
import type { Sandbox, SandboxOptions } from './sandbox.js';
import type {
	APIKeyInfo,
	EgressLogEntry,
	EgressPolicy,
	NodeInfo,
	PasskeyInfo,
	SandboxInfo,
	SavedEgressPolicy,
	SnapshotInfo,
	UserInfo,
} from './types.js';

const adminBase = '/v1/admin';

// ownerの空文字は所有者なし, nodeはノード名
export type OwnerFilter = { owner?: string; node?: string };

function filterQuery(filter: OwnerFilter): Record<string, string> | undefined {
	const q: Record<string, string> = {};
	if (filter.owner !== undefined) q.owner = filter.owner;
	if (filter.node !== undefined) q.node = filter.node;
	return Object.keys(q).length === 0 ? undefined : q;
}

function seg(v: string): string {
	return encodeURIComponent(v);
}

// adminロールのAPIキー限定, 全ユーザのリソースが対象
export class Admin {
	readonly client: Client;
	readonly vms: AdminVMs;
	readonly snapshots: AdminSnapshots;
	readonly users: AdminUsers;
	readonly apiKeys: AdminAPIKeys;
	readonly nodes: AdminNodes;
	readonly egressPolicies: AdminEgressPolicies;

	constructor(opts: SandboxOptions = {}) {
		this.client = clientOf(opts);
		this.vms = new AdminVMs(this.client);
		this.snapshots = new AdminSnapshots(this.client);
		this.users = new AdminUsers(this.client);
		this.apiKeys = new AdminAPIKeys(this.client);
		this.nodes = new AdminNodes(this.client);
		this.egressPolicies = new AdminEgressPolicies(this.client);
	}
}

export class AdminVMs {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: OwnerFilter = {}): Promise<Sandbox[]> {
		const infos = await this.#client.api<SandboxInfo[]>('GET', `${adminBase}/vms`, undefined, filterQuery(filter));
		return infos.map(info => attachSandbox(this.#client, info, adminBase));
	}

	// 操作, アクセストークンの取得は/v1/admin経由
	async get(id: string): Promise<Sandbox> {
		const info = await this.#client.api<SandboxInfo>('GET', `${adminBase}/vms/${seg(id)}`);
		return attachSandbox(this.#client, info, adminBase);
	}

	async updateEgress(id: string, policy: EgressPolicy | null): Promise<void> {
		await this.#client.api<void>('PUT', `${adminBase}/vms/${seg(id)}/egress`, policy);
	}

	// VM所有者の保存済みポリシ, プリセットのID
	async attachEgressPolicy(id: string, policyId: string): Promise<void> {
		await this.#client.api<void>('PUT', `${adminBase}/vms/${seg(id)}/egress-policy`, { policy_id: policyId });
	}

	async egressLogs(id: string, opts: { limit?: number } = {}): Promise<EgressLogEntry[]> {
		return this.#client.api<EgressLogEntry[]>(
			'GET',
			`${adminBase}/vms/${seg(id)}/egress/logs`,
			undefined,
			opts.limit === undefined ? undefined : { limit: String(opts.limit) },
		);
	}
}

export class AdminSnapshots {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: OwnerFilter = {}): Promise<SnapshotInfo[]> {
		return this.#client.api<SnapshotInfo[]>('GET', `${adminBase}/snapshots`, undefined, filterQuery(filter));
	}

	async get(id: string): Promise<SnapshotInfo> {
		return this.#client.api<SnapshotInfo>('GET', `${adminBase}/snapshots/${seg(id)}`);
	}

	async delete(id: string): Promise<void> {
		await this.#client.api<void>('DELETE', `${adminBase}/snapshots/${seg(id)}`);
	}
}

export class AdminUsers {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(): Promise<UserInfo[]> {
		return this.#client.api<UserInfo[]>('GET', `${adminBase}/users`);
	}

	async get(user: string): Promise<UserInfo> {
		return this.#client.api<UserInfo>('GET', `${adminBase}/users/${seg(user)}`);
	}

	async listPasskeys(user: string): Promise<PasskeyInfo[]> {
		return this.#client.api<PasskeyInfo[]>('GET', `${adminBase}/users/${seg(user)}/passkeys`);
	}

	async deletePasskey(user: string, id: string): Promise<void> {
		await this.#client.api<void>('DELETE', `${adminBase}/users/${seg(user)}/passkeys/${seg(id)}`);
	}
}

export class AdminAPIKeys {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: { user?: string } = {}): Promise<APIKeyInfo[]> {
		return this.#client.api<APIKeyInfo[]>(
			'GET',
			`${adminBase}/api-keys`,
			undefined,
			filter.user === undefined ? undefined : { user: filter.user },
		);
	}

	async revoke(id: string): Promise<void> {
		await this.#client.api<void>('DELETE', `${adminBase}/api-keys/${seg(id)}`);
	}
}

// 追加, 削除はWebUIのセッション限定
export class AdminNodes {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(): Promise<NodeInfo[]> {
		return this.#client.api<NodeInfo[]>('GET', `${adminBase}/nodes`);
	}
}

// 参照のみ, プリセットを含む
export class AdminEgressPolicies {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: { owner?: string } = {}): Promise<SavedEgressPolicy[]> {
		return this.#client.api<SavedEgressPolicy[]>(
			'GET',
			`${adminBase}/egress-policies`,
			undefined,
			filter.owner === undefined ? undefined : { owner: filter.owner },
		);
	}
}
