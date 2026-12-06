export default defineEventHandler(event => {
	const token = getAPIToken(event);
	if (token === undefined) {
		throw createError({ statusCode: 401, message: 'not signed in' });
	}
	return proxyRequest(event, orchestratorURL(event.path), {
		headers: {
			authorization: `Bearer ${token}`,
			cookie: withoutSessionCookie(getRequestHeader(event, 'cookie')),
		},
	});
});
