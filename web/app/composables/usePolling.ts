// 非表示タブで定期実行のみ停止
export function usePolling(fn: () => Promise<void>, intervalMs: number): { refresh: () => Promise<void> } {
	let timer: ReturnType<typeof setTimeout> | undefined;
	let stopped = false;

	async function refresh(): Promise<void> {
		clearTimeout(timer);
		await fn().catch(() => undefined);
		if (!stopped) {
			timer = setTimeout(scheduled, intervalMs);
		}
	}

	function scheduled(): void {
		if (document.hidden) {
			timer = setTimeout(scheduled, intervalMs);
			return;
		}
		void refresh();
	}

	function onVisibility(): void {
		if (!document.hidden) {
			void refresh();
		}
	}

	onMounted(() => {
		void refresh();
		document.addEventListener('visibilitychange', onVisibility);
	});
	onBeforeUnmount(() => {
		stopped = true;
		clearTimeout(timer);
		document.removeEventListener('visibilitychange', onVisibility);
	});
	return { refresh };
}
