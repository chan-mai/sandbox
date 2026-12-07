<script setup lang="ts">
import type { EgressPolicy, SandboxInfo, SavedEgressPolicy } from '@chan-mai/sandbox';

const toast = useToast();
const { policies, load } = useEgressPolicies();
const presets = computed(() => policies.value?.filter(p => p.preset));
const saved = computed(() => policies.value?.filter(p => !p.preset));
const vmNames = ref(new Map<string, string>());

onMounted(async () => {
	try {
		const vms = await api<SandboxInfo[]>('/v1/vms');
		vmNames.value = new Map(vms.map(v => [v.id, v.name || v.id]));
	} catch (err) {
		toast.error(err);
	}
});
const editing = ref<SavedEgressPolicy>();
const deleting = ref<SavedEgressPolicy>();
const pending = ref(false);

async function submit(fn: () => Promise<void>): Promise<void> {
	pending.value = true;
	try {
		await fn();
		await load();
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

function save(v: { name: string; policy: EgressPolicy }): Promise<void> {
	return submit(async () => {
		const p = editing.value;
		if (p !== undefined) {
			await api(`/v1/egress-policies/${encodeURIComponent(p.id)}`, { method: 'PUT', body: v });
			editing.value = undefined;
		}
	});
}

function remove(): Promise<void> {
	return submit(async () => {
		const p = deleting.value;
		if (p !== undefined) {
			await api(`/v1/egress-policies/${encodeURIComponent(p.id)}`, { method: 'DELETE' });
			deleting.value = undefined;
		}
	});
}
</script>

<template>
	<div class="flex flex-col gap-8 p-4 sm:p-6">
		<PageHeader title="Egress policies" :count="saved?.length">
			<AppButton icon="lucide:plus" variant="primary" @click="navigateTo('/egress-policies/new')">Create policy</AppButton>
		</PageHeader>

		<p v-if="policies === undefined" class="flex justify-center py-10 text-muted">
			<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
		</p>
		<template v-else>
			<section class="flex flex-col gap-3">
				<h2 class="text-[11px] tracking-wider text-subtle uppercase">Presets</h2>
				<div class="grid gap-3 md:grid-cols-2">
					<div v-for="p in presets" :key="p.id" class="flex items-center gap-3 rounded-2xl border border-line px-4 py-3">
						<Icon :name="p.policy === null ? 'lucide:shield-off' : 'lucide:globe'" class="size-5 shrink-0 text-muted" />
						<div class="flex min-w-0 flex-col">
							<span class="font-medium">{{ p.name }}</span>
							<span class="font-mono text-[12px] text-subtle">{{ p.id }}</span>
						</div>
						<EgressMachineChips :ids="p.vms" :names="vmNames" class="ml-auto justify-end" />
					</div>
				</div>
			</section>

			<section class="flex flex-col gap-3">
				<h2 class="text-[11px] tracking-wider text-subtle uppercase">Custom</h2>
				<div
					v-if="saved?.length === 0"
					class="flex flex-col items-center gap-3 rounded-2xl border border-dashed border-line px-4 py-10 text-muted"
				>
					No custom policies.
					<AppButton icon="lucide:plus" @click="navigateTo('/egress-policies/new')">Create policy</AppButton>
				</div>
				<article v-for="p in saved" :key="p.id" class="flex flex-col rounded-2xl border border-line">
					<header class="flex items-center gap-3 border-b border-line px-4 py-3">
						<div class="flex min-w-0 flex-col">
							<span class="truncate font-medium">{{ p.name }}</span>
							<span class="font-mono text-[12px] text-subtle">{{ p.id }}</span>
						</div>
						<span class="ml-auto text-muted" :title="p.updated_at">{{ formatRelative(p.updated_at) }}</span>
						<div class="flex gap-1">
							<button
								type="button"
								class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
								:aria-label="`Edit ${p.name}`"
								@click="editing = p"
							>
								<Icon name="lucide:pencil" class="size-4" />
							</button>
							<button
								type="button"
								class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
								:aria-label="`Delete ${p.name}`"
								@click="deleting = p"
							>
								<Icon name="lucide:trash-2" class="size-4" />
							</button>
						</div>
					</header>
					<div class="overflow-x-auto px-4 py-2">
						<EgressRuleList :policy="p.policy" />
					</div>
					<footer class="flex items-center gap-3 border-t border-line px-4 py-2.5">
						<span class="text-[11px] tracking-wider text-subtle uppercase">Machines</span>
						<EgressMachineChips :ids="p.vms" :names="vmNames" />
					</footer>
				</article>
			</section>
		</template>
		<EgressPolicyDialog :editing="editing" :pending="pending" @close="editing = undefined" @save="save" />
		<ConfirmDialog
			:open="deleting !== undefined"
			title="Delete egress policy"
			confirm-label="Delete"
			:pending="pending"
			@close="deleting = undefined"
			@confirm="remove"
		>
			<span class="text-fg">{{ deleting?.name }}</span> is deleted.
			<template v-if="deleting?.vms.length"> {{ deleting.vms.length }} attached machine(s) switch to Deny all. </template>
		</ConfirmDialog>
	</div>
</template>
