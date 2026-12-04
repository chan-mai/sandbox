import { createServer, type IncomingMessage, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { Client, Sandbox, SandboxError } from "../../src/index.js";

type Recorded = {
  method: string;
  url: string;
  authorization: string | undefined;
  body: string;
};

const vm = {
  id: "vm-0123abcd",
  created_at: "2026-12-05T00:00:00Z",
  state: "running",
  shape: { vcpus: 4, memory_mib: 4096 },
  image: {},
};

let server: Server;
let base: string;
let requests: Recorded[];
let accessIssued: number;
let accessTTL: number;

async function readBody(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  return Buffer.concat(chunks).toString();
}

beforeEach(async () => {
  requests = [];
  accessIssued = 0;
  accessTTL = 3600;
  server = createServer(async (req, res) => {
    const body = await readBody(req);
    requests.push({ method: req.method!, url: req.url!, authorization: req.headers.authorization, body });
    const path = new URL(req.url!, "http://x").pathname;
    const json = (code: number, v: unknown) => {
      res.writeHead(code, { "content-type": "application/json" });
      res.end(JSON.stringify(v));
    };
    if (path === "/v1/vms" && req.method === "POST") return json(201, vm);
    if (path === "/v1/vms/vm-0123abcd/access") {
      accessIssued++;
      return json(201, {
        token: `access-${accessIssued}`,
        expires_at: new Date(Date.now() + accessTTL * 1000).toISOString(),
        desktop_url: `${base}/vms/vm-0123abcd/desktop/?access_token=access-${accessIssued}`,
        cdp_url: `${base}/vms/vm-0123abcd/cdp`,
        agent_url: `${base}/vms/vm-0123abcd/agent`,
      });
    }
    if (path === "/vms/vm-0123abcd/agent/exec") {
      return json(200, { exit_code: 3, stdout: "out", stderr: "err", timed_out: true });
    }
    if (path === "/vms/vm-0123abcd/agent/files" && req.method === "PUT") {
      res.writeHead(204).end();
      return;
    }
    if (path === "/v1/vms/vm-0123abcd/ports/3000/access") {
      return json(201, { url: "http://p3000-vm-0123abcd.localhost/?access_token=t", token: "t", expires_at: "2026-12-05T01:00:00Z" });
    }
    if (path === "/v1/snapshots" && req.method === "GET") return json(200, [{ id: "snap-0000000a" }]);
    if (path === "/v1/snapshots/snap-0000000a" && req.method === "GET") return json(200, { id: "snap-0000000a" });
    if (path === "/v1/snapshots/snap-0000000a" && req.method === "DELETE") {
      res.writeHead(204).end();
      return;
    }
    if (path === "/v1/vms/vm-0123abcd") {
      res.writeHead(204).end();
      return;
    }
    json(400, { error: "shape 8x4096 is not allowed" });
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterEach(() => {
  server.close();
});

describe("Sandbox", () => {
  const client = () => new Client({ apiURL: base + "/", apiToken: "api-secret" });

  it("vCPU数, メモリ量, 自動休止時間, 起動完了待ちを指定して作成", async () => {
    const sb = await Sandbox.create({ client: client(), cpu: 4, memory: 4096, idleTimeout: 300, readyTimeout: 5000 });
    expect(sb.id).toBe("vm-0123abcd");
    const r = requests[0]!;
    expect(r.url).toBe("/v1/vms?wait=ready&timeout=5000ms");
    expect(r.authorization).toBe("Bearer api-secret");
    expect(JSON.parse(r.body)).toEqual({ vcpus: 4, memory_mib: 4096, idle_timeout: 300 });
  });

  it("Gateway用アクセストークンを1つ発行して共有", async () => {
    const sb = await Sandbox.create({ client: client() });
    const [a, b] = await Promise.all([sb.exec("true"), sb.exec("true", { timeout: 1500, cwd: "/tmp" })]);
    expect(a).toEqual({ exitCode: 3, stdout: "out", stderr: "err", stdoutTruncated: false, stderrTruncated: false, timedOut: true });
    expect(b.exitCode).toBe(3);
    expect(accessIssued).toBe(1);
    const execs = requests.filter((r) => r.url.endsWith("/agent/exec"));
    expect(execs.map((r) => r.authorization)).toEqual(["Bearer access-1", "Bearer access-1"]);
    expect(JSON.parse(execs[1]!.body)).toEqual({ command: "true", cwd: "/tmp", timeout: "1500ms" });
  });

  it("期限切れ前にアクセストークンを再発行", async () => {
    accessTTL = 60;
    const sb = await Sandbox.create({ client: client() });
    await sb.exec("true");
    await sb.exec("true");
    expect(accessIssued).toBe(2);
  });

  it("ファイル書込み, ポート公開, エラー, 削除の要求と応答の変換", async () => {
    const sb = await Sandbox.create({ client: client() });
    await sb.files.write("/root/a b.txt", "hi", { mode: 0o600 });
    const put = requests.find((r) => r.method === "PUT")!;
    expect(put.url).toBe("/vms/vm-0123abcd/agent/files?path=%2Froot%2Fa+b.txt&mode=0600");
    expect(put.body).toBe("hi");

    const preview = await sb.exposePort(3000);
    expect(preview.url).toContain("p3000-vm-0123abcd");
    expect(preview.expiresAt.toISOString()).toBe("2026-12-05T01:00:00.000Z");
    expect(requests.at(-1)!.url).toBe("/v1/vms/vm-0123abcd/ports/3000/access?ttl=3600s");

    await expect(sb.snapshot()).rejects.toMatchObject({ status: 400, message: "shape 8x4096 is not allowed" });
    await expect(sb.snapshot()).rejects.toBeInstanceOf(SandboxError);
    await sb.delete();
    expect(requests.at(-1)!.method).toBe("DELETE");
  });

  it("スナップショットの一覧取得, 取得, 削除", async () => {
    const c = client();
    expect((await Sandbox.listSnapshots({ client: c })).map((s) => s.id)).toEqual(["snap-0000000a"]);
    expect((await Sandbox.getSnapshot("snap-0000000a", { client: c })).id).toBe("snap-0000000a");
    await Sandbox.deleteSnapshot("snap-0000000a", { client: c });
    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual([
      "GET /v1/snapshots",
      "GET /v1/snapshots/snap-0000000a",
      "DELETE /v1/snapshots/snap-0000000a",
    ]);
    await expect(Sandbox.getSnapshot("snap-missing", { client: c })).rejects.toMatchObject({ status: 400 });
  });

  it("API URL未指定時に例外", () => {
    delete process.env.SANDBOX_API_URL;
    expect(() => new Client({ apiToken: "x" })).toThrow(/SANDBOX_API_URL/);
  });
});
