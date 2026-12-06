export default defineEventHandler(event => {
	if (getAPIToken(event) === undefined) {
		return { authenticated: false };
	}
	return { authenticated: true, endpoint: new URL(useRuntimeConfig(event).sandboxApiUrl).host };
});
