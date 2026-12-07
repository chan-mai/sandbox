<script setup lang="ts">
import type { FileEntry } from '@chan-mai/sandbox';

const props = defineProps<{ vmId: string }>();
const toast = useToast();

type Upload = { file: File; path: string };
type Editing = { path: string; size: number; isNew: boolean };

const path = ref('/');
const entries = ref<FileEntry[]>();
const loading = ref(false);
const editing = ref<Editing>();
const dragDepth = ref(0);
const upload = ref<{ done: number; total: number; name: string }>();
const fileInput = ref<HTMLInputElement>();
const creating = ref<'file' | 'directory'>();
const newName = ref('');
const deleting = ref<FileEntry>();
const deletePending = ref(false);

const crumbs = computed(() => {
	const parts = path.value.split('/').filter(Boolean);
	return [{ name: '/', path: '/' }, ...parts.map((name, i) => ({ name, path: `/${parts.slice(0, i + 1).join('/')}` }))];
});
const parent = computed(() => (path.value === '/' ? undefined : path.value.slice(0, path.value.lastIndexOf('/')) || '/'));

const sorted = computed(() =>
	(entries.value ?? []).toSorted((a, b) => Number(b.type === 'directory') - Number(a.type === 'directory') || a.name.localeCompare(b.name)),
);

function join(dir: string, name: string): string {
	return dir === '/' ? `/${name}` : `${dir}/${name}`;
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

function open(entry: FileEntry): void {
	const p = join(path.value, entry.name);
	if (entry.type === 'directory') {
		path.value = p;
		return;
	}
	editing.value = { path: p, size: entry.size, isNew: false };
}

async function download(entry: FileEntry): Promise<void> {
	try {
		saveBlob(await agentBlob(props.vmId, '/files', { path: join(path.value, entry.name) }), entry.name);
	} catch (err) {
		toast.error(err);
	}
}

async function remove(): Promise<void> {
	const entry = deleting.value;
	if (entry === undefined) {
		return;
	}
	deletePending.value = true;
	try {
		const query: Record<string, string> = { path: join(path.value, entry.name) };
		if (entry.type === 'directory') {
			query.recursive = 'true';
		}
		await agentFetch(props.vmId, '/files', { method: 'DELETE', query });
		toast.info(`Deleted ${entry.name}`);
		deleting.value = undefined;
		await load();
	} catch (err) {
		toast.error(err);
	} finally {
		deletePending.value = false;
	}
}

function startCreate(kind: 'file' | 'directory'): void {
	newName.value = '';
	creating.value = kind;
}

async function create(): Promise<void> {
	const name = newName.value.trim();
	if (name === '' || name.includes('/') || creating.value === undefined) {
		return;
	}
	const p = join(path.value, name);
	if (creating.value === 'file') {
		creating.value = undefined;
		editing.value = { path: p, size: 0, isNew: true };
		return;
	}
	try {
		await agentFetch(props.vmId, '/files', { method: 'PUT', query: { path: p, type: 'directory' } });
		creating.value = undefined;
		await load();
	} catch (err) {
		toast.error(err);
	}
}

async function uploadAll(items: Upload[]): Promise<void> {
	if (items.length === 0) {
		return;
	}
	upload.value = { done: 0, total: items.length, name: '' };
	let failed = 0;
	for (const item of items) {
		upload.value.name = item.path;
		try {
			await agentFetch(props.vmId, '/files', { method: 'PUT', query: { path: item.path }, body: item.file });
		} catch (err) {
			failed++;
			toast.error(err);
		}
		upload.value.done++;
	}
	upload.value = undefined;
	const ok = items.length - failed;
	if (ok > 0) {
		toast.info(`Uploaded ${ok} ${ok === 1 ? 'file' : 'files'}`);
	}
	await load();
}

function readEntries(reader: FileSystemDirectoryReader): Promise<FileSystemEntry[]> {
	return new Promise((resolve, reject) => reader.readEntries(resolve, reject));
}

// readEntriesは分割返却, 空まで反復
async function collect(entry: FileSystemEntry, dir: string, out: Upload[]): Promise<void> {
	const p = join(dir, entry.name);
	if (entry.isFile) {
		const file = await new Promise<File>((resolve, reject) => (entry as FileSystemFileEntry).file(resolve, reject));
		out.push({ file, path: p });
		return;
	}
	if (entry.isDirectory) {
		const reader = (entry as FileSystemDirectoryEntry).createReader();
		for (let batch = await readEntries(reader); batch.length > 0; batch = await readEntries(reader)) {
			for (const child of batch) {
				await collect(child, p, out);
			}
		}
	}
}

async function onDrop(ev: DragEvent): Promise<void> {
	dragDepth.value = 0;
	const dt = ev.dataTransfer;
	if (dt === null || upload.value !== undefined) {
		return;
	}
	const dir = path.value;
	// DataTransferはイベント後に参照不可
	const roots = [...dt.items].filter(i => i.kind === 'file').map(i => ({ entry: i.webkitGetAsEntry(), file: i.getAsFile() }));
	const items: Upload[] = [];
	try {
		for (const { entry, file } of roots) {
			if (entry !== null) {
				await collect(entry, dir, items);
			} else if (file !== null) {
				items.push({ file, path: join(dir, file.name) });
			}
		}
	} catch (err) {
		toast.error(err);
		return;
	}
	await uploadAll(items);
}

function hasFiles(ev: DragEvent): boolean {
	return ev.dataTransfer?.types.includes('Files') ?? false;
}

function onDragEnter(ev: DragEvent): void {
	if (hasFiles(ev)) {
		dragDepth.value++;
	}
}

function onDragLeave(ev: DragEvent): void {
	if (hasFiles(ev)) {
		dragDepth.value = Math.max(0, dragDepth.value - 1);
	}
}

async function onPick(): Promise<void> {
	const files = [...(fileInput.value?.files ?? [])];
	if (fileInput.value !== undefined) {
		fileInput.value.value = '';
	}
	await uploadAll(files.map(file => ({ file, path: join(path.value, file.name) })));
}

function closeEditor(): void {
	editing.value = undefined;
	void load();
}

watch(path, load, { immediate: true });
</script>

<template>
	<MachineFileEditor
		v-if="editing"
		:vm-id="vmId"
		:path="editing.path"
		:size="editing.size"
		:is-new="editing.isNew"
		@saved="editing.isNew = false"
		@close="closeEditor"
	/>
	<div
		v-else
		class="relative flex h-full min-h-0 flex-col gap-3"
		@dragenter.prevent="onDragEnter"
		@dragover.prevent
		@dragleave="onDragLeave"
		@drop.prevent="onDrop"
	>
		<div class="flex items-center gap-1">
			<nav class="flex min-w-0 items-center gap-0.5 font-mono" aria-label="Path">
				<template v-for="(c, i) in crumbs" :key="c.path">
					<span v-if="i > 1" class="text-subtle">/</span>
					<button type="button" class="truncate rounded-md px-1 text-muted hover:bg-raised hover:text-fg" @click="path = c.path">
						{{ c.name }}
					</button>
				</template>
			</nav>
			<div class="ml-auto flex shrink-0 items-center gap-1">
				<button
					type="button"
					class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
					title="New file"
					aria-label="New file"
					@click="startCreate('file')"
				>
					<Icon name="lucide:file-plus" class="size-4" />
				</button>
				<button
					type="button"
					class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
					title="New folder"
					aria-label="New folder"
					@click="startCreate('directory')"
				>
					<Icon name="lucide:folder-plus" class="size-4" />
				</button>
				<button
					type="button"
					class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
					title="Upload"
					aria-label="Upload"
					:disabled="upload !== undefined"
					@click="fileInput?.click()"
				>
					<Icon name="lucide:upload" class="size-4" />
				</button>
				<button
					type="button"
					class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
					title="Reload"
					aria-label="Reload"
					@click="load"
				>
					<Icon name="lucide:refresh-cw" class="size-3.5" :class="{ 'animate-spin': loading }" />
				</button>
				<input ref="fileInput" type="file" multiple class="hidden" @change="onPick" />
			</div>
		</div>

		<div v-if="upload" class="flex flex-col gap-1.5 rounded-2xl border border-line px-3 py-2.5">
			<div class="flex items-center gap-2 text-[13px]">
				<Icon name="lucide:loader-circle" class="size-3.5 animate-spin text-muted" />
				<span class="truncate font-mono text-muted">{{ upload.name }}</span>
				<span class="ml-auto shrink-0 text-muted">{{ upload.done }} / {{ upload.total }}</span>
			</div>
			<div class="h-1 overflow-hidden rounded-full bg-raised">
				<div class="h-full rounded-full bg-accent transition-[width]" :style="{ width: `${(upload.done / upload.total) * 100}%` }" />
			</div>
		</div>

		<div class="min-h-0 flex-1 overflow-auto rounded-2xl border border-line">
			<table class="w-full border-collapse text-left">
				<tbody>
					<tr v-if="parent !== undefined" class="cursor-pointer border-b border-line hover:bg-raised/60" @click="path = parent">
						<td class="flex items-center gap-2 px-3 py-2 text-muted" colspan="5">
							<Icon name="lucide:corner-left-up" class="size-4 shrink-0" />
							<span class="font-mono">..</span>
						</td>
					</tr>
					<tr
						v-for="e in sorted"
						:key="e.name"
						class="group cursor-pointer border-b border-line last:border-0 hover:bg-raised/60"
						@click="open(e)"
					>
						<td class="px-3 py-2">
							<div class="flex min-w-0 items-center gap-2">
								<Icon
									:name="e.type === 'directory' ? 'lucide:folder' : e.type === 'symlink' ? 'lucide:link' : 'lucide:file'"
									class="size-4 shrink-0"
									:class="e.type === 'directory' ? 'text-warn' : 'text-subtle'"
								/>
								<span class="truncate font-mono">{{ e.name }}</span>
							</div>
						</td>
						<td class="px-3 py-2 text-right font-mono whitespace-nowrap text-muted">
							{{ e.type === 'directory' ? '' : formatBytes(e.size) }}
						</td>
						<td class="hidden px-3 py-2 font-mono text-subtle sm:table-cell">{{ e.mode }}</td>
						<td class="hidden px-3 py-2 text-right whitespace-nowrap text-muted md:table-cell">{{ formatRelative(e.modified) }}</td>
						<td class="w-0 py-1 pr-2">
							<div class="flex justify-end gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100">
								<button
									v-if="e.type === 'file'"
									type="button"
									class="grid size-7 place-items-center rounded-lg text-muted hover:bg-line hover:text-fg"
									:aria-label="`Download ${e.name}`"
									title="Download"
									@click.stop="download(e)"
								>
									<Icon name="lucide:download" class="size-3.5" />
								</button>
								<button
									type="button"
									class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
									:aria-label="`Delete ${e.name}`"
									title="Delete"
									@click.stop="deleting = e"
								>
									<Icon name="lucide:trash-2" class="size-3.5" />
								</button>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
			<p v-if="entries !== undefined && entries.length === 0" class="px-4 py-8 text-center text-muted">
				Empty directory. Drop files here to upload.
			</p>
		</div>

		<div
			v-if="dragDepth > 0"
			class="pointer-events-none absolute inset-0 grid place-items-center rounded-2xl border-2 border-dashed border-accent bg-accent/5"
		>
			<div class="flex flex-col items-center gap-2 text-accent">
				<Icon name="lucide:upload" class="size-6" />
				<span class="font-medium">Upload to {{ path }}</span>
			</div>
		</div>

		<AppDialog :open="creating !== undefined" :title="creating === 'file' ? 'New file' : 'New folder'" @close="creating = undefined">
			<form class="flex flex-col gap-4" @submit.prevent="create">
				<input
					v-model="newName"
					class="rounded-xl border border-line bg-canvas px-3 py-2 font-mono outline-none focus:border-muted"
					:placeholder="creating === 'file' ? 'name.txt' : 'name'"
					:aria-label="creating === 'file' ? 'File name' : 'Folder name'"
					autofocus
				/>
				<div class="flex justify-end gap-2">
					<AppButton @click="creating = undefined">Cancel</AppButton>
					<AppButton type="submit" variant="primary" :disabled="newName.trim() === '' || newName.includes('/')">Create</AppButton>
				</div>
			</form>
		</AppDialog>

		<ConfirmDialog
			:open="deleting !== undefined"
			title="Delete"
			confirm-label="Delete"
			:pending="deletePending"
			@close="deleting = undefined"
			@confirm="remove"
		>
			<template v-if="deleting">
				{{ deleting.type === 'directory' ? `Delete ${deleting.name} and everything in it?` : `Delete ${deleting.name}?` }}
			</template>
		</ConfirmDialog>
	</div>
</template>
