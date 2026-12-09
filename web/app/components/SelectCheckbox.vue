<script setup lang="ts">
const props = defineProps<{ checked: boolean; indeterminate?: boolean; label: string }>();
const emit = defineEmits<{ toggle: [] }>();
const input = ref<HTMLInputElement>();

watchEffect(() => {
	if (input.value !== undefined) {
		input.value.indeterminate = props.indeterminate ?? false;
	}
});
</script>

<template>
	<label class="grid size-7 cursor-pointer place-items-center rounded-lg hover:bg-raised" @click.stop>
		<input
			ref="input"
			type="checkbox"
			:checked="checked"
			:aria-label="label"
			class="size-4 cursor-pointer accent-accent"
			@change="emit('toggle')"
		/>
	</label>
</template>
