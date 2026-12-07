<script setup lang="ts">
import type { PasskeyInfo } from '@chan-mai/sandbox';

defineProps<{ passkeys?: PasskeyInfo[] }>();
const emit = defineEmits<{ delete: [PasskeyInfo] }>();
</script>

<template>
	<div class="overflow-x-auto rounded-2xl border border-line">
		<table class="w-full border-collapse text-left whitespace-nowrap">
			<thead class="text-[11px] tracking-wider text-subtle uppercase">
				<tr class="border-b border-line">
					<th class="px-4 py-2.5 font-medium">Name</th>
					<th class="px-4 py-2.5 font-medium">Created</th>
					<th class="px-4 py-2.5 font-medium">Last used</th>
					<th class="w-14" />
				</tr>
			</thead>
			<tbody>
				<tr v-for="p in passkeys" :key="p.id" class="border-b border-line last:border-0">
					<td class="px-4 py-3 font-medium">{{ p.name }}</td>
					<td class="px-4 py-3 text-muted">{{ formatRelative(p.created_at) }}</td>
					<td class="px-4 py-3 text-muted">{{ formatRelative(p.last_used_at) }}</td>
					<td class="px-2 py-3">
						<button
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
							:aria-label="`Delete ${p.name}`"
							@click="emit('delete', p)"
						>
							<Icon name="lucide:trash-2" class="size-4" />
						</button>
					</td>
				</tr>
			</tbody>
		</table>
		<p v-if="passkeys?.length === 0" class="px-4 py-8 text-center text-muted">No passkeys.</p>
		<p v-if="passkeys === undefined" class="flex justify-center px-4 py-8 text-muted">
			<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
		</p>
	</div>
</template>
