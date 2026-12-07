<script setup lang="ts">
import type { EgressLogEntry } from '@chan-mai/sandbox';
import type { EgressMode } from '~/utils/egress';

const props = defineProps<{ vmId: string }>();
const toast = useToast();

const mode = ref<EgressMode>('deny');
const text = ref(egressTemplate);
const pending = ref(false);
const logs = ref<EgressLogEntry[]>();

usePolling(async () => {
	const res = await api<EgressLogEntry[]>(vmPath(props.vmId, '/egress/logs'), { query: { limit: 200 } });
	logs.value = res.toReversed();
}, 5000);

async function apply(): Promise<void> {
	pending.value = true;
	try {
		const policy = egressPolicy(mode.value, text.value);
		await api(vmPath(props.vmId, '/egress'), {
			method: 'PUT',
			headers: { 'content-type': 'application/json' },
			body: JSON.stringify(policy),
		});
		toast.info('Egress policy replaced');
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="flex flex-col divide-y divide-line">
		<section class="flex flex-col gap-3 pb-5">
			<h2 class="text-[11px] tracking-wider text-subtle uppercase">Replace policy</h2>
			<form class="flex max-w-xl flex-col gap-3" @submit.prevent="apply">
				<EgressPolicyField v-model:mode="mode" v-model:text="text" />
				<div class="flex justify-end">
					<AppButton type="submit" variant="primary" icon="lucide:shield-check" :disabled="pending">Replace</AppButton>
				</div>
			</form>
		</section>
		<section class="flex flex-col gap-3 pt-5">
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
							<td class="max-w-56 truncate px-4 py-2 font-mono">{{ l.host }}</td>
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
