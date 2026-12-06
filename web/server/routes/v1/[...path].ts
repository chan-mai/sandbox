// サインイン前に必要なチャレンジ, 登録リンク情報, 初回登録要否の取得のみ
const publicPaths = new Set([
	'/v1/auth/setup',
	'/v1/auth/passkey/login/options',
	'/v1/auth/passkey/enrollment',
	'/v1/auth/passkey/enroll/options',
]);
// セッショントークンを返すため/api/session経由に限定
const sessionPaths = new Set(['/v1/auth/passkey/login', '/v1/auth/passkey/enroll']);

export default defineEventHandler(event => {
	const path = event.path.split('?')[0] ?? '';
	if (sessionPaths.has(path)) {
		throw createError({ statusCode: 404, message: 'not found' });
	}
	const headers: Record<string, string> = { cookie: withoutSessionCookie(getRequestHeader(event, 'cookie')) };
	if (!publicPaths.has(path)) {
		const token = getSessionToken(event);
		if (token === undefined) {
			throw createError({ statusCode: 401, message: 'not signed in' });
		}
		headers.authorization = `Bearer ${token}`;
	}
	return proxyRequest(event, orchestratorURL(event.path), { headers });
});
