<script setup lang="ts">
import type { SandboxInfo, SnapshotInfo } from '@chan-mai/sandbox';
import type { Placed } from '~/utils/node';

// adminは全ユーザ分, 復元不可
const props = defineProps<{ admin?: boolean }>();

const base = computed(() => (props.admin ? '/v1/admin' : '/v1'));
const prefix = computed(() => (props.admin ? '/admin' : ''));

const snapshots = ref<(SnapshotInfo & Placed)[]>();
const deleting = ref<SnapshotInfo>();
const restoring = ref<SnapshotInfo>();
const busy = ref<string>();
const rows = ref<HTMLElement>();
const toast = useToast();

const { refresh } = usePolling(async () => {
	const first = snapshots.value === undefined;
	snapshots.value = (await api<(SnapshotInfo & Placed)[]>(`${base.value}/snapshots`)).toSorted((a, b) =>
		b.created_at.localeCompare(a.created_at),
	);
	if (first) {
		await nextTick();
		if (rows.value !== undefined) {
			staggerIn(rows.value.children);
		}
	}
}, 10000);

const { selected, allSelected, someSelected, toggle, toggleAll, clear } = useSelection(() => (snapshots.value ?? []).map(s => s.id));
const bulkPending = ref(false);
const bulkDeleting = ref(false);

async function confirmBulkDelete(): Promise<void> {
	bulkPending.value = true;
	try {
		const { ok, error } = await runBulk([...selected.value], id =>
			api(`${base.value}/snapshots/${encodeURIComponent(id)}`, { method: 'DELETE' }),
		);
		if (error !== undefined) {
			toast.error(error);
		}
		if (ok > 0) {
			toast.info(`${plural(ok, 'snapshot')} deleted`);
		}
		bulkDeleting.value = false;
		clear();
		await refresh();
	} finally {
		bulkPending.value = false;
	}
}

async function restore(egressPolicy: string, env: Record<string, string>): Promise<void> {
	const s = restoring.value;
	if (s === undefined) {
		return;
	}
	busy.value = s.id;
	try {
		const body = { egress_policy: egressPolicy, env };
		const vm = await api<SandboxInfo>(`/v1/snapshots/${encodeURIComponent(s.id)}/restore`, { method: 'POST', body });
		await navigateTo(`/machines/${vm.id}`);
	} catch (err) {
		toast.error(err);
	} finally {
		busy.value = undefined;
	}
}

async function confirmDelete(): Promise<void> {
	const s = deleting.value;
	if (s === undefined) {
		return;
	}
	busy.value = s.id;
	try {
		await api(`${base.value}/snapshots/${encodeURIComponent(s.id)}`, { method: 'DELETE' });
		toast.info(`Snapshot ${s.id} deleted`);
		deleting.value = undefined;
		await refresh();
	} catch (err) {
		toast.error(err);
	} finally {
		busy.value = undefined;
	}
}
</script>

<template>
	<div class="flex flex-col gap-5 p-4 sm:p-6">
		<PageHeader :title="admin ? 'All snapshots' : 'Snapshots'" :count="snapshots?.length">
			<BulkBar v-if="selected.size > 0" :count="selected.size" @clear="clear">
				<AppButton variant="danger" icon="lucide:trash-2" :disabled="bulkPending" @click="bulkDeleting = true">Delete</AppButton>
			</BulkBar>
		</PageHeader>
		<div class="overflow-x-auto rounded-2xl border border-line">
			<table class="w-full border-collapse text-left whitespace-nowrap">
				<thead class="text-[11px] tracking-wider text-subtle uppercase">
					<tr class="border-b border-line">
						<th class="w-10 pl-3">
							<SelectCheckbox :checked="allSelected" :indeterminate="someSelected" label="Select all snapshots" @toggle="toggleAll" />
						</th>
						<th class="px-4 py-2.5 font-medium">ID</th>
						<th v-if="admin" class="px-4 py-2.5 font-medium">Owner</th>
						<th v-if="admin" class="px-4 py-2.5 font-medium">Node</th>
						<th class="px-4 py-2.5 font-medium">Machine</th>
						<th class="px-4 py-2.5 font-medium">Resources</th>
						<th class="px-4 py-2.5 font-medium">Image</th>
						<th class="px-4 py-2.5 font-medium">Created</th>
						<th class="w-40" />
					</tr>
				</thead>
				<tbody ref="rows">
					<tr v-for="s in snapshots" :key="s.id" class="border-b border-line last:border-0">
						<td class="py-3 pl-3">
							<SelectCheckbox :checked="selected.has(s.id)" :label="`Select ${s.id}`" @toggle="toggle(s.id)" />
						</td>
						<td class="px-4 py-3 font-mono font-medium">{{ s.id }}</td>
						<td v-if="admin" class="px-4 py-3" :class="s.owner ? '' : 'text-subtle'">{{ s.owner ?? '—' }}</td>
						<td v-if="admin" class="px-4 py-3 text-muted">{{ s.node ?? '—' }}</td>
						<td class="px-4 py-3 font-mono text-muted">
							<NuxtLink :to="`${prefix}/machines/${s.vm_id}`" class="hover:text-fg">{{ s.vm_id }}</NuxtLink>
						</td>
						<td class="px-4 py-3"><ShapeBadges :shape="s.shape" /></td>
						<td class="px-4 py-3 font-mono text-muted">{{ s.image.id }}</td>
						<td class="px-4 py-3 text-muted">{{ formatRelative(s.created_at) }}</td>
						<td class="px-4 py-3">
							<div class="flex justify-end gap-2">
								<AppButton v-if="!admin" icon="lucide:rotate-ccw" :disabled="busy !== undefined" @click="restoring = s">Restore</AppButton>
								<button
									type="button"
									class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
									aria-label="Delete snapshot"
									:disabled="busy !== undefined"
									@click="deleting = s"
								>
									<Icon name="lucide:trash-2" class="size-4" />
								</button>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
			<p v-if="snapshots?.length === 0" class="px-4 py-10 text-center text-muted">No snapshots yet.</p>
			<p v-if="snapshots === undefined" class="flex justify-center px-4 py-10 text-muted">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
			</p>
		</div>
		<RestoreSnapshotDialog :snapshot="restoring" :pending="busy !== undefined" @close="restoring = undefined" @restore="restore" />
		<ConfirmDialog
			:open="deleting !== undefined"
			title="Delete snapshot"
			confirm-label="Delete"
			:pending="busy !== undefined"
			@close="deleting = undefined"
			@confirm="confirmDelete"
		>
			<span class="font-mono text-fg">{{ deleting?.id }}</span> is deleted permanently.
		</ConfirmDialog>
		<ConfirmDialog
			:open="bulkDeleting"
			title="Delete snapshots"
			confirm-label="Delete"
			:pending="bulkPending"
			@close="bulkDeleting = false"
			@confirm="confirmBulkDelete"
		>
			<span class="text-fg">{{ plural(selected.size, 'snapshot') }}</span> {{ selected.size === 1 ? 'is' : 'are' }} deleted permanently.
		</ConfirmDialog>
	</div>
</template>
