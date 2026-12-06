<script setup lang="ts">
import type { JoinToken } from '~/utils/node';

defineProps<{ join: JoinToken }>();
</script>

<template>
	<div class="flex flex-col gap-2">
		<CopyField :value="join.command" label="Join command" />
		<p class="text-muted">Run on the node host. Works once, expires {{ formatRelative(join.expires_at) }}</p>
	</div>
</template>
