<script setup lang="ts">
defineProps<{ title: string; count?: number }>();
</script>

<template>
	<header class="flex flex-wrap items-center gap-3">
		<h1 class="text-2xl font-semibold">{{ title }}</h1>
		<span v-if="count !== undefined" class="text-muted">({{ count }})</span>
		<div class="ml-auto flex flex-wrap items-center gap-2"><slot /></div>
	</header>
</template>
