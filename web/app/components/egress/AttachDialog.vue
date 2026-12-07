<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';

// adminはVM所有者のポリシから選択
const props = defineProps<{ vm?: SandboxInfo; admin?: boolean }>();
const emit = defineEmits<{ close: []; attached: [string] }>();
const toast = useToast();

const { policies } = useEgressPolicies(() => (props.vm === undefined ? null : props.admin ? (props.vm.owner ?? '') : undefined));
const current = computed(() => props.vm?.egress_policy ?? 'deny-all');
const selected = ref('deny-all');
const pending = ref(false);

watch(
	() => props.vm,
	vm => {
		if (vm !== undefined) {
			selected.value = current.value;
		}
	},
);

async function submit(): Promise<void> {
	const vm = props.vm;
	if (vm === undefined) {
		return;
	}
	pending.value = true;
	try {
		await api(vmPath(vm.id, '/egress-policy'), { method: 'PUT', body: { policy_id: selected.value } });
		toast.info('Egress policy changed');
		emit('attached', selected.value);
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<AppDialog :open="vm !== undefined" title="Change egress policy" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="submit">
			<div class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Machine</span>
				<span class="truncate" :class="{ 'font-mono': !vm?.name }">{{ vm?.name || vm?.id }}</span>
			</div>
			<div class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Egress policy</span>
				<EgressPolicySelect v-model="selected" :policies="policies" />
			</div>
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending || selected === 'custom' || selected === current">Change</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
