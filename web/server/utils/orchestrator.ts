import type { H3Event } from 'h3';

const sessionCookie = 'sandbox_api_token';

export function orchestratorURL(path: string): string {
	return new URL(path, useRuntimeConfig().sandboxApiUrl).toString();
}

export function getAPIToken(event: H3Event): string | undefined {
	return getCookie(event, sessionCookie);
}

export function setAPIToken(event: H3Event, token: string): void {
	setCookie(event, sessionCookie, token, {
		httpOnly: true,
		sameSite: 'strict',
		secure: getRequestProtocol(event) === 'https',
		path: '/',
	});
}

export function clearAPIToken(event: H3Event): void {
	deleteCookie(event, sessionCookie, { path: '/' });
}

// orchestrator, ゲストへのAPIトークン送信防止
export function withoutSessionCookie(cookie: string | null | undefined): string {
	return (cookie ?? '')
		.split(';')
		.map(part => part.trim())
		.filter(part => part !== '' && !part.startsWith(`${sessionCookie}=`))
		.join('; ');
}
