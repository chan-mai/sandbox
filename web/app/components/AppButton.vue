<script setup lang="ts">
withDefaults(defineProps<{ variant?: 'default' | 'primary' | 'danger'; icon?: string; type?: 'button' | 'submit' }>(), {
	variant: 'default',
	icon: undefined,
	type: 'button',
});
</script>

<template>
	<button
		:type="type"
		class="inline-flex items-center justify-center gap-1.5 rounded-xl border px-3 py-1.5 text-[13px] font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-50"
		:class="{
			'border-transparent bg-raised text-fg hover:bg-line': variant === 'default',
			'border-accent bg-accent text-white hover:bg-accent/90': variant === 'primary',
			'border-danger/60 bg-danger/90 text-white hover:bg-danger': variant === 'danger',
		}"
	>
		<Icon v-if="icon" :name="icon" class="size-3.5" />
		<slot />
	</button>
</template>
