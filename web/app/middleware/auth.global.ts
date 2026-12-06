export default defineNuxtRouteMiddleware(async to => {
	const authenticated = useState<boolean | undefined>('authenticated', () => undefined);
	authenticated.value ??= (await $fetch<{ authenticated: boolean }>('/api/session')).authenticated;
	if (to.path === '/login') {
		return authenticated.value ? navigateTo('/machines') : undefined;
	}
	return authenticated.value ? undefined : navigateTo('/login');
});
