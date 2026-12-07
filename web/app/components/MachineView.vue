<script setup lang="ts">
import { Tab, TabGroup, TabList, TabPanel, TabPanels } from '@headlessui/vue';

import type { SandboxInfo } from '@chan-mai/sandbox';
import type { Placed } from '~/utils/node';
import type { VMAction } from '~/utils/sandbox';

// adminは他ユーザのVMも対象
const props = defineProps<{ admin?: boolean }>();

const back = computed(() => (props.admin ? '/admin/machines' : '/machines'));
const route = useRoute();
const id = computed(() => String(route.params.id));
const vm = ref<SandboxInfo & Placed>();
const notFound = ref(false);
const terminalOpen = ref(true);
const deleting = ref(false);
const { busy, run, snapshot, remove } = useVMActions();
const motion = useMotion('fade');

const tabs = ['Desktop', 'Details', 'Ports', 'Egress', 'Files'] as const;
const tabIndex = ref(0);

const { refresh } = usePolling(async () => {
	try {
		vm.value = await api<SandboxInfo & Placed>(vmPath(id.value));
	} catch (err) {
		if (errorStatus(err) === 404) {
			notFound.value = true;
		}
		throw err;
	}
}, 3000);

const label = computed(() => vm.value?.name || id.value);
const live = computed(() => vm.value !== undefined && isLive(vm.value));
const isBusy = computed(() => busy.value.has(id.value));
const actions = computed(() => (vm.value === undefined ? [] : actionsByState[vm.value.state]));

async function act(action: VMAction): Promise<void> {
	const res = await run(id.value, action);
	if (res !== undefined) {
		vm.value = res;
	}
	await refresh();
}

async function confirmDelete(): Promise<void> {
	if (await remove(id.value)) {
		await navigateTo(back.value);
	}
}
</script>

<template>
	<div class="flex h-full flex-col">
		<header class="flex items-center gap-3 border-b border-line px-5 py-3">
			<NuxtLink
				:to="back"
				class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Back to machines"
			>
				<Icon name="lucide:arrow-left" class="size-4" />
			</NuxtLink>
			<h1 class="text-lg font-semibold" :class="{ 'font-mono': !vm?.name }">{{ label }}</h1>
			<StateBadge v-if="vm" :state="vm.state" :ready="vm.ready" />
			<span v-if="admin && vm" class="flex items-center gap-1 text-muted"
				><Icon name="lucide:user" class="size-3.5" />{{ vm.owner ?? '—' }}</span
			>
			<span v-if="admin && vm" class="flex items-center gap-1 text-muted"
				><Icon name="lucide:server" class="size-3.5" />{{ vm.node ?? '—' }}</span
			>
			<div class="ml-auto flex items-center gap-2">
				<AppButton v-for="a in actions" :key="a" :icon="actionIcons[a]" :disabled="isBusy" @click="act(a)">{{ actionLabels[a] }}</AppButton>
				<AppButton
					variant="primary"
					icon="lucide:save"
					:disabled="isBusy || (vm?.state !== 'running' && vm?.state !== 'paused')"
					@click="snapshot(id)"
				>
					Save snapshot
				</AppButton>
			</div>
		</header>

		<div v-if="notFound" class="grid flex-1 place-items-center text-muted">Machine not found.</div>
		<div v-else-if="vm" class="flex min-h-0 flex-1">
			<Transition :css="false" @enter="motion.onEnter" @leave="motion.onLeave">
				<section v-if="terminalOpen" class="flex w-[42%] min-w-80 flex-col border-r border-line bg-[#fafafa]">
					<div class="flex items-center gap-2 border-b border-line px-3 py-2 text-[11px] tracking-wider text-subtle uppercase">
						<Icon name="lucide:square-terminal" class="size-3.5" />
						Terminal
						<button
							type="button"
							class="ml-auto grid size-6 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
							aria-label="Hide terminal"
							@click="terminalOpen = false"
						>
							<Icon name="lucide:chevrons-left" class="size-4" />
						</button>
					</div>
					<MachineTerminal v-if="live" :vm-id="id" :live="live" class="flex-1" />
					<MachineOffline v-else :vm="vm" :busy="isBusy" @action="act"
						>The terminal is available while the machine is running.</MachineOffline
					>
				</section>
			</Transition>

			<section class="flex min-w-0 flex-1 flex-col">
				<TabGroup :selected-index="tabIndex" @change="i => (tabIndex = i)">
					<div class="flex items-center gap-2 px-5 pt-4">
						<button
							v-if="!terminalOpen"
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
							aria-label="Show terminal"
							@click="terminalOpen = true"
						>
							<Icon name="lucide:square-terminal" class="size-4" />
						</button>
						<TabList class="flex gap-0.5 rounded-xl bg-raised p-1">
							<Tab v-for="t in tabs" :key="t" v-slot="{ selected }" as="template">
								<button
									type="button"
									class="rounded-lg px-3 py-1 outline-none"
									:class="selected ? 'bg-panel font-semibold text-fg shadow-sm' : 'text-muted hover:text-fg'"
								>
									{{ t }}
								</button>
							</Tab>
						</TabList>
					</div>
					<TabPanels class="min-h-0 flex-1 overflow-y-auto p-5">
						<TabPanel class="h-full outline-none">
							<MachineDesktop v-if="live" :vm-id="id" />
							<MachineOffline v-else :vm="vm" :busy="isBusy" @action="act"
								>The desktop is available while the machine is running.</MachineOffline
							>
						</TabPanel>
						<TabPanel class="outline-none">
							<MachineDetails :vm="vm" :admin="admin" @delete="deleting = true" @attached="p => vm && (vm.egress_policy = p)" />
						</TabPanel>
						<TabPanel class="outline-none">
							<MachinePorts :vm-id="id" />
						</TabPanel>
						<TabPanel class="outline-none">
							<MachineEgress :vm-id="id" />
						</TabPanel>
						<TabPanel class="h-full outline-none" :unmount="false">
							<MachineFiles v-if="live" :vm-id="id" />
							<MachineOffline v-else :vm="vm" :busy="isBusy" @action="act"
								>Files are available while the machine is running.</MachineOffline
							>
						</TabPanel>
					</TabPanels>
				</TabGroup>
			</section>
		</div>
		<div v-else class="grid flex-1 place-items-center text-muted"><Icon name="lucide:loader-circle" class="size-5 animate-spin" /></div>

		<ConfirmDialog
			:open="deleting"
			title="Delete machine"
			confirm-label="Delete"
			:pending="isBusy"
			@close="deleting = false"
			@confirm="confirmDelete"
		>
			<span class="text-fg" :class="{ 'font-mono': !vm?.name }">{{ label }}</span> and its disk are deleted. Snapshots are kept.
		</ConfirmDialog>
	</div>
</template>
