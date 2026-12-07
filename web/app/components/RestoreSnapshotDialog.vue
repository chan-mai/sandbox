<script setup lang="ts">
import type { EgressPolicy, SnapshotInfo } from '@chan-mai/sandbox';
import type { EgressMode } from '~/utils/egress';

defineProps<{ snapshot?: SnapshotInfo; pending: boolean }>();
const emit = defineEmits<{ close: []; restore: [EgressPolicy | null] }>();
const toast = useToast();

const mode = ref<EgressMode>('deny');
const text = ref(egressTemplate);

function submit(): void {
	try {
		emit('restore', egressPolicy(mode.value, text.value));
	} catch (err) {
		toast.error(err);
	}
}
</script>

<template>
	<AppDialog :open="snapshot !== undefined" title="Restore snapshot" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="submit">
			<div class="grid grid-cols-[6rem_1fr] items-center gap-3">
				<span class="text-muted">Snapshot</span>
				<span class="font-mono">{{ snapshot?.id }}</span>
			</div>
			<div class="grid grid-cols-[6rem_1fr] items-start gap-3">
				<span class="py-2 text-muted">Egress</span>
				<EgressPolicyField v-model:mode="mode" v-model:text="text" />
			</div>
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending">Restore</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
