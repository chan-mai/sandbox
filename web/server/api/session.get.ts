export default defineEventHandler(async event => {
	const token = getSessionToken(event);
	if (token === undefined) {
		return { authenticated: false };
	}
	const res = await fetch(orchestratorURL('/v1/me'), { headers: { authorization: `Bearer ${token}` } }).catch(() => undefined);
	if (res === undefined) {
		throw createError({ statusCode: 502, message: 'orchestrator is unreachable' });
	}
	if (res.status === 401) {
		clearSessionToken(event);
		return { authenticated: false };
	}
	if (!res.ok) {
		throw createError({ statusCode: 502, message: `orchestrator returned HTTP ${res.status}` });
	}
	const me = (await res.json()) as SessionInfo;
	return { authenticated: true, user: me.user, role: me.role };
});
