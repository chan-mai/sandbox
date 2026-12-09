<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';

const props = defineProps<{ vm: SandboxInfo; admin?: boolean }>();
const emit = defineEmits<{ delete: []; attached: [string]; updated: [SandboxInfo] }>();

const { policies } = useEgressPolicies(() => (props.admin ? (props.vm.owner ?? '') : undefined));
const changing = ref<SandboxInfo>();
const editingEnv = ref<SandboxInfo>();

function onEnvUpdated(info: SandboxInfo): void {
	editingEnv.value = undefined;
	emit('updated', info);
}
const policyName = computed(() => {
	const id = props.vm.egress_policy ?? 'deny-all';
	return policies.value?.find(p => p.id === id)?.name ?? (id === 'custom' ? 'Custom' : id);
});

function onAttached(id: string): void {
	changing.value = undefined;
	emit('attached', id);
}

const rows = computed(() => [
	{ label: 'Name', value: props.vm.name ?? '—' },
	{ label: 'ID', value: props.vm.id, mono: true },
	{ label: 'Owner', value: props.vm.owner ?? '—' },
	{ label: 'Created', value: formatDateTime(props.vm.created_at) },
	{ label: 'Last active', value: formatDateTime(props.vm.last_active_at) },
	{ label: 'Auto-hibernate', value: props.vm.idle_timeout === undefined ? 'server default' : formatDuration(props.vm.idle_timeout) },
	{ label: 'Restored from', value: props.vm.snapshot_id ?? '—', mono: true },
]);

const image = computed(() => [
	{ label: 'ID', value: props.vm.image.id, mono: true },
	{ label: 'Source', value: props.vm.image.source ?? '—', mono: true },
	{ label: 'Firecracker', value: props.vm.image.firecracker_version },
	{ label: 'Kernel', value: props.vm.image.kernel_version },
	{ label: 'Architecture', value: props.vm.image.arch },
]);
</script>

<template>
	<div class="flex flex-col divide-y divide-line">
		<section class="flex flex-col gap-2 pb-5">
			<div class="flex items-center justify-between py-1">
				<span class="text-muted">State</span>
				<StateBadge :state="vm.state" :ready="vm.ready" />
			</div>
			<div v-for="r in rows" :key="r.label" class="flex items-center justify-between gap-6 py-1">
				<span class="text-muted">{{ r.label }}</span>
				<span class="truncate" :class="{ 'font-mono': r.mono }">{{ r.value }}</span>
			</div>
		</section>
		<section class="flex flex-col gap-3 py-5">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Resources</h2>
			<ShapeBadges :shape="vm.shape" />
		</section>
		<section class="flex flex-col gap-2 py-5">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Image</h2>
			<div v-for="r in image" :key="r.label" class="flex items-center justify-between gap-6 py-1">
				<span class="text-muted">{{ r.label }}</span>
				<span class="truncate" :class="{ 'font-mono': r.mono }">{{ r.value }}</span>
			</div>
		</section>
		<section class="flex flex-col gap-3 py-5">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Egress</h2>
			<div class="flex items-center justify-between gap-6">
				<span class="truncate">{{ policyName }}</span>
				<AppButton icon="lucide:shield" @click="changing = vm">Change policy</AppButton>
			</div>
		</section>
		<section class="flex flex-col gap-3 py-5">
			<div class="flex items-center justify-between gap-6">
				<h2 class="text-[11px] tracking-wider text-subtle uppercase">Environment variables</h2>
				<AppButton icon="lucide:pencil" @click="editingEnv = vm">Edit</AppButton>
			</div>
			<ul v-if="vm.env_keys?.length" class="flex flex-wrap gap-2">
				<li v-for="k in vm.env_keys" :key="k" class="rounded-lg bg-raised px-2 py-1 font-mono text-[12px]">{{ k }}</li>
			</ul>
		</section>
		<section class="flex flex-col gap-3 pt-5">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Danger zone</h2>
			<div class="flex items-center justify-between rounded-2xl border border-danger/40 bg-danger/10 px-4 py-3">
				Delete this machine
				<AppButton variant="danger" icon="lucide:trash-2" @click="emit('delete')">Delete</AppButton>
			</div>
		</section>
		<EgressAttachDialog :vm="changing" :admin="admin" @close="changing = undefined" @attached="onAttached" />
		<EnvEditDialog :vm="editingEnv" @close="editingEnv = undefined" @updated="onEnvUpdated" />
	</div>
</template>
