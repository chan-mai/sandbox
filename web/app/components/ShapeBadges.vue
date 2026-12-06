<script setup lang="ts">
import type { Shape } from '@chan-mai/sandbox';

defineProps<{ shape: Shape }>();
</script>

<template>
	<span class="inline-flex items-center gap-3 text-muted">
		<span class="inline-flex items-center gap-1"
			><Icon name="lucide:cpu" class="size-3.5" /><b class="font-medium text-fg">{{ shape.vcpus }}</b> vCPU</span
		>
		<span class="inline-flex items-center gap-1"
			><Icon name="lucide:memory-stick" class="size-3.5" /><b class="font-medium text-fg">{{ formatMemory(shape.memory_mib) }}</b></span
		>
	</span>
</template>
