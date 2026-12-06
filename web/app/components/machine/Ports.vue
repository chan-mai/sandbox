<script setup lang="ts">
const props = defineProps<{ vmId: string }>();
const toast = useToast();

type Preview = { port: number; url: string; expiresAt: string };

const port = ref<number>();
const previews = ref<Preview[]>([]);
const pending = ref(false);

async function publish(): Promise<void> {
	const p = port.value;
	if (p === undefined) {
		return;
	}
	pending.value = true;
	try {
		const res = await api<{ url: string; expires_at: string }>(vmPath(props.vmId, `/ports/${p}/access`), {
			method: 'POST',
			query: { ttl: '3600s' },
		});
		previews.value = [{ port: p, url: res.url, expiresAt: res.expires_at }, ...previews.value.filter(v => v.port !== p)];
		port.value = undefined;
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="flex flex-col gap-4">
		<form class="flex items-center gap-2" @submit.prevent="publish">
			<input
				v-model.number="port"
				type="number"
				min="1"
				max="65535"
				required
				placeholder="Port"
				aria-label="Port"
				class="w-32 rounded-xl border border-line bg-canvas px-3 py-1.5 font-mono outline-none focus:border-muted"
			/>
			<AppButton type="submit" icon="lucide:plus" :disabled="pending">Publish port</AppButton>
		</form>
		<ul v-if="previews.length > 0" class="flex flex-col divide-y divide-line rounded-2xl border border-line">
			<li v-for="p in previews" :key="p.port" class="flex items-center gap-4 px-4 py-3">
				<span class="w-14 font-mono">{{ p.port }}</span>
				<a :href="p.url" target="_blank" rel="noopener" class="min-w-0 flex-1 truncate font-mono text-muted hover:text-fg">{{ p.url }}</a>
				<span class="text-subtle">expires {{ formatRelative(p.expiresAt) }}</span>
			</li>
		</ul>
		<p v-else class="rounded-2xl border border-dashed border-line px-4 py-8 text-center text-muted">No published ports.</p>
	</div>
</template>
