import type { APIKeyInfo, Principal } from './types.js';

export type ClientOptions = {
	// orchestratorのURL, 既定値は環境変数SANDBOX_API_URL
	apiURL?: string;
	// WebUIで発行したAPIキー, 既定値は環境変数SANDBOX_API_TOKEN
	apiToken?: string;
	fetch?: typeof globalThis.fetch;
};

export class SandboxError extends Error {
	readonly status: number;

	constructor(status: number, message: string) {
		super(message);
		this.name = 'SandboxError';
		this.status = status;
	}
}

export class Client {
	readonly apiURL: string;
	readonly #apiToken: string;
	readonly #fetch: typeof globalThis.fetch;

	constructor(opts: ClientOptions = {}) {
		const apiURL = opts.apiURL ?? process.env.SANDBOX_API_URL;
		const apiToken = opts.apiToken ?? process.env.SANDBOX_API_TOKEN;
		if (!apiURL) {
			throw new Error('apiURL or SANDBOX_API_URL is required');
		}
		if (!apiToken) {
			throw new Error('apiToken or SANDBOX_API_TOKEN is required');
		}
		this.apiURL = apiURL.replace(/\/+$/, '');
		this.#apiToken = apiToken;
		this.#fetch = opts.fetch ?? globalThis.fetch;
	}

	// /v1 API呼び出し, 204時はundefined
	async api<T>(method: string, path: string, body?: unknown, query?: Record<string, string>): Promise<T> {
		return this.request<T>(method, this.url(path, query), `Bearer ${this.#apiToken}`, body);
	}

	async me(): Promise<Principal> {
		return this.api<Principal>('GET', '/v1/me');
	}

	// 作成はWebUIのみ
	async listAPIKeys(): Promise<APIKeyInfo[]> {
		return this.api<APIKeyInfo[]>('GET', '/v1/api-keys');
	}

	async deleteAPIKey(id: string): Promise<void> {
		await this.api<void>('DELETE', `/v1/api-keys/${encodeURIComponent(id)}`);
	}

	url(path: string, query?: Record<string, string>): string {
		const u = new URL(this.apiURL + path);
		for (const [k, v] of Object.entries(query ?? {})) {
			u.searchParams.set(k, v);
		}
		return u.toString();
	}

	async request<T>(method: string, url: string, authorization: string, body?: unknown): Promise<T> {
		const res = await this.raw(method, url, authorization, body === undefined ? undefined : JSON.stringify(body), {
			'content-type': 'application/json',
		});
		if (res.status === 204) {
			return undefined as T;
		}
		return (await res.json()) as T;
	}

	async raw(method: string, url: string, authorization: string, body?: BodyInit, headers: Record<string, string> = {}): Promise<Response> {
		const res = await this.#fetch(url, {
			method,
			headers: { authorization, ...headers },
			...(body === undefined ? {} : { body }),
		});
		if (!res.ok) {
			throw new SandboxError(res.status, await errorMessage(res));
		}
		return res;
	}
}

async function errorMessage(res: Response): Promise<string> {
	const text = await res.text();
	try {
		const parsed = JSON.parse(text) as { error?: unknown };
		if (typeof parsed.error === 'string') {
			return parsed.error;
		}
	} catch {
		// JSON以外の本文
	}
	return text || `HTTP ${res.status}`;
}
