<script setup lang="ts">
import AppSidebar from './AppSidebar.vue';
</script>

<template>
	<div class="flex h-dvh gap-3 p-3">
		<AppSidebar />
		<main class="min-w-0 flex-1 overflow-y-auto rounded-3xl border border-line bg-panel shadow-sm">
			<slot />
		</main>
	</div>
</template>
