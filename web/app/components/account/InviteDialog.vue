<script setup lang="ts">
import type { Role } from '@chan-mai/sandbox';

defineProps<{ open: boolean }>();
const emit = defineEmits<{ close: [] }>();
const toast = useToast();
const role = ref<Role>('user');
const link = ref<{ url: string; role: Role; expires_at: string }>();
const pending = ref(false);

async function create(): Promise<void> {
	pending.value = true;
	try {
		link.value = await api('/v1/admin/invitations', { method: 'POST', body: { role: role.value } });
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

function close(): void {
	emit('close');
	link.value = undefined;
	role.value = 'user';
}
</script>

<template>
	<AppDialog :open="open" title="Invite user" @close="close">
		<div v-if="link" class="flex flex-col gap-4">
			<CopyField :value="link.url" label="Invitation link" />
			<p class="text-muted">Role {{ link.role }}. Works once, expires {{ formatRelative(link.expires_at) }}</p>
			<div class="flex justify-end">
				<AppButton variant="primary" @click="close">Done</AppButton>
			</div>
		</div>
		<form v-else class="flex flex-col gap-4" @submit.prevent="create">
			<div class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Role</span>
				<AccountRoleSelect v-model="role" />
			</div>
			<div class="flex justify-end gap-2">
				<AppButton @click="close">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending">Create link</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
