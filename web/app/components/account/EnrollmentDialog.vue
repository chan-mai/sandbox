<script setup lang="ts">
const props = defineProps<{ user?: string }>();
const emit = defineEmits<{ close: [] }>();
const toast = useToast();
const link = ref<{ url: string; expires_at: string }>();

watch(
	() => props.user,
	async user => {
		link.value = undefined;
		if (user === undefined) {
			return;
		}
		try {
			link.value = await api(`/v1/admin/users/${encodeURIComponent(user)}/enrollments`, { method: 'POST' });
		} catch (err) {
			toast.error(err);
			emit('close');
		}
	},
);
</script>

<template>
	<AppDialog :open="user !== undefined" :title="`Enrollment link for ${user ?? ''}`" @close="emit('close')">
		<div v-if="link" class="flex flex-col gap-4">
			<CopyField :value="link.url" label="Enrollment link" />
			<p class="text-muted">Expires {{ formatRelative(link.expires_at) }}. Works once.</p>
			<div class="flex justify-end">
				<AppButton variant="primary" @click="emit('close')">Done</AppButton>
			</div>
		</div>
		<div v-else class="flex justify-center py-4 text-muted"><Icon name="lucide:loader-circle" class="size-5 animate-spin" /></div>
	</AppDialog>
</template>
