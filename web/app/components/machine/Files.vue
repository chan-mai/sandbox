<script setup lang="ts">
import type { FileEntry } from '@chan-mai/sandbox';

const props = defineProps<{ vmId: string }>();
const toast = useToast();

const path = ref('/');
const entries = ref<FileEntry[]>();
const loading = ref(false);

const crumbs = computed(() => {
	const parts = path.value.split('/').filter(Boolean);
	return [{ name: '/', path: '/' }, ...parts.map((name, i) => ({ name, path: `/${parts.slice(0, i + 1).join('/')}` }))];
});

const sorted = computed(() =>
	(entries.value ?? []).toSorted((a, b) => Number(b.type === 'directory') - Number(a.type === 'directory') || a.name.localeCompare(b.name)),
);

function join(name: string): string {
	return path.value === '/' ? `/${name}` : `${path.value}/${name}`;
}

async function load(): Promise<void> {
	loading.value = true;
	try {
		entries.value = await agentFetch<FileEntry[]>(props.vmId, '/files', { query: { path: path.value } });
	} catch (err) {
		toast.error(err);
	} finally {
		loading.value = false;
	}
}

async function open(entry: FileEntry): Promise<void> {
	if (entry.type === 'directory') {
		path.value = join(entry.name);
		return;
	}
	try {
		const blob = await agentBlob(props.vmId, '/files', { path: join(entry.name) });
		const a = document.createElement('a');
		a.href = URL.createObjectURL(blob);
		a.download = entry.name;
		a.click();
		URL.revokeObjectURL(a.href);
	} catch (err) {
		toast.error(err);
	}
}

watch(path, load, { immediate: true });
</script>

<template>
	<div class="flex flex-col gap-3">
		<div class="flex items-center gap-1 font-mono">
			<template v-for="(c, i) in crumbs" :key="c.path">
				<span v-if="i > 1" class="text-subtle">/</span>
				<button type="button" class="rounded-md px-1 text-muted hover:bg-raised hover:text-fg" @click="path = c.path">{{ c.name }}</button>
			</template>
			<button
				type="button"
				class="ml-auto grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Reload"
				@click="load"
			>
				<Icon name="lucide:refresh-cw" class="size-3.5" :class="{ 'animate-spin': loading }" />
			</button>
		</div>
		<div class="overflow-hidden rounded-2xl border border-line">
			<table class="w-full border-collapse text-left">
				<tbody>
					<tr
						v-for="e in sorted"
						:key="e.name"
						class="cursor-pointer border-b border-line last:border-0 hover:bg-raised/60"
						@click="open(e)"
					>
						<td class="flex items-center gap-2 px-3 py-2">
							<Icon
								:name="e.type === 'directory' ? 'lucide:folder' : e.type === 'symlink' ? 'lucide:link' : 'lucide:file'"
								class="size-4 shrink-0"
								:class="e.type === 'directory' ? 'text-warn' : 'text-subtle'"
							/>
							<span class="truncate font-mono">{{ e.name }}</span>
						</td>
						<td class="px-3 py-2 text-right font-mono text-muted">{{ e.type === 'directory' ? '' : formatBytes(e.size) }}</td>
						<td class="px-3 py-2 font-mono text-subtle">{{ e.mode }}</td>
						<td class="px-3 py-2 text-right whitespace-nowrap text-muted">{{ formatRelative(e.modified) }}</td>
					</tr>
				</tbody>
			</table>
			<p v-if="entries !== undefined && entries.length === 0" class="px-4 py-8 text-center text-muted">Empty directory.</p>
		</div>
	</div>
</template>
