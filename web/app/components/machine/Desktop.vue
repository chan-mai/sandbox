<script setup lang="ts">
const props = defineProps<{ vmId: string }>();

const src = ref<string>();
const error = ref('');

onMounted(async () => {
	try {
		src.value = (await vmAccess(props.vmId, 'desktop')).path;
	} catch (err) {
		error.value = errorMessage(err);
	}
});
</script>

<template>
	<div class="flex h-full flex-col gap-2">
		<div class="flex justify-end">
			<a v-if="src" :href="src" target="_blank" rel="noopener" class="inline-flex items-center gap-1.5 text-muted hover:text-fg">
				<Icon name="lucide:external-link" class="size-3.5" />Open in new tab
			</a>
		</div>
		<iframe
			v-if="src"
			:src="src"
			title="Desktop"
			allow="clipboard-read; clipboard-write; fullscreen; autoplay"
			class="min-h-0 w-full flex-1 rounded-2xl border border-line bg-black"
		/>
		<p v-else-if="error" class="text-danger">{{ error }}</p>
	</div>
</template>
