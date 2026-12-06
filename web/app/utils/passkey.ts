export type Session = { user: string; role: 'admin' | 'user' };

type Challenge = { ceremony: string; options: unknown };

async function getCredential(options: unknown): Promise<PublicKeyCredential> {
	const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(options as PublicKeyCredentialRequestOptionsJSON);
	const cred = await navigator.credentials.get({ publicKey });
	if (!(cred instanceof PublicKeyCredential)) {
		throw new Error('No passkey was selected');
	}
	return cred;
}

async function createCredential(options: unknown): Promise<PublicKeyCredential> {
	const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(options as PublicKeyCredentialCreationOptionsJSON);
	const cred = await navigator.credentials.create({ publicKey });
	if (!(cred instanceof PublicKeyCredential)) {
		throw new Error('Passkey was not created');
	}
	return cred;
}

export async function signInWithPasskey(): Promise<Session> {
	const { ceremony, options } = await $fetch<Challenge>('/v1/auth/passkey/login/options', { method: 'POST' });
	const cred = await getCredential(options);
	return $fetch<Session>('/api/session/login', { method: 'POST', body: { ceremony, credential: cred.toJSON() } });
}

// userなしは招待リンク
export type Enrollment = { user?: string; role: Session['role']; expires_at?: string };

export function getEnrollment(token: string): Promise<Enrollment> {
	return $fetch<Enrollment>('/v1/auth/passkey/enrollment', { method: 'POST', body: { token } });
}

// ユーザ0人時はトークンなしで最初のadminを登録
export async function setupRequired(): Promise<boolean> {
	const { required } = await $fetch<{ required: boolean }>('/v1/auth/setup');
	return required;
}

// 登録リンクのトークンで登録, 完了後はサインイン済み
export async function enrollPasskey(token: string | undefined, user?: string): Promise<Session> {
	const { ceremony, options } = await $fetch<Challenge>('/v1/auth/passkey/enroll/options', { method: 'POST', body: { token, user } });
	const cred = await createCredential(options);
	return $fetch<Session>('/api/session/enroll', { method: 'POST', body: { ceremony, credential: cred.toJSON() } });
}

export async function addPasskey(name: string): Promise<void> {
	const { ceremony, options } = await api<Challenge>('/v1/me/passkeys/options', { method: 'POST' });
	const cred = await createCredential(options);
	await api('/v1/me/passkeys', { method: 'POST', body: { ceremony, credential: cred.toJSON(), name } });
}

// キャンセル時のNotAllowedErrorは表示対象外
export function isPasskeyCancel(err: unknown): boolean {
	return err instanceof DOMException && err.name === 'NotAllowedError';
}
