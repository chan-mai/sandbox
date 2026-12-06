// orchestratorの{error}, h3の{message}
export function errorMessage(err: unknown): string {
	if (typeof err === 'object' && err !== null && 'data' in err) {
		const data: unknown = err.data;
		if (typeof data === 'object' && data !== null) {
			if ('error' in data && typeof data.error === 'string') {
				return data.error;
			}
			if ('message' in data && typeof data.message === 'string') {
				return data.message;
			}
		}
	}
	return err instanceof Error ? err.message : String(err);
}

export function errorStatus(err: unknown): number | undefined {
	if (typeof err === 'object' && err !== null && 'statusCode' in err && typeof err.statusCode === 'number') {
		return err.statusCode;
	}
	return undefined;
}

export const api = $fetch.create({
	onResponseError({ response }) {
		if (response.status === 401) {
			useState('authenticated').value = false;
			void navigateTo('/login');
		}
	},
});
