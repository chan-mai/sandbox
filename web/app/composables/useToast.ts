export type Toast = {
	id: number;
	kind: 'info' | 'error';
	message: string;
};

let nextID = 0;

export function useToast() {
	const toasts = useState<Toast[]>('toasts', () => []);
	function dismiss(id: number): void {
		toasts.value = toasts.value.filter(t => t.id !== id);
	}
	function push(kind: Toast['kind'], message: string): void {
		const id = nextID++;
		toasts.value = [...toasts.value, { id, kind, message }];
		setTimeout(() => dismiss(id), kind === 'error' ? 8000 : 4000);
	}
	return {
		toasts,
		dismiss,
		info: (message: string) => push('info', message),
		error: (err: unknown) => push('error', errorMessage(err)),
	};
}
