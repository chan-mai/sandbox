<script setup lang="ts">
const props = defineProps<{ vmId: string }>();

const src = ref<string>();
const error = ref('');
const iframe = ref<HTMLIFrameElement>();
const streaming = ref(false);
let timer: ReturnType<typeof setInterval> | undefined;

function pollStatus(): void {
	try {
		const status = iframe.value?.contentDocument?.getElementById('status-display');
		streaming.value = status !== null && status !== undefined && status.classList.contains('hidden');
	} catch {
		streaming.value = true;
	}
}

onMounted(async () => {
	try {
		src.value = (await vmAccess(props.vmId, 'desktop')).path;
		timer = setInterval(pollStatus, 500);
	} catch (err) {
		error.value = errorMessage(err);
	}
});
onBeforeUnmount(() => clearInterval(timer));
</script>

<template>
	<div class="flex h-full flex-col gap-2">
		<div class="flex justify-end">
			<a v-if="src" :href="src" target="_blank" rel="noopener" class="inline-flex items-center gap-1.5 text-muted hover:text-fg">
				<Icon name="lucide:external-link" class="size-3.5" />Open in new tab
			</a>
		</div>
		<p v-if="error" class="text-danger">{{ error }}</p>
		<div v-else class="relative min-h-0 flex-1 overflow-hidden rounded-2xl border border-line bg-black">
			<iframe
				v-if="src"
				ref="iframe"
				:src="src"
				title="Desktop"
				allow="clipboard-read; clipboard-write; fullscreen; autoplay"
				class="size-full"
			/>
			<Transition leave-active-class="transition-opacity duration-300" leave-to-class="opacity-0">
				<div v-if="!streaming" class="absolute inset-0 grid place-items-center bg-black" role="status">
					<div class="flex items-center gap-2 text-white/70">
						<Icon name="lucide:loader-circle" class="size-4 animate-spin" />
						Connecting to desktop
					</div>
				</div>
			</Transition>
		</div>
	</div>
</template>
