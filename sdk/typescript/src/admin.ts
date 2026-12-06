import { attachSandbox, clientOf } from './sandbox.js';

import type { Client } from './client.js';
import type { Sandbox, SandboxOptions } from './sandbox.js';
import type { APIKeyInfo, PasskeyInfo, SandboxInfo, SnapshotInfo, UserInfo } from './types.js';

const adminBase = '/v1/admin';

// 空文字は所有者なし
export type OwnerFilter = { owner?: string };

function ownerQuery(filter: OwnerFilter): Record<string, string> | undefined {
	return filter.owner === undefined ? undefined : { owner: filter.owner };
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

	constructor(opts: SandboxOptions = {}) {
		this.client = clientOf(opts);
		this.vms = new AdminVMs(this.client);
		this.snapshots = new AdminSnapshots(this.client);
		this.users = new AdminUsers(this.client);
		this.apiKeys = new AdminAPIKeys(this.client);
	}
}

export class AdminVMs {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: OwnerFilter = {}): Promise<Sandbox[]> {
		const infos = await this.#client.api<SandboxInfo[]>('GET', `${adminBase}/vms`, undefined, ownerQuery(filter));
		return infos.map(info => attachSandbox(this.#client, info, adminBase));
	}

	// 操作, アクセストークンの取得は/v1/admin経由
	async get(id: string): Promise<Sandbox> {
		const info = await this.#client.api<SandboxInfo>('GET', `${adminBase}/vms/${seg(id)}`);
		return attachSandbox(this.#client, info, adminBase);
	}
}

export class AdminSnapshots {
	readonly #client: Client;

	constructor(client: Client) {
		this.#client = client;
	}

	async list(filter: OwnerFilter = {}): Promise<SnapshotInfo[]> {
		return this.#client.api<SnapshotInfo[]>('GET', `${adminBase}/snapshots`, undefined, ownerQuery(filter));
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
