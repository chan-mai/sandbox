<script setup lang="ts">
const props = defineProps<{ value: string; label: string }>();
const copied = ref(false);

async function copy(): Promise<void> {
	await navigator.clipboard.writeText(props.value);
	copied.value = true;
	setTimeout(() => (copied.value = false), 1500);
}
</script>

<template>
	<div class="flex items-center gap-2 rounded-xl border border-line bg-canvas py-1 pr-1 pl-3">
		<input
			:value="value"
			readonly
			:aria-label="label"
			class="min-w-0 flex-1 bg-transparent font-mono text-[12px] outline-none"
			@focus="e => (e.target as HTMLInputElement).select()"
		/>
		<AppButton :icon="copied ? 'lucide:check' : 'lucide:copy'" @click="copy">{{ copied ? 'Copied' : 'Copy' }}</AppButton>
	</div>
</template>
