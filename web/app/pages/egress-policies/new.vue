<script setup lang="ts">
import type { EgressPolicy, SavedEgressPolicy } from '@chan-mai/sandbox';

const toast = useToast();
const pending = ref(false);

async function save(body: { name: string; policy: EgressPolicy }): Promise<void> {
	pending.value = true;
	try {
		await api<SavedEgressPolicy>('/v1/egress-policies', { method: 'POST', body });
		toast.info('Egress policy created');
		await navigateTo('/egress-policies');
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="flex max-w-5xl flex-col gap-6 p-4 sm:p-6">
		<header class="flex items-center gap-3">
			<NuxtLink
				to="/egress-policies"
				class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Back to egress policies"
			>
				<Icon name="lucide:arrow-left" class="size-4" />
			</NuxtLink>
			<h1 class="text-2xl font-semibold">Create egress policy</h1>
		</header>
		<EgressPolicyForm
			name=""
			:policy="{ rules: [] }"
			:pending="pending"
			submit-label="Create"
			@cancel="navigateTo('/egress-policies')"
			@save="save"
		/>
	</div>
</template>
