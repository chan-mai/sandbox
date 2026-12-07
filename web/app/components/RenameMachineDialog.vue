<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';

const props = defineProps<{ vm?: SandboxInfo; pending: boolean }>();
const emit = defineEmits<{ close: []; rename: [string] }>();
const name = ref('');

watch(
	() => props.vm,
	vm => {
		if (vm !== undefined) {
			name.value = vm.name ?? '';
		}
	},
);
</script>

<template>
	<AppDialog :open="vm !== undefined" title="Rename machine" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="emit('rename', name.trim())">
			<label class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Name</span>
				<input
					v-model="name"
					type="text"
					maxlength="64"
					:placeholder="vm?.id"
					autocomplete="off"
					class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
				/>
			</label>
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending">Rename</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
