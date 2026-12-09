// 一覧から消えたIDは選択解除
export function useSelection(ids: () => string[]) {
	const selected = ref(new Set<string>());

	watch(ids, list => {
		const present = new Set(list);
		if ([...selected.value].some(id => !present.has(id))) {
			selected.value = new Set([...selected.value].filter(id => present.has(id)));
		}
	});

	const allSelected = computed(() => ids().length > 0 && ids().every(id => selected.value.has(id)));
	const someSelected = computed(() => selected.value.size > 0 && !allSelected.value);

	function toggle(id: string): void {
		const next = new Set(selected.value);
		if (!next.delete(id)) {
			next.add(id);
		}
		selected.value = next;
	}

	function toggleAll(): void {
		selected.value = allSelected.value ? new Set() : new Set(ids());
	}

	function clear(): void {
		selected.value = new Set();
	}

	return { selected, allSelected, someSelected, toggle, toggleAll, clear };
}

// 同時実行数を制限, 成功件数と最初の失敗を返却
export async function runBulk(
	ids: string[],
	fn: (id: string) => Promise<unknown>,
	concurrency = 4,
): Promise<{ ok: number; error?: unknown }> {
	let ok = 0;
	let error: unknown;
	const queue = [...ids];
	const worker = async (): Promise<void> => {
		for (let id = queue.shift(); id !== undefined; id = queue.shift()) {
			try {
				await fn(id);
				ok++;
			} catch (err) {
				error ??= err;
			}
		}
	};
	await Promise.all(Array.from({ length: Math.min(concurrency, ids.length) }, worker));
	return { ok, error };
}
