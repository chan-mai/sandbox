<script setup lang="ts">
import type { JoinToken, NodeInfo } from '~/utils/node';

defineProps<{ open: boolean }>();
const emit = defineEmits<{ close: []; added: [] }>();
const toast = useToast();
const name = ref('');
const join = ref<JoinToken>();
const pending = ref(false);

async function add(): Promise<void> {
	pending.value = true;
	try {
		const res = await api<NodeInfo & { join: JoinToken }>('/v1/admin/nodes', { method: 'POST', body: { name: name.value } });
		join.value = res.join;
		emit('added');
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

function close(): void {
	emit('close');
	join.value = undefined;
	name.value = '';
}
</script>

<template>
	<AppDialog :open="open" title="Add node" @close="close">
		<div v-if="join" class="flex flex-col gap-4">
			<NodeJoinCommand :join="join" />
			<div class="flex justify-end">
				<AppButton variant="primary" @click="close">Done</AppButton>
			</div>
		</div>
		<form v-else class="flex flex-col gap-4" @submit.prevent="add">
			<label class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Name</span>
				<input
					v-model="name"
					required
					type="text"
					autocomplete="off"
					pattern="[a-z0-9][a-z0-9._\-]{0,31}"
					placeholder="node-1"
					class="rounded-xl border border-line bg-canvas px-3 py-2 font-mono outline-none focus:border-muted"
				/>
			</label>
			<div class="flex justify-end gap-2">
				<AppButton @click="close">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending">Add</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
