export default defineEventHandler(event => {
	clearAPIToken(event);
	return { authenticated: false };
});
