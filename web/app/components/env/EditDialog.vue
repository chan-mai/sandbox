<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';

const props = defineProps<{ vm?: SandboxInfo }>();
const emit = defineEmits<{ close: []; updated: [SandboxInfo] }>();
const toast = useToast();

const rows = ref<EnvRow[]>([]);
const pending = ref(false);
const changes = computed(() => (props.vm === undefined ? {} : envPatch(props.vm.env_keys ?? [], rows.value)));

watch(
	() => props.vm,
	vm => {
		if (vm !== undefined) {
			rows.value = (vm.env_keys ?? []).map(key => ({ key, value: '', saved: true }));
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
		const info = await api<SandboxInfo>(vmPath(vm.id, '/env'), { method: 'PATCH', body: { env: changes.value } });
		toast.info('Environment variables updated');
		emit('updated', info);
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<AppDialog :open="vm !== undefined" title="Edit environment variables" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="submit">
			<EnvFields v-model="rows" />
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending || !envValid(rows) || Object.keys(changes).length === 0"
					>Save</AppButton
				>
			</div>
		</form>
	</AppDialog>
</template>
