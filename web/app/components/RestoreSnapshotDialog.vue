<script setup lang="ts">
import type { SnapshotInfo } from '@chan-mai/sandbox';

const props = defineProps<{ snapshot?: SnapshotInfo; pending: boolean }>();
const emit = defineEmits<{ close: []; restore: [string, Record<string, string>] }>();

const { policies } = useEgressPolicies();
const egressPolicy = ref('deny-all');
const env = ref<EnvRow[]>([]);

watch(
	() => props.snapshot,
	s => {
		if (s !== undefined) {
			env.value = [];
		}
	},
);
</script>

<template>
	<AppDialog :open="snapshot !== undefined" title="Restore snapshot" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="emit('restore', egressPolicy, envBody(env))">
			<div class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Snapshot</span>
				<span class="font-mono">{{ snapshot?.id }}</span>
			</div>
			<div class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Egress policy</span>
				<EgressPolicySelect v-model="egressPolicy" :policies="policies" />
			</div>
			<EnvFields v-model="env" heading />
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending || !envValid(env)">Restore</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
