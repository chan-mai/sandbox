import type { AccessScope } from '@chan-mai/sandbox';

type AccessResponse = {
	token: string;
	expires_at: string;
	desktop_url?: string;
	agent_url?: string;
};

export type VMAccess = {
	token: string;
	// 同一オリジンのパス, /vms/{id}/...
	path: string;
	expiresAt: number;
};

const ttlSeconds = 3600;
const renewMarginMs = 5 * 60 * 1000;
const cache = new Map<string, Promise<VMAccess>>();

// ホストはorchestrator, Nuxt経由のパスへ変換
function toPath(url: string): string {
	const u = new URL(url);
	return u.pathname + u.search;
}

async function issue(id: string, scope: Exclude<AccessScope, 'cdp'>): Promise<VMAccess> {
	const res = await api<AccessResponse>(vmPath(id, '/access'), {
		method: 'POST',
		query: { ttl: `${ttlSeconds}s`, scopes: scope },
	});
	const url = scope === 'desktop' ? res.desktop_url : res.agent_url;
	if (url === undefined) {
		throw new Error(`access response has no ${scope} url`);
	}
	return { token: res.token, path: toPath(url), expiresAt: Date.parse(res.expires_at) };
}

export async function vmAccess(id: string, scope: Exclude<AccessScope, 'cdp'>): Promise<VMAccess> {
	const key = `${apiBase()}:${id}:${scope}`;
	const cached = cache.get(key);
	if (cached !== undefined) {
		const a = await cached.catch(() => undefined);
		if (a !== undefined && a.expiresAt - Date.now() > renewMarginMs) {
			return a;
		}
	}
	const pending = issue(id, scope);
	cache.set(key, pending);
	pending.catch(() => cache.delete(key));
	return pending;
}

export async function agentFetch<T>(
	id: string,
	path: string,
	opts: { method?: 'GET' | 'POST' | 'PUT' | 'DELETE'; query?: Record<string, string>; body?: BodyInit } = {},
): Promise<T> {
	const a = await vmAccess(id, 'agent');
	return $fetch<T>(a.path + path, { ...opts, headers: { authorization: `Bearer ${a.token}` } });
}

export async function agentBlob(id: string, path: string, query: Record<string, string>): Promise<Blob> {
	const a = await vmAccess(id, 'agent');
	return $fetch<Blob>(a.path + path, { query, responseType: 'blob', headers: { authorization: `Bearer ${a.token}` } });
}
