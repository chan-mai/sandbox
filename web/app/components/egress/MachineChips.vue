<script setup lang="ts">
defineProps<{ ids: string[]; names: Map<string, string> }>();
</script>

<template>
	<div class="flex flex-wrap items-center gap-1">
		<NuxtLink
			v-for="id in ids"
			:key="id"
			:to="`/machines/${id}`"
			class="rounded-md bg-raised px-1.5 text-[12px] hover:underline"
			:class="{ 'font-mono': (names.get(id) ?? id) === id }"
			>{{ names.get(id) ?? id }}</NuxtLink
		>
		<span v-if="ids.length === 0" class="text-subtle">—</span>
	</div>
</template>
