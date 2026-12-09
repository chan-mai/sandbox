<script setup lang="ts">
import type { SandboxInfo } from '@chan-mai/sandbox';
import type { Placed } from '~/utils/node';
import type { VMAction } from '~/utils/sandbox';

// adminは全ユーザ分, 作成不可
const props = defineProps<{ admin?: boolean }>();

const base = computed(() => (props.admin ? '/v1/admin' : '/v1'));
const prefix = computed(() => (props.admin ? '/admin' : ''));
const vms = ref<(SandboxInfo & Placed)[]>();
const query = ref('');
const creating = ref(false);
const deleting = ref<SandboxInfo>();
const renaming = ref<SandboxInfo>();
const changingEgress = ref<SandboxInfo>();
const rows = ref<HTMLElement>();
const { busy, run, rename, snapshot, remove } = useVMActions();
const toast = useToast();

const { refresh } = usePolling(async () => {
	const first = vms.value === undefined;
	vms.value = await api<(SandboxInfo & Placed)[]>(`${base.value}/vms`);
	if (first) {
		await nextTick();
		if (rows.value !== undefined) {
			staggerIn(rows.value.children);
		}
	}
}, 5000);

const filtered = computed(() => {
	const q = query.value.trim().toLowerCase();
	return (vms.value ?? [])
		.filter(
			vm =>
				vm.id.includes(q) ||
				(vm.name ?? '').toLowerCase().includes(q) ||
				(props.admin && ((vm.owner ?? '').includes(q) || (vm.node ?? '').includes(q))),
		)
		.toSorted((a, b) => b.created_at.localeCompare(a.created_at));
});

const { selected, allSelected, someSelected, toggle, toggleAll, clear } = useSelection(() => filtered.value.map(vm => vm.id));
const selectedVMs = computed(() => filtered.value.filter(vm => selected.value.has(vm.id)));
const bulkActions: VMAction[] = ['start', 'pause', 'resume', 'hibernate', 'stop'];
const bulkPending = ref(false);
const bulkDeleting = ref(false);

function targets(action: VMAction): SandboxInfo[] {
	return selectedVMs.value.filter(vm => actionsByState[vm.state].includes(action));
}

async function bulk(ids: string[], fn: (id: string) => Promise<unknown>, done: string): Promise<void> {
	bulkPending.value = true;
	try {
		const { ok, error } = await runBulk(ids, fn);
		if (error !== undefined) {
			toast.error(error);
		}
		if (ok > 0) {
			toast.info(`${plural(ok, 'machine')} ${done}`);
		}
		await refresh();
	} finally {
		bulkPending.value = false;
	}
}

function bulkAct(action: VMAction): Promise<void> {
	const ids = targets(action).map(vm => vm.id);
	return bulk(ids, id => api(vmPath(id, `/${action}`), { method: 'POST' }), `${actionLabels[action].toLowerCase()} requested`);
}

async function confirmBulkDelete(): Promise<void> {
	const ids = selectedVMs.value.map(vm => vm.id);
	await bulk(ids, id => api(vmPath(id), { method: 'DELETE' }), 'deleted');
	bulkDeleting.value = false;
	clear();
}

function primary(vm: SandboxInfo): VMAction | undefined {
	return { running: 'pause', paused: 'resume', stopped: 'start', hibernated: 'start', unknown: undefined }[vm.state] as
		| VMAction
		| undefined;
}

async function act(vm: SandboxInfo, action: VMAction): Promise<void> {
	await run(vm.id, action);
	await refresh();
}

async function submitRename(name: string): Promise<void> {
	const vm = renaming.value;
	if (vm !== undefined && (await rename(vm.id, name)) !== undefined) {
		renaming.value = undefined;
		await refresh();
	}
}

async function confirmDelete(): Promise<void> {
	const vm = deleting.value;
	if (vm !== undefined && (await remove(vm.id))) {
		deleting.value = undefined;
		await refresh();
	}
}

async function onEgressAttached(): Promise<void> {
	changingEgress.value = undefined;
	await refresh();
}

async function onCreated(vm: SandboxInfo): Promise<void> {
	creating.value = false;
	await navigateTo(`${prefix.value}/machines/${vm.id}`);
}
</script>

<template>
	<div class="flex flex-col gap-5 p-4 sm:p-6">
		<PageHeader :title="admin ? 'All machines' : 'Machines'" :count="vms?.length">
			<BulkBar v-if="selected.size > 0" :count="selected.size" @clear="clear">
				<AppButton
					v-for="a in bulkActions"
					:key="a"
					:icon="actionIcons[a]"
					:disabled="bulkPending || targets(a).length === 0"
					@click="bulkAct(a)"
				>
					{{ actionLabels[a] }}
				</AppButton>
				<AppButton variant="danger" icon="lucide:trash-2" :disabled="bulkPending" @click="bulkDeleting = true">Delete</AppButton>
			</BulkBar>
			<AppButton v-else-if="!admin" variant="primary" icon="lucide:plus" @click="creating = true">Create machine</AppButton>
		</PageHeader>

		<label class="flex w-full items-center gap-2 rounded-xl border border-line bg-panel px-3 py-2 focus-within:border-muted sm:w-80">
			<Icon name="lucide:search" class="size-4 text-subtle" />
			<input
				v-model="query"
				type="search"
				:placeholder="admin ? 'Search by name, ID, owner or node' : 'Search by name or ID'"
				class="min-w-0 flex-1 bg-transparent outline-none"
			/>
		</label>

		<div class="rounded-2xl border border-line">
			<table class="w-full border-collapse text-left">
				<thead class="text-[11px] tracking-wider text-subtle uppercase">
					<tr class="border-b border-line">
						<th class="w-10 pl-3">
							<SelectCheckbox :checked="allSelected" :indeterminate="someSelected" label="Select all machines" @toggle="toggleAll" />
						</th>
						<th class="px-4 py-2.5 font-medium">Name</th>
						<th v-if="admin" class="hidden px-4 py-2.5 font-medium md:table-cell">Owner</th>
						<th v-if="admin" class="hidden px-4 py-2.5 font-medium xl:table-cell">Node</th>
						<th class="px-4 py-2.5 font-medium">State</th>
						<th class="hidden px-4 py-2.5 font-medium md:table-cell">Resources</th>
						<th class="hidden px-4 py-2.5 font-medium xl:table-cell">Image</th>
						<th class="hidden px-4 py-2.5 font-medium sm:table-cell">Last active</th>
						<th class="hidden px-4 py-2.5 font-medium lg:table-cell">Created</th>
						<th class="w-24" />
					</tr>
				</thead>
				<tbody ref="rows">
					<tr
						v-for="vm in filtered"
						:key="vm.id"
						class="cursor-pointer border-b border-line last:border-0 hover:bg-raised/60"
						@click="navigateTo(`${prefix}/machines/${vm.id}`)"
					>
						<td class="py-3 pl-3" @click.stop>
							<SelectCheckbox :checked="selected.has(vm.id)" :label="`Select ${vm.name || vm.id}`" @toggle="toggle(vm.id)" />
						</td>
						<td class="px-4 py-3">
							<div v-if="vm.name" class="flex flex-col">
								<span class="font-medium">{{ vm.name }}</span>
								<span class="font-mono text-[12px] text-subtle">{{ vm.id }}</span>
							</div>
							<span v-else class="font-mono font-medium">{{ vm.id }}</span>
						</td>
						<td v-if="admin" class="hidden px-4 py-3 md:table-cell" :class="vm.owner ? '' : 'text-subtle'">{{ vm.owner ?? '—' }}</td>
						<td v-if="admin" class="hidden px-4 py-3 text-muted xl:table-cell">{{ vm.node ?? '—' }}</td>
						<td class="px-4 py-3"><StateBadge :state="vm.state" :ready="vm.ready" /></td>
						<td class="hidden px-4 py-3 md:table-cell"><ShapeBadges :shape="vm.shape" /></td>
						<td class="hidden px-4 py-3 font-mono text-muted xl:table-cell">{{ vm.image.id }}</td>
						<td class="hidden px-4 py-3 text-muted sm:table-cell">{{ formatRelative(vm.last_active_at) }}</td>
						<td class="hidden px-4 py-3 text-muted lg:table-cell">{{ formatRelative(vm.created_at) }}</td>
						<td class="px-2 py-3" @click.stop>
							<div class="flex items-center justify-end gap-1">
								<button
									v-if="primary(vm)"
									type="button"
									:disabled="busy.has(vm.id)"
									class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg disabled:opacity-50"
									:aria-label="actionLabels[primary(vm)!]"
									@click="act(vm, primary(vm)!)"
								>
									<Icon
										:name="busy.has(vm.id) ? 'lucide:loader-circle' : actionIcons[primary(vm)!]"
										class="size-4"
										:class="{ 'animate-spin': busy.has(vm.id) }"
									/>
								</button>
								<VMActionsMenu
									:state="vm.state"
									:disabled="busy.has(vm.id)"
									@open="navigateTo(`${prefix}/machines/${vm.id}`)"
									@rename="renaming = vm"
									@egress="changingEgress = vm"
									@action="a => act(vm, a)"
									@snapshot="snapshot(vm.id)"
									@delete="deleting = vm"
								/>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
			<p v-if="vms !== undefined && filtered.length === 0" class="px-4 py-10 text-center text-muted">
				{{ vms.length === 0 ? 'No machines yet.' : 'No machines match the search.' }}
			</p>
			<p v-if="vms === undefined" class="flex justify-center px-4 py-10 text-muted">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
			</p>
		</div>

		<CreateMachineDialog v-if="!admin" :open="creating" @close="creating = false" @created="onCreated" />
		<RenameMachineDialog
			:vm="renaming"
			:pending="renaming !== undefined && busy.has(renaming.id)"
			@close="renaming = undefined"
			@rename="submitRename"
		/>
		<EgressAttachDialog :vm="changingEgress" :admin="admin" @close="changingEgress = undefined" @attached="onEgressAttached" />
		<ConfirmDialog
			:open="deleting !== undefined"
			title="Delete machine"
			confirm-label="Delete"
			:pending="deleting !== undefined && busy.has(deleting.id)"
			@close="deleting = undefined"
			@confirm="confirmDelete"
		>
			<span class="text-fg" :class="{ 'font-mono': !deleting?.name }">{{ deleting?.name || deleting?.id }}</span> and its disk are deleted.
			Snapshots are kept.
		</ConfirmDialog>
		<ConfirmDialog
			:open="bulkDeleting"
			title="Delete machines"
			confirm-label="Delete"
			:pending="bulkPending"
			@close="bulkDeleting = false"
			@confirm="confirmBulkDelete"
		>
			<span class="text-fg">{{ plural(selected.size, 'machine') }}</span> and
			{{ selected.size === 1 ? 'its disk are' : 'their disks are' }} deleted. Snapshots are kept.
		</ConfirmDialog>
	</div>
</template>
