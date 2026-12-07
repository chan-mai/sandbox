<script setup lang="ts">
import type { ImageStatus } from '~/utils/sandbox';

const images = ref<ImageStatus[]>();
const rows = ref<HTMLElement>();

usePolling(async () => {
	const first = images.value === undefined;
	images.value = (await api<ImageStatus[]>('/v1/images')).toSorted((a, b) => b.registered_at.localeCompare(a.registered_at));
	if (first) {
		await nextTick();
		if (rows.value !== undefined) {
			staggerIn(rows.value.children);
		}
	}
}, 30000);
</script>

<template>
	<div class="flex flex-col gap-5 p-4 sm:p-6">
		<PageHeader title="Images" :count="images?.length" />
		<div class="overflow-x-auto rounded-2xl border border-line">
			<table class="w-full border-collapse text-left whitespace-nowrap">
				<thead class="text-[11px] tracking-wider text-subtle uppercase">
					<tr class="border-b border-line">
						<th class="px-4 py-2.5 font-medium">ID</th>
						<th class="hidden px-4 py-2.5 font-medium 2xl:table-cell">Source</th>
						<th class="hidden px-4 py-2.5 font-medium xl:table-cell">Firecracker</th>
						<th class="px-4 py-2.5 font-medium">Kernel</th>
						<th class="hidden px-4 py-2.5 font-medium sm:table-cell">Machines</th>
						<th class="hidden px-4 py-2.5 font-medium sm:table-cell">Snapshots</th>
						<th class="px-4 py-2.5 font-medium">Registered</th>
					</tr>
				</thead>
				<tbody ref="rows">
					<tr v-for="img in images" :key="img.id" class="border-b border-line last:border-0">
						<td class="px-4 py-3">
							<span class="flex items-center gap-2 font-mono font-medium">
								{{ img.id }}
								<span v-if="img.current" class="rounded-full border border-ok/40 bg-ok/10 px-2 text-[11px] font-normal text-ok"
									>current</span
								>
							</span>
						</td>
						<td class="hidden px-4 py-3 font-mono text-muted 2xl:table-cell" :title="img.source">
							<span class="block max-w-xs truncate">{{ img.source ?? '—' }}</span>
						</td>
						<td class="hidden px-4 py-3 text-muted xl:table-cell">{{ img.firecracker_version }}</td>
						<td class="px-4 py-3 text-muted">{{ img.kernel_version }} ({{ img.arch }})</td>
						<td class="hidden px-4 py-3 text-muted sm:table-cell">{{ img.vms }}</td>
						<td class="hidden px-4 py-3 text-muted sm:table-cell">{{ img.snapshots }}</td>
						<td class="px-4 py-3 text-muted">{{ formatRelative(img.registered_at) }}</td>
					</tr>
				</tbody>
			</table>
			<p v-if="images === undefined" class="flex justify-center px-4 py-10 text-muted">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
			</p>
		</div>
	</div>
</template>
