type Upstream = {
	ws: WebSocket;
	// 上流接続前の受信分
	pending: (string | Uint8Array<ArrayBuffer>)[];
};

const upstreams = new Map<string, Upstream>();

// デスクトップ, PTY等のVM内サービス, 認証はアクセストークン
export default defineEventHandler({
	handler: event =>
		proxyRequest(event, orchestratorURL(event.path), {
			streamRequest: true,
			headers: { cookie: withoutSessionCookie(getRequestHeader(event, 'cookie')) },
		}),
	websocket: {
		open(peer) {
			const src = new URL(peer.request.url);
			const target = new URL(orchestratorURL(src.pathname + src.search));
			target.protocol = target.protocol === 'https:' ? 'wss:' : 'ws:';
			const init = {
				headers: {
					cookie: withoutSessionCookie(peer.request.headers.get('cookie')),
					// SelkiesのOrigin, Host一致検査
					origin: new URL(useRuntimeConfig().sandboxApiUrl).origin,
				},
			};
			// undiciのheaders指定, DOM型に定義なし
			const ws = new WebSocket(target, init as unknown as string[]);
			ws.binaryType = 'arraybuffer';
			const up: Upstream = { ws, pending: [] };
			upstreams.set(peer.id, up);
			ws.addEventListener('open', () => {
				for (const data of up.pending) {
					ws.send(data);
				}
				up.pending = [];
			});
			ws.addEventListener('message', ev => {
				peer.send(typeof ev.data === 'string' ? ev.data : new Uint8Array(ev.data as ArrayBuffer));
			});
			ws.addEventListener('close', ev => {
				upstreams.delete(peer.id);
				peer.close(closeCode(ev.code), ev.reason);
			});
			ws.addEventListener('error', () => {
				upstreams.delete(peer.id);
				peer.close(1011, 'upstream error');
			});
			// crossws 0.3のmessageフックはテキスト, バイナリの区別なし
			peer.websocket.addEventListener?.('message', ev => {
				const data = typeof ev.data === 'string' ? ev.data : new Uint8Array(ev.data as Uint8Array);
				if (ws.readyState === WebSocket.OPEN) {
					ws.send(data);
				} else {
					up.pending.push(data);
				}
			});
		},
		close(peer) {
			closeUpstream(peer.id);
		},
		error(peer) {
			closeUpstream(peer.id);
		},
	},
});

function closeUpstream(id: string): void {
	const up = upstreams.get(id);
	upstreams.delete(id);
	up?.ws.close();
}

// 1005, 1006等の送信不可コード
function closeCode(code: number): number {
	return code === 1000 || (code >= 3000 && code <= 4999) ? code : 1000;
}
