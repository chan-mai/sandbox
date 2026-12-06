export default defineEventHandler(async event => {
	const token = getSessionToken(event);
	if (token !== undefined) {
		await fetch(orchestratorURL('/v1/auth/logout'), { method: 'POST', headers: { authorization: `Bearer ${token}` } }).catch(
			() => undefined,
		);
	}
	clearSessionToken(event);
	return { authenticated: false };
});
