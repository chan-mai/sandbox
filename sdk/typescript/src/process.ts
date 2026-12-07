export type ProcessOptions = {
	cwd?: string;
	env?: Record<string, string>;
};

type DataListener = (data: Uint8Array) => void;

const STDOUT = 1;
const STDERR = 2;

// バイナリ: 識別バイト+出力, テキスト: 制御JSON
export class Process {
	readonly #ws: WebSocket;
	readonly #stdout = new Set<DataListener>();
	readonly #stderr = new Set<DataListener>();
	readonly exited: Promise<number | null>;

	private constructor(ws: WebSocket) {
		this.#ws = ws;
		ws.binaryType = 'arraybuffer';
		let exitCode: number | null = null;
		ws.addEventListener('message', (ev: MessageEvent) => {
			if (typeof ev.data === 'string') {
				const msg = JSON.parse(ev.data) as { type?: string; exit_code?: number };
				if (msg.type === 'exit') {
					exitCode = msg.exit_code ?? null;
				}
				return;
			}
			const frame = new Uint8Array(ev.data as ArrayBuffer);
			const listeners = frame[0] === STDOUT ? this.#stdout : frame[0] === STDERR ? this.#stderr : undefined;
			if (listeners === undefined) {
				return;
			}
			const chunk = frame.subarray(1);
			for (const fn of listeners) {
				fn(chunk);
			}
		});
		this.exited = new Promise(resolve => {
			ws.addEventListener('close', () => resolve(exitCode));
		});
	}

	static async open(url: string): Promise<Process> {
		const ws = new WebSocket(url);
		await new Promise<void>((resolve, reject) => {
			ws.addEventListener('open', () => resolve(), { once: true });
			ws.addEventListener('error', () => reject(new Error('process websocket connection failed')), { once: true });
		});
		return new Process(ws);
	}

	// 返却関数で登録解除
	onStdout(fn: DataListener): () => void {
		this.#stdout.add(fn);
		return () => this.#stdout.delete(fn);
	}

	onStderr(fn: DataListener): () => void {
		this.#stderr.add(fn);
		return () => this.#stderr.delete(fn);
	}

	write(data: string | Uint8Array<ArrayBuffer>): void {
		this.#ws.send(typeof data === 'string' ? new TextEncoder().encode(data) : data);
	}

	closeStdin(): void {
		this.#ws.send(JSON.stringify({ type: 'close_stdin' }));
	}

	// プロセスグループへSIGTERM, 猶予後SIGKILL
	close(): void {
		this.#ws.close();
	}
}
