import type { Session } from '~/utils/passkey';

// undefined: 未取得, null: 未サインイン
export function useAuthSession() {
	return useState<Session | null | undefined>('session', () => undefined);
}

export async function loadSession(): Promise<Session | null> {
	const s = await $fetch<{ authenticated: boolean; user?: string; role?: Session['role'] }>('/api/session');
	const session = s.authenticated && s.user !== undefined && s.role !== undefined ? { user: s.user, role: s.role } : null;
	useAuthSession().value = session;
	return session;
}
