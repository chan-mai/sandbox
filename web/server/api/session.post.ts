export default defineEventHandler(async event => {
	const body = await readBody<{ token?: unknown } | undefined>(event);
	const token = typeof body?.token === 'string' ? body.token.trim() : '';
	if (token === '') {
		throw createError({ statusCode: 400, message: 'token is required' });
	}
	const res = await fetch(orchestratorURL('/v1/images'), { headers: { authorization: `Bearer ${token}` } }).catch(() => undefined);
	if (res === undefined) {
		throw createError({ statusCode: 502, message: 'orchestrator is unreachable' });
	}
	if (res.status === 401) {
		throw createError({ statusCode: 401, message: 'invalid API token' });
	}
	if (!res.ok) {
		throw createError({ statusCode: 502, message: `orchestrator returned HTTP ${res.status}` });
	}
	setAPIToken(event, token);
	return { authenticated: true };
});
