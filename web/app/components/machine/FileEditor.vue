<script setup lang="ts">
const props = defineProps<{ vmId: string; path: string; size: number; isNew?: boolean }>();
const emit = defineEmits<{ close: []; saved: [] }>();
const toast = useToast();

const maxEditableBytes = 1024 * 1024;

type State = 'loading' | 'ready' | 'binary' | 'too-large' | 'error';
const state = ref<State>('loading');
const text = ref('');
const original = ref('');
const saving = ref(false);
const confirmClose = ref(false);
const textarea = ref<HTMLTextAreaElement>();
const gutter = ref<HTMLElement>();

const name = computed(() => props.path.split('/').pop() ?? props.path);
const dirty = computed(() => state.value === 'ready' && (props.isNew === true || text.value !== original.value));
const lineCount = computed(() => text.value.split('\n').length);
const lineNumbers = computed(() => Array.from({ length: lineCount.value }, (_, i) => i + 1).join('\n'));
const bytes = computed(() => new TextEncoder().encode(text.value).byteLength);

async function load(): Promise<void> {
	if (props.isNew === true) {
		state.value = 'ready';
		return;
	}
	if (props.size > maxEditableBytes) {
		state.value = 'too-large';
		return;
	}
	try {
		const blob = await agentBlob(props.vmId, '/files', { path: props.path });
		const decoded = decodeText(new Uint8Array(await blob.arrayBuffer()));
		if (decoded === undefined) {
			state.value = 'binary';
			return;
		}
		text.value = decoded;
		original.value = decoded;
		state.value = 'ready';
		await nextTick();
		textarea.value?.focus();
	} catch (err) {
		state.value = 'error';
		toast.error(err);
	}
}

// NUL含有, 不正なUTF-8はバイナリ扱い
function decodeText(buf: Uint8Array): string | undefined {
	if (buf.includes(0)) {
		return undefined;
	}
	try {
		return new TextDecoder('utf-8', { fatal: true }).decode(buf);
	} catch {
		return undefined;
	}
}

async function save(): Promise<void> {
	if (!dirty.value || saving.value) {
		return;
	}
	saving.value = true;
	const content = text.value;
	try {
		await agentFetch(props.vmId, '/files', { method: 'PUT', query: { path: props.path }, body: content });
		original.value = content;
		toast.info(`Saved ${name.value}`);
		emit('saved');
	} catch (err) {
		toast.error(err);
	} finally {
		saving.value = false;
	}
}

async function download(): Promise<void> {
	try {
		saveBlob(await agentBlob(props.vmId, '/files', { path: props.path }), name.value);
	} catch (err) {
		toast.error(err);
	}
}

function requestClose(): void {
	if (dirty.value) {
		confirmClose.value = true;
		return;
	}
	emit('close');
}

function syncScroll(): void {
	if (gutter.value !== undefined && textarea.value !== undefined) {
		gutter.value.scrollTop = textarea.value.scrollTop;
	}
}

function onKeydown(ev: KeyboardEvent): void {
	if ((ev.metaKey || ev.ctrlKey) && ev.key === 's') {
		ev.preventDefault();
		void save();
		return;
	}
	if (ev.key === 'Tab' && !ev.shiftKey && textarea.value !== undefined) {
		ev.preventDefault();
		const el = textarea.value;
		el.setRangeText('\t', el.selectionStart, el.selectionEnd, 'end');
		text.value = el.value;
	}
}

function onBeforeUnload(ev: BeforeUnloadEvent): void {
	if (dirty.value) {
		ev.preventDefault();
	}
}

onMounted(() => window.addEventListener('beforeunload', onBeforeUnload));
onBeforeUnmount(() => window.removeEventListener('beforeunload', onBeforeUnload));
watch(() => props.path, load, { immediate: true });
</script>

<template>
	<div class="flex h-full min-h-0 flex-col gap-3">
		<div class="flex items-center gap-2">
			<button
				type="button"
				class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Back to files"
				@click="requestClose"
			>
				<Icon name="lucide:arrow-left" class="size-4" />
			</button>
			<div class="flex min-w-0 items-center gap-1.5">
				<Icon name="lucide:file-code" class="size-4 shrink-0 text-subtle" />
				<span class="truncate font-mono">{{ path }}</span>
				<span v-if="dirty" class="size-1.5 shrink-0 rounded-full bg-warn" aria-label="Unsaved changes" />
			</div>
			<div class="ml-auto flex items-center gap-2">
				<AppButton v-if="!isNew" icon="lucide:download" @click="download">Download</AppButton>
				<AppButton v-if="state === 'ready'" variant="primary" icon="lucide:save" :disabled="!dirty || saving" @click="save">
					Save
				</AppButton>
			</div>
		</div>

		<div v-if="state === 'ready'" class="flex min-h-0 flex-1 flex-col overflow-hidden rounded-2xl border border-line">
			<div class="flex min-h-0 flex-1 font-mono text-[13px] leading-5">
				<pre
					ref="gutter"
					class="shrink-0 overflow-hidden border-r border-line bg-raised/60 px-3 py-3 text-right font-mono text-[13px] leading-5 text-subtle select-none"
					aria-hidden="true"
					>{{ lineNumbers }}</pre>
				<textarea
					ref="textarea"
					v-model="text"
					class="min-w-0 flex-1 resize-none overflow-auto bg-panel px-3 py-3 whitespace-pre outline-none"
					spellcheck="false"
					autocapitalize="off"
					autocomplete="off"
					wrap="off"
					:aria-label="name"
					@scroll="syncScroll"
					@keydown="onKeydown"
				/>
			</div>
			<div class="flex items-center gap-4 border-t border-line bg-raised/60 px-3 py-1.5 text-[12px] text-muted">
				<span>{{ lineCount }} lines</span>
				<span>{{ formatBytes(bytes) }}</span>
				<span class="ml-auto">{{ dirty ? 'Modified' : 'Saved' }}</span>
			</div>
		</div>

		<div v-else-if="state === 'loading'" class="grid flex-1 place-items-center text-muted">
			<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
		</div>
		<div v-else class="grid flex-1 place-items-center rounded-2xl border border-dashed border-line">
			<div class="flex flex-col items-center gap-3 text-muted">
				<Icon name="lucide:file-warning" class="size-6" />
				<span v-if="state === 'binary'">Binary file. Download it to view.</span>
				<span v-else-if="state === 'too-large'">File is larger than {{ formatBytes(maxEditableBytes) }}. Download it to view.</span>
				<span v-else>Failed to open the file.</span>
				<AppButton icon="lucide:download" @click="download">Download</AppButton>
			</div>
		</div>

		<ConfirmDialog
			:open="confirmClose"
			title="Discard changes"
			confirm-label="Discard"
			@close="confirmClose = false"
			@confirm="
				confirmClose = false;
				emit('close');
			"
		>
			{{ name }} has unsaved changes.
		</ConfirmDialog>
	</div>
</template>
