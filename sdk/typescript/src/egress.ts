import { clientOf } from './sandbox.js';

import type { SandboxOptions } from './sandbox.js';
import type { EgressPolicy, SavedEgressPolicy } from './types.js';

// 全ユーザ共通, 編集不可
export const EgressPresets = {
	denyAll: 'deny-all',
	allowWeb: 'allow-web',
} as const;

const base = '/v1/egress-policies';

function seg(v: string): string {
	return encodeURIComponent(v);
}

// 自分の保存済みポリシ, attach中のVMへ変更を即時反映
export class EgressPolicies {
	// プリセット, 作成順の保存済みポリシ
	static async list(opts: SandboxOptions = {}): Promise<SavedEgressPolicy[]> {
		return clientOf(opts).api<SavedEgressPolicy[]>('GET', base);
	}

	static async get(id: string, opts: SandboxOptions = {}): Promise<SavedEgressPolicy> {
		return clientOf(opts).api<SavedEgressPolicy>('GET', `${base}/${seg(id)}`);
	}

	static async create(name: string, policy: EgressPolicy, opts: SandboxOptions = {}): Promise<SavedEgressPolicy> {
		return clientOf(opts).api<SavedEgressPolicy>('POST', base, { name, policy });
	}

	// 全体を置換, valueを省略したクレデンシャルは保存済みの値
	static async update(id: string, name: string, policy: EgressPolicy, opts: SandboxOptions = {}): Promise<SavedEgressPolicy> {
		return clientOf(opts).api<SavedEgressPolicy>('PUT', `${base}/${seg(id)}`, { name, policy });
	}

	// attach中のVMはDeny allへ切替
	static async delete(id: string, opts: SandboxOptions = {}): Promise<void> {
		await clientOf(opts).api<void>('DELETE', `${base}/${seg(id)}`);
	}
}
