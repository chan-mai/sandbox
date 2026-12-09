<script setup lang="ts">
import type { APIKeyInfo } from '@chan-mai/sandbox';

// selected未指定で選択列なし
defineProps<{ apiKeys?: APIKeyInfo[]; selected?: Set<string>; allSelected?: boolean; someSelected?: boolean }>();
const emit = defineEmits<{ delete: [APIKeyInfo]; toggle: [string]; toggleAll: [] }>();
</script>

<template>
	<div class="overflow-x-auto rounded-2xl border border-line">
		<table class="w-full border-collapse text-left whitespace-nowrap">
			<thead class="text-[11px] tracking-wider text-subtle uppercase">
				<tr class="border-b border-line">
					<th v-if="selected" class="w-10 pl-3">
						<SelectCheckbox
							:checked="allSelected ?? false"
							:indeterminate="someSelected"
							label="Select all API keys"
							@toggle="emit('toggleAll')"
						/>
					</th>
					<th class="px-4 py-2.5 font-medium">Name</th>
					<th class="px-4 py-2.5 font-medium">Created</th>
					<th class="px-4 py-2.5 font-medium">Expires</th>
					<th class="px-4 py-2.5 font-medium">Last used</th>
					<th class="w-14" />
				</tr>
			</thead>
			<tbody>
				<tr v-for="k in apiKeys" :key="k.id" class="border-b border-line last:border-0">
					<td v-if="selected" class="py-3 pl-3">
						<SelectCheckbox :checked="selected.has(k.id)" :label="`Select ${k.name}`" @toggle="emit('toggle', k.id)" />
					</td>
					<td class="px-4 py-3">
						<div class="flex flex-col">
							<span class="font-medium">{{ k.name }}</span>
							<span class="font-mono text-[12px] text-subtle">sbx_{{ k.id }}_…</span>
						</div>
					</td>
					<td class="px-4 py-3 text-muted">{{ formatRelative(k.created_at) }}</td>
					<td class="px-4 py-3 text-muted">{{ k.expires_at ? formatRelative(k.expires_at) : 'Never' }}</td>
					<td class="px-4 py-3 text-muted">{{ formatRelative(k.last_used_at) }}</td>
					<td class="px-2 py-3">
						<button
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
							:aria-label="`Delete ${k.name}`"
							@click="emit('delete', k)"
						>
							<Icon name="lucide:trash-2" class="size-4" />
						</button>
					</td>
				</tr>
			</tbody>
		</table>
		<p v-if="apiKeys?.length === 0" class="px-4 py-8 text-center text-muted">No API keys.</p>
		<p v-if="apiKeys === undefined" class="flex justify-center px-4 py-8 text-muted">
			<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
		</p>
	</div>
</template>
