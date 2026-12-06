<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';
import type { VMAction } from '~/utils/sandbox';

const props = defineProps<{ vm: SandboxInfo; busy: boolean }>();
const emit = defineEmits<{ action: [VMAction] }>();

const wake = computed<VMAction | undefined>(() => {
	switch (props.vm.state) {
		case 'paused':
			return 'resume';
		case 'stopped':
		case 'hibernated':
			return 'start';
		default:
			return undefined;
	}
});
</script>

<template>
	<div class="grid h-full place-items-center p-6">
		<div class="flex flex-col items-center gap-3 text-muted">
			<template v-if="vm.state === 'running'">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
				Waiting for the machine to boot
			</template>
			<template v-else>
				<slot />
				<AppButton v-if="wake" variant="primary" :icon="actionIcons[wake]" :disabled="busy" @click="emit('action', wake)">{{
					actionLabels[wake]
				}}</AppButton>
			</template>
		</div>
	</div>
</template>
