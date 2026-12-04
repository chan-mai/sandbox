export type PtyOptions = {
  cols?: number;
  rows?: number;
  cwd?: string;
};

type DataListener = (data: Uint8Array) => void;
type ExitListener = (exitCode: number | null) => void;

// バイナリ: 端末入出力, テキスト: 制御用JSON
export class Pty {
  readonly #ws: WebSocket;
  readonly #data = new Set<DataListener>();
  readonly #exit = new Set<ExitListener>();
  readonly exited: Promise<number | null>;

  private constructor(ws: WebSocket) {
    this.#ws = ws;
    ws.binaryType = "arraybuffer";
    let exitCode: number | null = null;
    ws.addEventListener("message", (ev: MessageEvent) => {
      if (typeof ev.data === "string") {
        const msg = JSON.parse(ev.data) as { type?: string; exit_code?: number };
        if (msg.type === "exit") {
          exitCode = msg.exit_code ?? null;
        }
        return;
      }
      const chunk = new Uint8Array(ev.data as ArrayBuffer);
      for (const fn of this.#data) {
        fn(chunk);
      }
    });
    this.exited = new Promise((resolve) => {
      ws.addEventListener("close", () => {
        for (const fn of this.#exit) {
          fn(exitCode);
        }
        resolve(exitCode);
      });
    });
  }

  static async open(url: string): Promise<Pty> {
    const ws = new WebSocket(url);
    await new Promise<void>((resolve, reject) => {
      ws.addEventListener("open", () => resolve(), { once: true });
      ws.addEventListener("error", () => reject(new Error("pty websocket connection failed")), { once: true });
    });
    return new Pty(ws);
  }

  // 返却関数で登録解除
  onData(fn: DataListener): () => void {
    this.#data.add(fn);
    return () => this.#data.delete(fn);
  }

  onExit(fn: ExitListener): () => void {
    this.#exit.add(fn);
    return () => this.#exit.delete(fn);
  }

  write(data: string | Uint8Array<ArrayBuffer>): void {
    this.#ws.send(typeof data === "string" ? new TextEncoder().encode(data) : data);
  }

  resize(cols: number, rows: number): void {
    this.#ws.send(JSON.stringify({ type: "resize", cols, rows }));
  }

  // シェルへSIGHUP送信
  close(): void {
    this.#ws.close();
  }
}
