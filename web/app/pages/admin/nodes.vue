<script setup lang="ts">
import type { JoinToken, NodeInfo, NodeStatus } from '~/utils/node';

const nodes = ref<NodeInfo[]>();
const adding = ref(false);
const deleting = ref<NodeInfo>();
const join = ref<{ node: NodeInfo; token: JoinToken }>();
const busy = ref<string>();
const toast = useToast();

const { refresh } = usePolling(async () => {
	nodes.value = (await api<NodeInfo[]>('/v1/admin/nodes')).toSorted((a, b) => a.name.localeCompare(b.name));
}, 5000);

const statusDot: Record<NodeStatus, string> = {
	online: 'bg-ok',
	offline: 'bg-danger',
	pending: 'bg-subtle',
};

async function issueToken(n: NodeInfo): Promise<void> {
	busy.value = n.id;
	try {
		const token = await api<JoinToken>(`/v1/admin/nodes/${encodeURIComponent(n.id)}/join-token`, { method: 'POST' });
		join.value = { node: n, token };
	} catch (err) {
		toast.error(err);
	} finally {
		busy.value = undefined;
	}
}

async function confirmDelete(): Promise<void> {
	const n = deleting.value;
	if (n === undefined) {
		return;
	}
	busy.value = n.id;
	try {
		await api(`/v1/admin/nodes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
		toast.info(`Node ${n.name} deleted`);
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
		<PageHeader title="Nodes" :count="nodes?.length">
			<AppButton icon="lucide:plus" variant="primary" @click="adding = true">Add node</AppButton>
		</PageHeader>
		<div class="overflow-x-auto rounded-2xl border border-line">
			<table class="w-full border-collapse text-left whitespace-nowrap">
				<thead class="text-[11px] tracking-wider text-subtle uppercase">
					<tr class="border-b border-line">
						<th class="px-4 py-2.5 font-medium">Name</th>
						<th class="px-4 py-2.5 font-medium">Status</th>
						<th class="hidden px-4 py-2.5 font-medium 2xl:table-cell">Address</th>
						<th class="hidden px-4 py-2.5 font-medium sm:table-cell">Machines</th>
						<th class="hidden px-4 py-2.5 font-medium md:table-cell">vCPU</th>
						<th class="hidden px-4 py-2.5 font-medium md:table-cell">Free memory</th>
						<th class="hidden px-4 py-2.5 font-medium 2xl:table-cell">Version</th>
						<th class="hidden px-4 py-2.5 font-medium lg:table-cell">Certificate expires</th>
						<th class="w-48" />
					</tr>
				</thead>
				<tbody>
					<tr v-for="n in nodes" :key="n.id" class="border-b border-line last:border-0">
						<td class="px-4 py-3">
							<div class="flex flex-col">
								<span class="font-medium">{{ n.name }}</span>
								<span class="font-mono text-[12px] text-subtle">{{ n.id }}</span>
							</div>
						</td>
						<td class="px-4 py-3">
							<span class="inline-flex items-center gap-1.5 text-muted capitalize">
								<span class="size-1.5 rounded-full" :class="statusDot[n.status]" />
								{{ n.status }}
							</span>
							<span v-if="n.status === 'offline'" class="text-subtle"> · {{ formatRelative(n.last_seen_at) }}</span>
						</td>
						<td class="hidden px-4 py-3 font-mono text-muted 2xl:table-cell">{{ n.address ?? '—' }}</td>
						<td class="hidden px-4 py-3 text-muted sm:table-cell">{{ n.capacity?.vms ?? '—' }}</td>
						<td class="hidden px-4 py-3 text-muted md:table-cell">
							{{ n.capacity ? `${n.capacity.vcpus_allocated} / ${n.capacity.vcpus}` : '—' }}
						</td>
						<td class="hidden px-4 py-3 text-muted md:table-cell">
							{{ n.capacity ? `${formatMemory(n.capacity.memory_free_mib)} / ${formatMemory(n.capacity.memory_mib)}` : '—' }}
						</td>
						<td class="hidden px-4 py-3 font-mono text-muted 2xl:table-cell">{{ n.version ?? '—' }}</td>
						<td class="hidden px-4 py-3 text-muted lg:table-cell">{{ formatRelative(n.cert_expires_at) }}</td>
						<td class="px-4 py-3">
							<div class="flex justify-end gap-2">
								<AppButton icon="lucide:ticket" :disabled="busy !== undefined" @click="issueToken(n)">Join token</AppButton>
								<button
									type="button"
									class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
									aria-label="Delete node"
									:disabled="busy !== undefined"
									@click="deleting = n"
								>
									<Icon name="lucide:trash-2" class="size-4" />
								</button>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
			<p v-if="nodes?.length === 0" class="px-4 py-10 text-center text-muted">No nodes.</p>
			<p v-if="nodes === undefined" class="flex justify-center px-4 py-10 text-muted">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
			</p>
		</div>
		<NodeAddDialog :open="adding" @close="adding = false" @added="refresh" />
		<AppDialog :open="join !== undefined" :title="`Join token for ${join?.node.name}`" @close="join = undefined">
			<div v-if="join" class="flex flex-col gap-4">
				<NodeJoinCommand :join="join.token" />
				<div class="flex justify-end">
					<AppButton variant="primary" @click="join = undefined">Done</AppButton>
				</div>
			</div>
		</AppDialog>
		<ConfirmDialog
			:open="deleting !== undefined"
			title="Delete node"
			confirm-label="Delete"
			:pending="busy !== undefined"
			@close="deleting = undefined"
			@confirm="confirmDelete"
		>
			<span class="text-fg">{{ deleting?.name }}</span> can no longer connect. Its machines and snapshots stay on the host and disappear
			from the gateway.
		</ConfirmDialog>
	</div>
</template>
