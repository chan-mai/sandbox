<script setup lang="ts">
import type { EgressLogEntry } from '@chan-mai/sandbox';

const props = defineProps<{ vmId: string }>();
const logs = ref<EgressLogEntry[]>();

usePolling(async () => {
	const res = await api<EgressLogEntry[]>(vmPath(props.vmId, '/egress/logs'), { query: { limit: 200 } });
	logs.value = res.toReversed();
}, 5000);
</script>

<template>
	<div class="flex flex-col">
		<section class="flex flex-col gap-3">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Audit log</h2>
			<div class="overflow-x-auto rounded-2xl border border-line">
				<table class="w-full border-collapse text-left whitespace-nowrap">
					<thead class="text-[11px] tracking-wider text-subtle uppercase">
						<tr class="border-b border-line">
							<th class="px-4 py-2.5 font-medium">Time</th>
							<th class="px-4 py-2.5 font-medium">Decision</th>
							<th class="px-4 py-2.5 font-medium">Protocol</th>
							<th class="px-4 py-2.5 font-medium">Host</th>
							<th class="px-4 py-2.5 font-medium">Request</th>
							<th class="px-4 py-2.5 font-medium">Credential</th>
							<th class="px-4 py-2.5 font-medium">Result</th>
						</tr>
					</thead>
					<tbody>
						<tr v-for="(l, i) in logs" :key="`${l.time}-${i}`" class="border-b border-line last:border-0">
							<td class="px-4 py-2 text-muted">{{ formatDateTime(l.time) }}</td>
							<td class="px-4 py-2" :class="l.decision === 'allow' ? 'text-ok' : 'text-danger'">{{ l.decision }}</td>
							<td class="px-4 py-2 text-muted">{{ l.protocol }}</td>
							<td class="max-w-56 truncate px-4 py-2 font-mono">{{ l.port ? `${l.host}:${l.port}` : l.host }}</td>
							<td class="max-w-72 truncate px-4 py-2 font-mono text-muted">{{ [l.method, l.path].filter(Boolean).join(' ') || '—' }}</td>
							<td class="px-4 py-2 text-muted">{{ l.credential ?? '—' }}</td>
							<td class="px-4 py-2 text-muted" :title="l.reason">{{ l.status ?? l.reason ?? '—' }}</td>
						</tr>
					</tbody>
				</table>
				<p v-if="logs?.length === 0" class="px-4 py-10 text-center text-muted">No egress traffic yet.</p>
				<p v-if="logs === undefined" class="flex justify-center px-4 py-10 text-muted">
					<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
				</p>
			</div>
		</section>
	</div>
</template>
