#!/usr/bin/env python3
import argparse
import asyncio


async def pipe(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
    try:
        while data := await reader.read(65536):
            writer.write(data)
            await writer.drain()
    finally:
        writer.close()


async def handle(client_r, client_w, uds_path: str, port: int) -> None:
    try:
        vm_r, vm_w = await asyncio.open_unix_connection(uds_path)
        vm_w.write(f"CONNECT {port}\n".encode())
        await vm_w.drain()
        ack = await vm_r.readline()
        if not ack.startswith(b"OK "):
            raise ConnectionError(f"vsock handshake failed: {ack!r}")
    except Exception as e:
        print(f"connect error: {e}", flush=True)
        client_w.close()
        return
    await asyncio.gather(pipe(client_r, vm_w), pipe(vm_r, client_w), return_exceptions=True)


async def main() -> None:
    p = argparse.ArgumentParser(description="Forward TCP to a Firecracker vsock port")
    p.add_argument("--uds", default="/var/lib/sandbox/vms/dev/notify.vsock")
    p.add_argument("--vsock-port", type=int, default=9222)
    p.add_argument("--listen", default="127.0.0.1")
    p.add_argument("--listen-port", type=int, default=9222)
    a = p.parse_args()
    server = await asyncio.start_server(
        lambda r, w: handle(r, w, a.uds, a.vsock_port), a.listen, a.listen_port
    )
    print(f"listening on {a.listen}:{a.listen_port} -> {a.uds} port {a.vsock_port}", flush=True)
    async with server:
        await server.serve_forever()


if __name__ == "__main__":
    asyncio.run(main())
