<script setup lang="ts">
defineProps<{ count: number }>();
const emit = defineEmits<{ clear: [] }>();
</script>

<template>
	<div class="flex flex-wrap items-center gap-2">
		<span class="text-muted">{{ count }} selected</span>
		<slot />
		<button
			type="button"
			class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
			aria-label="Clear selection"
			@click="emit('clear')"
		>
			<Icon name="lucide:x" class="size-4" />
		</button>
	</div>
</template>
