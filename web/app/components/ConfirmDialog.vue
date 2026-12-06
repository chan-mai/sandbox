<script setup lang="ts">
defineProps<{ open: boolean; title: string; confirmLabel: string; pending?: boolean }>();
const emit = defineEmits<{ close: []; confirm: [] }>();
</script>

<template>
	<AppDialog :open="open" :title="title" @close="emit('close')">
		<div class="text-muted"><slot /></div>
		<div class="flex justify-end gap-2">
			<AppButton @click="emit('close')">Cancel</AppButton>
			<AppButton variant="danger" :disabled="pending" @click="emit('confirm')">{{ confirmLabel }}</AppButton>
		</div>
	</AppDialog>
</template>
