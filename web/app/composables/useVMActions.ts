import type { SandboxInfo, SnapshotInfo } from '@chan-mai/sandbox';

export function useVMActions() {
	const toast = useToast();
	const busy = ref(new Set<string>());

	async function track<T>(id: string, fn: () => Promise<T>): Promise<T | undefined> {
		busy.value = new Set(busy.value).add(id);
		try {
			return await fn();
		} catch (err) {
			toast.error(err);
			return undefined;
		} finally {
			const next = new Set(busy.value);
			next.delete(id);
			busy.value = next;
		}
	}

	return {
		busy,
		run: (id: string, action: VMAction) => track(id, () => api<SandboxInfo>(vmPath(id, `/${action}`), { method: 'POST' })),
		rename: (id: string, name: string) => track(id, () => api<SandboxInfo>(vmPath(id), { method: 'PATCH', body: { name } })),
		snapshot: (id: string) =>
			track(id, async () => {
				const snap = await api<SnapshotInfo>(vmPath(id, '/snapshots'), { method: 'POST' });
				toast.info(`Snapshot ${snap.id} saved`);
				return snap;
			}),
		remove: (id: string) =>
			track(id, async () => {
				await api(vmPath(id), { method: 'DELETE' });
				toast.info(`Machine ${id} deleted`);
				return true;
			}),
	};
}
