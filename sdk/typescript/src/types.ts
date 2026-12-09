export type SandboxState = 'running' | 'paused' | 'stopped' | 'hibernated' | 'unknown';

export type Shape = {
	vcpus: number;
	memory_mib: number;
};

export type ImageInfo = {
	id: string;
	source?: string;
	firecracker_version: string;
	snapshot_format: string;
	kernel_version: string;
	arch: string;
	cpu_template: string;
	registered_at: string;
};

// GET /v1/vms/{id}の応答
export type SandboxInfo = {
	id: string;
	name?: string;
	// 作成したユーザ名
	owner?: string;
	node?: string;
	created_at: string;
	snapshot_id?: string;
	state: SandboxState;
	ready?: boolean;
	shape: Shape;
	idle_timeout?: number;
	image: ImageInfo;
	last_active_at?: string;
	// attach中のポリシID, egressで直接指定時はcustom
	egress_policy?: string;
	// VM単位の環境変数のキー, 値は非公開
	env_keys?: string[];
};

export type SnapshotInfo = {
	id: string;
	vm_id: string;
	owner?: string;
	node?: string;
	created_at: string;
	shape: Shape;
	image: ImageInfo;
};

export type EgressRule = {
	// 完全一致, *.で始まるサブドメイン, *で全ホスト, IPv4アドレス, CIDR
	host: string;
	methods?: string[];
	// *は1セグメント, **は0個以上のセグメント
	path?: string;
	graphql?: {
		operations?: ('query' | 'mutation' | 'subscription')[];
		names?: string[];
	};
	// credentialsのキー, HTTPSのみ付与
	credential?: string;
	// 省略時http/https, portsのみ指定時tcp
	protocol?: 'http' | 'https' | 'tcp' | 'udp' | 'icmp';
	// tcp, udpの宛先, 番号または"60000-60100"
	// tcpの53, 80, 443番, udpの53, 443番不可
	ports?: (number | string)[];
	// icmpのみ, 省略時は全タイプ
	icmp_types?: ICMPType[];
	// 省略時allow, denyはcredential不可
	// protocol, methods, path, graphqlのないdenyは全プロトコルと名前解決を拒否
	action?: 'allow' | 'deny';
};

export type ICMPType =
	| 'echo-reply'
	| 'destination-unreachable'
	| 'source-quench'
	| 'redirect'
	| 'echo-request'
	| 'router-advertisement'
	| 'router-solicitation'
	| 'time-exceeded'
	| 'parameter-problem'
	| 'timestamp-request'
	| 'timestamp-reply'
	| 'info-request'
	| 'info-reply'
	| 'address-mask-request'
	| 'address-mask-reply';

export type EgressCredential = {
	header: string;
	// 保存済みポリシの応答では省略, 更新時の省略で保存済みの値
	value?: string;
};

// 先頭から最初に一致した規則を適用, 一致する規則のない通信は拒否
export type EgressPolicy = {
	rules: EgressRule[];
	credentials?: Record<string, EgressCredential>;
};

export type SavedEgressPolicy = {
	id: string;
	name: string;
	owner?: string;
	preset?: boolean;
	// Deny allはnull
	policy: EgressPolicy | null;
	// attach中のVM ID
	vms: string[];
	created_at?: string;
	updated_at?: string;
};

export type EgressLogEntry = {
	time: string;
	protocol: 'http' | 'https' | 'tls' | 'dns' | 'tcp' | 'udp' | 'icmp';
	host: string;
	// tcp, udpの宛先ポート
	port?: number;
	// HTTPメソッド, DNSの問い合わせ種別, ICMPタイプ
	method?: string;
	path?: string;
	decision: 'allow' | 'deny';
	// 付与したクレデンシャルの名前
	credential?: string;
	status?: number;
	reason?: string;
};

export type CreateOptions = {
	// -shapesで許可した組み合わせのみ
	cpu?: number;
	// MiB
	memory?: number;
	// 秒, 0で自動休止無効, 省略時はorchestrator既定値
	idleTimeout?: number;
	// 64文字以内, 前後の空白不可
	name?: string;
	// 起動完了待ち上限, ミリ秒
	readyTimeout?: number;
	// 省略時は全通信拒否
	egress?: EgressPolicy;
	// プリセット, 保存済みポリシのID, egressと併用不可
	egressPolicy?: string;
	// exec, process, PTY, デスクトップへ設定
	env?: Record<string, string>;
};

export type RestoreOptions = {
	idleTimeout?: number;
	name?: string;
	readyTimeout?: number;
	// スナップショットに未保存, 省略時は全通信拒否
	egress?: EgressPolicy;
	egressPolicy?: string;
	// スナップショットに未保存
	env?: Record<string, string>;
};

export type ExecOptions = {
	cwd?: string;
	env?: Record<string, string>;
	stdin?: string;
	// ミリ秒
	timeout?: number;
};

export type ExecResult = {
	exitCode: number;
	stdout: string;
	stderr: string;
	stdoutTruncated: boolean;
	stderrTruncated: boolean;
	timedOut: boolean;
};

export type FileEntry = {
	name: string;
	path?: string;
	type: 'file' | 'directory' | 'symlink' | 'other';
	size: number;
	mode: string;
	modified: string;
	target?: string;
};

export type PortPreview = {
	url: string;
	token: string;
	expiresAt: Date;
};

export type MouseButton = 'left' | 'middle' | 'right';

// 座標省略時は現在のポインタ位置
export type ClickOptions = {
	x?: number;
	y?: number;
	button?: MouseButton;
	double?: boolean;
};

// 正の値で下, 右方向, 単位はホイールの1ステップ
export type ScrollOptions = {
	x?: number;
	y?: number;
	dx?: number;
	dy?: number;
};

// from省略時は現在位置
export type DragOptions = {
	from?: { x: number; y: number };
	to: { x: number; y: number };
	button?: MouseButton;
};

export type ScreenshotOptions = {
	// ミリ秒, 指定時画面静止までの最長時間, 上限30秒
	stableTimeout?: number;
	// 画面座標, 省略時全画面
	region?: { x: number; y: number; width: number; height: number };
	// 縦横比維持で縮小, 切出し範囲の幅以下
	width?: number;
	format?: 'png' | 'jpeg';
	// 1-100, jpegのみ, 省略時80
	quality?: number;
};

export type ScreenSize = {
	width: number;
	height: number;
};

export type RecordingOptions = {
	// 1から60, 省略時15
	framerate?: number;
};

export type RecordingInfo = {
	id: string;
	// VM内のMP4ファイル
	path: string;
	state: 'recording' | 'stopped';
	size: number;
	started_at?: string;
};

export type Role = 'admin' | 'user';

// GET /v1/meの応答
export type Principal = {
	user: string;
	role: Role;
	via: 'session' | 'api_key';
};

export type APIKeyInfo = {
	id: string;
	user: string;
	name: string;
	created_at: string;
	expires_at?: string;
	last_used_at?: string;
};

export type PasskeyInfo = {
	id: string;
	name: string;
	created_at: string;
	last_used_at?: string;
};

export type UserInfo = {
	name: string;
	role: Role;
	disabled: boolean;
	created_at: string;
	passkeys: number;
	api_keys: number;
};

export type NodeStatus = 'pending' | 'online' | 'offline';

export type NodeCapacity = {
	vcpus: number;
	vcpus_allocated: number;
	memory_mib: number;
	memory_free_mib: number;
	shapes: Shape[];
	vms: number;
	snapshots: number;
};

// GET /v1/admin/nodesの要素
export type NodeInfo = {
	id: string;
	name: string;
	created_at: string;
	// pendingは未参加
	status: NodeStatus;
	connected_at?: string;
	last_seen_at?: string;
	address?: string;
	cert_expires_at?: string;
	version?: string;
	capacity?: NodeCapacity;
};
