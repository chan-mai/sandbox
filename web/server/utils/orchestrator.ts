import type { H3Event } from 'h3';

const sessionCookie = 'sandbox_session';

export type SessionInfo = { user: string; role: 'admin' | 'user' };

export function orchestratorURL(path: string): string {
	return new URL(path, useRuntimeConfig().sandboxApiUrl).toString();
}

export function getSessionToken(event: H3Event): string | undefined {
	return getCookie(event, sessionCookie);
}

export function setSessionToken(event: H3Event, token: string, expiresAt: string): void {
	setCookie(event, sessionCookie, token, {
		httpOnly: true,
		sameSite: 'strict',
		secure: getRequestProtocol(event) === 'https',
		path: '/',
		expires: new Date(expiresAt),
	});
}

export function clearSessionToken(event: H3Event): void {
	deleteCookie(event, sessionCookie, { path: '/' });
}

// orchestrator, ゲストへのセッショントークン送信防止
export function withoutSessionCookie(cookie: string | null | undefined): string {
	return (cookie ?? '')
		.split(';')
		.map(part => part.trim())
		.filter(part => part !== '' && !part.startsWith(`${sessionCookie}=`))
		.join('; ');
}

// パスキー検証後のセッショントークンをCookieへ保存, ブラウザのJSへ非公開
export async function signIn(event: H3Event, path: '/v1/auth/passkey/login' | '/v1/auth/passkey/enroll'): Promise<SessionInfo> {
	const body = await readRawBody(event);
	const res = await fetch(orchestratorURL(path), {
		method: 'POST',
		headers: { 'content-type': 'application/json' },
		body: body ?? '',
	}).catch(() => undefined);
	if (res === undefined) {
		throw createError({ statusCode: 502, message: 'orchestrator is unreachable' });
	}
	const data = (await res.json().catch(() => ({}))) as {
		token?: string;
		expires_at?: string;
		user?: string;
		role?: SessionInfo['role'];
		error?: string;
	};
	if (!res.ok || data.token === undefined || data.expires_at === undefined || data.user === undefined || data.role === undefined) {
		throw createError({ statusCode: res.ok ? 502 : res.status, message: data.error ?? `orchestrator returned HTTP ${res.status}` });
	}
	setSessionToken(event, data.token, data.expires_at);
	return { user: data.user, role: data.role };
}
