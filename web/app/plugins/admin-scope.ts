export default defineNuxtPlugin(() => {
	const router = useRouter();
	setAdminScope(router.currentRoute.value.path.startsWith('/admin/'));
	router.afterEach(to => setAdminScope(to.path.startsWith('/admin/')));
});
