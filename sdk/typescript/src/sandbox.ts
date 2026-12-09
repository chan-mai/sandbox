import { Client } from './client.js';
import { Process } from './process.js';
import { Pty } from './pty.js';

import type { ClientOptions } from './client.js';
import type { ProcessOptions } from './process.js';
import type { PtyOptions } from './pty.js';
import type {
	ClickOptions,
	DragOptions,
	CreateOptions,
	EgressLogEntry,
	EgressPolicy,
	ExecOptions,
	ExecResult,
	FileEntry,
	PortPreview,
	RecordingInfo,
	RecordingOptions,
	RestoreOptions,
	SandboxInfo,
	ScreenSize,
	ScreenshotOptions,
	ScrollOptions,
	SnapshotInfo,
} from './types.js';

const accessTTLSeconds = 3600;
// 期限切れ直前の要求失敗回避
const accessRenewMarginMs = 5 * 60 * 1000;
const defaultReadyTimeoutMs = 120_000;

type AccessResponse = {
	token: string;
	expires_at: string;
	desktop_url?: string;
	cdp_url?: string;
	agent_url?: string;
};

export type AccessScope = 'desktop' | 'cdp' | 'agent';

type Access = {
	token: string;
	expiresAt: number;
	url: string;
};

export type SandboxOptions = ClientOptions & { client?: Client };

// admin.tsからの生成用, index.tsから非公開
export let attachSandbox: (client: Client, info: SandboxInfo, apiBase: string) => Sandbox;

export function clientOf(opts: SandboxOptions): Client {
	return opts.client ?? new Client(opts);
}

function readyQuery(timeoutMs: number | undefined): Record<string, string> {
	return { wait: 'ready', timeout: `${timeoutMs ?? defaultReadyTimeoutMs}ms` };
}

export class Sandbox {
	static {
		attachSandbox = (client, info, apiBase) => new Sandbox(client, info, apiBase);
	}

	readonly client: Client;
	info: SandboxInfo;
	// 管理者用は/v1/admin
	readonly #apiBase: string;
	readonly #access = new Map<AccessScope, Access>();
	readonly #accessPending = new Map<AccessScope, Promise<Access>>();

	readonly files: SandboxFiles;
	readonly pty: SandboxPty;
	readonly process: SandboxProcess;
	readonly browser: SandboxBrowser;
	readonly desktop: SandboxDesktop;

	private constructor(client: Client, info: SandboxInfo, apiBase = '/v1') {
		this.client = client;
		this.info = info;
		this.#apiBase = apiBase;
		this.files = new SandboxFiles(this);
		this.pty = new SandboxPty(this);
		this.process = new SandboxProcess(this);
		this.browser = new SandboxBrowser(this);
		this.desktop = new SandboxDesktop(this);
	}

	get id(): string {
		return this.info.id;
	}

	static async create(opts: CreateOptions & SandboxOptions = {}): Promise<Sandbox> {
		const client = clientOf(opts);
		const body: Record<string, unknown> = {};
		if (opts.cpu !== undefined) body.vcpus = opts.cpu;
		if (opts.memory !== undefined) body.memory_mib = opts.memory;
		if (opts.idleTimeout !== undefined) body.idle_timeout = opts.idleTimeout;
		if (opts.name !== undefined) body.name = opts.name;
		if (opts.egress !== undefined) body.egress = opts.egress;
		if (opts.egressPolicy !== undefined) body.egress_policy = opts.egressPolicy;
		if (opts.env !== undefined) body.env = opts.env;
		const info = await client.api<SandboxInfo>('POST', '/v1/vms', body, readyQuery(opts.readyTimeout));
		return new Sandbox(client, info);
	}

	static async restore(snapshotId: string, opts: RestoreOptions & SandboxOptions = {}): Promise<Sandbox> {
		const client = clientOf(opts);
		const body: Record<string, unknown> = {};
		if (opts.idleTimeout !== undefined) body.idle_timeout = opts.idleTimeout;
		if (opts.name !== undefined) body.name = opts.name;
		if (opts.egress !== undefined) body.egress = opts.egress;
		if (opts.egressPolicy !== undefined) body.egress_policy = opts.egressPolicy;
		if (opts.env !== undefined) body.env = opts.env;
		const info = await client.api<SandboxInfo>(
			'POST',
			`/v1/snapshots/${encodeURIComponent(snapshotId)}/restore`,
			body,
			readyQuery(opts.readyTimeout),
		);
		return new Sandbox(client, info);
	}

	static async get(id: string, opts: SandboxOptions = {}): Promise<Sandbox> {
		const client = clientOf(opts);
		return new Sandbox(client, await client.api<SandboxInfo>('GET', `/v1/vms/${encodeURIComponent(id)}`));
	}

	static async list(opts: SandboxOptions = {}): Promise<Sandbox[]> {
		const client = clientOf(opts);
		const infos = await client.api<SandboxInfo[]>('GET', '/v1/vms');
		return infos.map(info => new Sandbox(client, info));
	}

	static async listSnapshots(opts: SandboxOptions = {}): Promise<SnapshotInfo[]> {
		return clientOf(opts).api<SnapshotInfo[]>('GET', '/v1/snapshots');
	}

	static async getSnapshot(snapshotId: string, opts: SandboxOptions = {}): Promise<SnapshotInfo> {
		return clientOf(opts).api<SnapshotInfo>('GET', `/v1/snapshots/${encodeURIComponent(snapshotId)}`);
	}

	static async deleteSnapshot(snapshotId: string, opts: SandboxOptions = {}): Promise<void> {
		await clientOf(opts).api<void>('DELETE', `/v1/snapshots/${encodeURIComponent(snapshotId)}`);
	}

	async refresh(): Promise<SandboxInfo> {
		this.info = await this.client.api<SandboxInfo>('GET', this.path());
		return this.info;
	}

	path(suffix = ''): string {
		return `${this.#apiBase}/vms/${encodeURIComponent(this.id)}${suffix}`;
	}

	// 休止, 停止中はGateway経由の要求で自動起動
	async exec(command: string, opts: ExecOptions = {}): Promise<ExecResult> {
		const res = await this.agent<{
			exit_code: number;
			stdout: string;
			stderr: string;
			stdout_truncated?: boolean;
			stderr_truncated?: boolean;
			timed_out?: boolean;
		}>('POST', '/exec', {
			command,
			cwd: opts.cwd,
			env: opts.env,
			stdin: opts.stdin,
			timeout: opts.timeout === undefined ? undefined : `${opts.timeout}ms`,
		});
		return {
			exitCode: res.exit_code,
			stdout: res.stdout,
			stderr: res.stderr,
			stdoutTruncated: res.stdout_truncated ?? false,
			stderrTruncated: res.stderr_truncated ?? false,
			timedOut: res.timed_out ?? false,
		};
	}

	async exposePort(port: number, opts: { ttlSeconds?: number } = {}): Promise<PortPreview> {
		const res = await this.client.api<{ url: string; token: string; expires_at: string }>(
			'POST',
			this.path(`/ports/${port}/access`),
			undefined,
			{ ttl: `${opts.ttlSeconds ?? accessTTLSeconds}s` },
		);
		return { url: res.url, token: res.token, expiresAt: new Date(res.expires_at) };
	}

	// 空文字で名前削除
	async rename(name: string): Promise<SandboxInfo> {
		this.info = await this.client.api<SandboxInfo>('PATCH', this.path(), { name });
		return this.info;
	}

	// 全体を置換, 実行中のデスクトップアプリには未反映
	async setEnv(env: Record<string, string>): Promise<SandboxInfo> {
		this.info = await this.client.api<SandboxInfo>('PUT', this.path('/env'), { env });
		return this.info;
	}

	// 指定キーのみ更新, nullで削除
	async updateEnv(env: Record<string, string | null>): Promise<SandboxInfo> {
		this.info = await this.client.api<SandboxInfo>('PATCH', this.path('/env'), { env });
		return this.info;
	}

	// 全体を置換, nullで全通信拒否
	async updateEgress(policy: EgressPolicy | null): Promise<void> {
		await this.client.api<void>('PUT', this.path('/egress'), policy);
	}

	// 保存済みポリシ, プリセットのID
	async attachEgressPolicy(policyId: string): Promise<void> {
		await this.client.api<void>('PUT', this.path('/egress-policy'), { policy_id: policyId });
		this.info.egress_policy = policyId;
	}

	// 古い順, limitは1から1000, 省略時100
	async egressLogs(opts: { limit?: number } = {}): Promise<EgressLogEntry[]> {
		return this.client.api<EgressLogEntry[]>(
			'GET',
			this.path('/egress/logs'),
			undefined,
			opts.limit === undefined ? undefined : { limit: String(opts.limit) },
		);
	}

	async snapshot(): Promise<SnapshotInfo> {
		return this.client.api<SnapshotInfo>('POST', this.path('/snapshots'));
	}

	async hibernate(): Promise<SandboxInfo> {
		return this.action('hibernate');
	}

	async start(): Promise<SandboxInfo> {
		return this.action('start');
	}

	async stop(): Promise<SandboxInfo> {
		return this.action('stop');
	}

	async pause(): Promise<SandboxInfo> {
		return this.action('pause');
	}

	async resume(): Promise<SandboxInfo> {
		return this.action('resume');
	}

	async delete(): Promise<void> {
		await this.client.api<void>('DELETE', this.path());
	}

	async [Symbol.asyncDispose](): Promise<void> {
		await this.delete();
	}

	private async action(name: string): Promise<SandboxInfo> {
		this.info = await this.client.api<SandboxInfo>('POST', this.path(`/${name}`));
		return this.info;
	}

	// VM, スコープ単位のアクセストークン, 期限前に再発行
	async access(scope: AccessScope): Promise<Access> {
		const cached = this.#access.get(scope);
		if (cached && cached.expiresAt - Date.now() > accessRenewMarginMs) {
			return cached;
		}
		let pending = this.#accessPending.get(scope);
		if (!pending) {
			pending = this.client
				.api<AccessResponse>('POST', this.path('/access'), undefined, { ttl: `${accessTTLSeconds}s`, scopes: scope })
				.then(res => {
					const url = { desktop: res.desktop_url, cdp: res.cdp_url, agent: res.agent_url }[scope];
					if (url === undefined) throw new Error(`access response has no ${scope} url`);
					const a = { token: res.token, expiresAt: Date.parse(res.expires_at), url };
					this.#access.set(scope, a);
					return a;
				})
				.finally(() => {
					this.#accessPending.delete(scope);
				});
			this.#accessPending.set(scope, pending);
		}
		return pending;
	}

	async agent<T>(method: string, path: string, body?: unknown): Promise<T> {
		const a = await this.access('agent');
		return this.client.request<T>(method, a.url + path, `Bearer ${a.token}`, body);
	}

	async agentRaw(method: string, path: string, body?: BodyInit): Promise<Response> {
		const a = await this.access('agent');
		return this.client.raw(method, a.url + path, `Bearer ${a.token}`, body);
	}
}

function filesQuery(path: string, extra: Record<string, string> = {}): string {
	return '?' + new URLSearchParams({ path, ...extra }).toString();
}

export class SandboxFiles {
	readonly #sb: Sandbox;

	constructor(sb: Sandbox) {
		this.#sb = sb;
	}

	async read(path: string): Promise<Uint8Array> {
		const res = await this.#sb.agentRaw('GET', '/files' + filesQuery(path));
		return new Uint8Array(await res.arrayBuffer());
	}

	async readText(path: string): Promise<string> {
		return new TextDecoder().decode(await this.read(path));
	}

	// 親ディレクトリ自動作成, 一時ファイル経由で置換
	async write(path: string, data: string | Uint8Array<ArrayBuffer>, opts: { mode?: number } = {}): Promise<void> {
		const extra: Record<string, string> = opts.mode === undefined ? {} : { mode: '0' + opts.mode.toString(8) };
		const body = typeof data === 'string' ? new TextEncoder().encode(data) : data;
		await this.#sb.agentRaw('PUT', '/files' + filesQuery(path, extra), body);
	}

	async mkdir(path: string): Promise<void> {
		await this.#sb.agentRaw('PUT', '/files' + filesQuery(path, { type: 'directory' }));
	}

	async list(path: string): Promise<FileEntry[]> {
		return this.#sb.agent<FileEntry[]>('GET', '/files' + filesQuery(path));
	}

	async stat(path: string): Promise<FileEntry> {
		return this.#sb.agent<FileEntry>('GET', '/stat' + filesQuery(path));
	}

	async remove(path: string, opts: { recursive?: boolean } = {}): Promise<void> {
		await this.#sb.agentRaw('DELETE', '/files' + filesQuery(path, opts.recursive ? { recursive: 'true' } : {}));
	}
}

export class SandboxPty {
	readonly #sb: Sandbox;

	constructor(sb: Sandbox) {
		this.#sb = sb;
	}

	// WebSocketのヘッダ指定不可, トークンはクエリで送信
	async create(opts: PtyOptions = {}): Promise<Pty> {
		const a = await this.#sb.access('agent');
		const u = new URL(a.url + '/pty');
		u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
		u.searchParams.set('access_token', a.token);
		if (opts.cols !== undefined) u.searchParams.set('cols', String(opts.cols));
		if (opts.rows !== undefined) u.searchParams.set('rows', String(opts.rows));
		if (opts.cwd !== undefined) u.searchParams.set('cwd', opts.cwd);
		return Pty.open(u.toString());
	}
}

export class SandboxProcess {
	readonly #sb: Sandbox;

	constructor(sb: Sandbox) {
		this.#sb = sb;
	}

	// シェルを介さずargv直接起動
	async spawn(argv: readonly string[], opts: ProcessOptions = {}): Promise<Process> {
		if (argv.length === 0) {
			throw new Error('argv must not be empty');
		}
		const a = await this.#sb.access('agent');
		const u = new URL(a.url + '/process');
		u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
		u.searchParams.set('access_token', a.token);
		for (const arg of argv) u.searchParams.append('argv', arg);
		for (const [k, v] of Object.entries(opts.env ?? {})) u.searchParams.append('env', `${k}=${v}`);
		if (opts.cwd !== undefined) u.searchParams.set('cwd', opts.cwd);
		return Process.open(u.toString());
	}
}

export type CDPEndpoint = {
	url: string;
	headers: Record<string, string>;
};

export class SandboxBrowser {
	readonly #sb: Sandbox;

	constructor(sb: Sandbox) {
		this.#sb = sb;
	}

	async cdpEndpoint(): Promise<CDPEndpoint> {
		const a = await this.#sb.access('cdp');
		return { url: a.url, headers: { authorization: `Bearer ${a.token}` } };
	}

	async connect(): Promise<import('playwright-core').Browser> {
		let pw: typeof import('playwright-core');
		try {
			pw = await import('playwright-core');
		} catch {
			throw new Error('browser.connect() requires the optional peer dependency playwright-core');
		}
		const ep = await this.cdpEndpoint();
		return pw.chromium.connectOverCDP(ep.url, { headers: ep.headers });
	}
}

export class SandboxDesktop {
	readonly #sb: Sandbox;

	constructor(sb: Sandbox) {
		this.#sb = sb;
	}

	// URLにdesktopスコープ限定のアクセストークン含む, ブラウザでそのまま表示可
	async getURL(): Promise<string> {
		return (await this.#sb.access('desktop')).url;
	}

	// PNG
	async screenshot(opts: ScreenshotOptions = {}): Promise<Uint8Array> {
		const params = new URLSearchParams();
		if (opts.stableTimeout !== undefined) {
			params.set('wait', 'stable');
			params.set('timeout', `${opts.stableTimeout}ms`);
		}
		if (opts.region) {
			const { x, y, width, height } = opts.region;
			params.set('region', `${x},${y},${width},${height}`);
		}
		if (opts.width !== undefined) params.set('width', String(opts.width));
		if (opts.format) params.set('format', opts.format);
		if (opts.quality !== undefined) params.set('quality', String(opts.quality));
		const query = params.size ? `?${params}` : '';
		const res = await this.#sb.agentRaw('GET', '/desktop/screenshot' + query);
		return new Uint8Array(await res.arrayBuffer());
	}

	async screenSize(): Promise<ScreenSize> {
		return this.#sb.agent<ScreenSize>('GET', '/desktop/screen');
	}

	async move(pos: { x: number; y: number }): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/move', pos);
	}

	async click(opts: ClickOptions = {}): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/click', opts);
	}

	async scroll(opts: ScrollOptions): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/scroll', opts);
	}

	async drag(opts: DragOptions): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/drag', opts);
	}

	// ASCII文字, 改行, タブのみ, 日本語はIMEで入力
	async type(text: string): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/type', { text });
	}

	// 例: Enter, Ctrl+L, Ctrl+Shift+Tab
	async press(key: string): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/press', { key });
	}

	// 一括入力, クリップボード上書き, keyは貼付けキー(既定Ctrl+V)
	async paste(text: string, opts: { key?: string } = {}): Promise<void> {
		await this.#sb.agent<void>('POST', '/desktop/paste', { text, ...opts });
	}

	async startRecording(opts: RecordingOptions = {}): Promise<Recording> {
		return new Recording(this.#sb, await this.#sb.agent<RecordingInfo>('POST', '/desktop/recordings', opts));
	}

	async listRecordings(): Promise<Recording[]> {
		const infos = await this.#sb.agent<RecordingInfo[]>('GET', '/desktop/recordings');
		return infos.map(info => new Recording(this.#sb, info));
	}

	async getRecording(id: string): Promise<Recording> {
		return new Recording(this.#sb, await this.#sb.agent<RecordingInfo>('GET', recordingPath(id)));
	}
}

function recordingPath(id: string, suffix = ''): string {
	return `/desktop/recordings/${encodeURIComponent(id)}${suffix}`;
}

// 録画ファイルはVM内に保存, 取得はエージェント経由
export class Recording {
	readonly #sb: Sandbox;
	info: RecordingInfo;

	constructor(sb: Sandbox, info: RecordingInfo) {
		this.#sb = sb;
		this.info = info;
	}

	get id(): string {
		return this.info.id;
	}

	get path(): string {
		return this.info.path;
	}

	async refresh(): Promise<RecordingInfo> {
		this.info = await this.#sb.agent<RecordingInfo>('GET', recordingPath(this.id));
		return this.info;
	}

	async stop(): Promise<RecordingInfo> {
		this.info = await this.#sb.agent<RecordingInfo>('POST', recordingPath(this.id, '/stop'));
		return this.info;
	}

	async download(): Promise<Uint8Array> {
		return this.#sb.files.read(this.path);
	}

	// 大きな録画をメモリへ載せず保存する用途
	async stream(): Promise<ReadableStream<Uint8Array>> {
		const res = await this.#sb.agentRaw('GET', '/files' + filesQuery(this.path));
		if (res.body === null) {
			throw new Error('recording response has no body');
		}
		return res.body;
	}

	async delete(): Promise<void> {
		await this.#sb.agent<void>('DELETE', recordingPath(this.id));
	}
}
