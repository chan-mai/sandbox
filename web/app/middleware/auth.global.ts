const publicPages = new Set(['/login', '/enroll']);

export default defineNuxtRouteMiddleware(async to => {
	const session = useAuthSession();
	if (session.value === undefined) {
		await loadSession();
	}
	if (publicPages.has(to.path)) {
		return to.path === '/login' && session.value ? navigateTo('/machines') : undefined;
	}
	if (!session.value) {
		return navigateTo('/login');
	}
	if (to.path.startsWith('/admin/') && session.value.role !== 'admin') {
		return navigateTo('/machines');
	}
	return undefined;
});
