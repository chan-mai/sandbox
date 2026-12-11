import type { H3Event } from 'h3';

const safeMethods = new Set(['GET', 'HEAD', 'OPTIONS']);

export default defineEventHandler(event => {
	setResponseHeaders(event, {
		'x-content-type-options': 'nosniff',
		// デスクトップURLのクエリにトークン含む
		'referrer-policy': 'same-origin',
		// デスクトップのiframeは同一オリジン
		'x-frame-options': 'SAMEORIGIN',
		'content-security-policy': "frame-ancestors 'self'; base-uri 'self'; object-src 'none'",
	});
	if (getRequestProtocol(event) === 'https') {
		setResponseHeader(event, 'strict-transport-security', 'max-age=31536000');
	}
	if (!safeMethods.has(event.method) && !sameOrigin(event)) {
		throw createError({ statusCode: 403, message: 'cross-origin request rejected' });
	}
});

// Sec-Fetch-Site非対応時はOrigin, Host比較
function sameOrigin(event: H3Event): boolean {
	const site = getRequestHeader(event, 'sec-fetch-site');
	if (site !== undefined) {
		return site === 'same-origin' || site === 'none';
	}
	const origin = getRequestHeader(event, 'origin');
	if (origin === undefined) {
		return true;
	}
	try {
		return new URL(origin).host === getRequestHost(event, { xForwardedHost: true });
	} catch {
		return false;
	}
}
