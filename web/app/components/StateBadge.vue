<script setup lang="ts">
import type { SandboxState } from '@chan-mai/sandbox';

const props = defineProps<{ state: SandboxState; ready?: boolean | undefined }>();

const starting = computed(() => props.state === 'running' && props.ready === false);
const label = computed(() => (starting.value ? 'starting' : props.state));
</script>

<template>
	<span class="inline-flex items-center gap-1.5 text-muted capitalize">
		<span
			class="size-1.5 rounded-full"
			:class="{
				'bg-ok': state === 'running' && !starting,
				'animate-pulse bg-warn': starting,
				'bg-warn': state === 'paused',
				'bg-subtle': state === 'stopped' || state === 'hibernated',
				'bg-danger': state === 'unknown',
			}"
		/>
		{{ label }}
	</span>
</template>
