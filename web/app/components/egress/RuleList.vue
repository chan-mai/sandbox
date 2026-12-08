<script setup lang="ts">
import type { EgressPolicy, EgressRule } from '@chan-mai/sandbox';

defineProps<{ policy: EgressPolicy | null }>();

const defaultPorts = { http: '80', https: '443' } as const;

function protocolOf(r: EgressRule): string {
	return r.protocol?.toUpperCase() ?? (blocksAll(r) ? 'All' : 'HTTP(S)');
}

function portsOf(r: EgressRule): string {
	if (blocksAll(r)) {
		return 'All';
	}
	if (r.ports?.length) {
		return r.ports.join(', ');
	}
	if (r.protocol === 'icmp') {
		return r.icmp_types?.join(', ') ?? 'All types';
	}
	if (r.protocol === undefined) {
		return '80, 443';
	}
	return r.protocol === 'http' || r.protocol === 'https' ? defaultPorts[r.protocol] : '—';
}
</script>

<template>
	<p v-if="!policy?.rules.length" class="text-muted">No rules</p>
	<div v-else class="overflow-x-auto">
		<table class="w-full min-w-[48rem] table-fixed border-collapse text-left">
			<thead class="text-[11px] tracking-wider text-subtle uppercase">
				<tr>
					<th class="w-[8%] py-1.5 pr-4 font-medium">Action</th>
					<th class="w-[24%] py-1.5 pr-4 font-medium">Host</th>
					<th class="w-[10%] py-1.5 pr-4 font-medium">Protocol</th>
					<th class="w-[13%] py-1.5 pr-4 font-medium">Ports / Types</th>
					<th class="w-[13%] py-1.5 pr-4 font-medium">Methods</th>
					<th class="w-[15%] py-1.5 pr-4 font-medium">Path</th>
					<th class="py-1.5 font-medium">Credential</th>
				</tr>
			</thead>
			<tbody>
				<tr v-for="(r, i) in policy.rules" :key="i" class="border-t border-line">
					<td class="py-2 pr-4">
						<span
							class="rounded-md border px-1.5 text-[12px]"
							:class="r.action === 'deny' ? 'border-danger/40 bg-danger/10 text-danger' : 'border-ok/40 bg-ok/10 text-ok'"
							>{{ r.action === 'deny' ? 'Deny' : 'Allow' }}</span
						>
					</td>
					<td class="truncate py-2 pr-4 font-mono">{{ r.host }}</td>
					<td class="py-2 pr-4">
						<span class="rounded-md border border-line px-1.5 text-[12px]">{{ protocolOf(r) }}</span>
					</td>
					<td
						class="truncate py-2 pr-4 font-mono"
						:class="{ 'text-subtle': !r.ports?.length && !r.icmp_types?.length && !blocksAll(r) }"
						:title="portsOf(r)"
					>
						{{ portsOf(r) }}
					</td>
					<td class="py-2 pr-4">
						<span v-if="r.methods?.length" class="flex flex-wrap gap-1">
							<span v-for="m in r.methods" :key="m" class="rounded-md bg-raised px-1.5 font-mono text-[12px]">{{ m }}</span>
						</span>
						<span v-else class="text-subtle">{{ isNetworkRule(r) || blocksAll(r) ? '—' : 'Any' }}</span>
					</td>
					<td class="truncate py-2 pr-4 font-mono" :class="{ 'text-subtle': !r.path }">
						{{ r.path ?? (isNetworkRule(r) || blocksAll(r) ? '—' : 'Any') }}
						<span v-if="r.graphql" class="ml-1 rounded-md bg-raised px-1.5 font-sans text-[12px] text-fg">GraphQL</span>
					</td>
					<td class="py-2">
						<span v-if="r.credential" class="inline-flex items-center gap-1 rounded-md border border-line px-1.5 text-[12px]">
							<Icon name="lucide:key-round" class="size-3" />{{ r.credential }}
							<span class="text-subtle">{{ policy.credentials?.[r.credential]?.header }}</span>
						</span>
						<span v-else class="text-subtle">—</span>
					</td>
				</tr>
			</tbody>
		</table>
	</div>
</template>
