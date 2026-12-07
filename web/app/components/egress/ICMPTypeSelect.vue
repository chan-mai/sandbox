<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { ICMPType } from '@chan-mai/sandbox';

defineProps<{ id?: string }>();
// 未選択で全タイプ
const types = defineModel<ICMPType[] | undefined>({ required: true });
</script>

<template>
	<Listbox :model-value="types ?? []" multiple @update:model-value="(v: ICMPType[]) => (types = v.length ? v : undefined)">
		<div class="relative">
			<ListboxButton
				:id="id"
				class="flex w-full items-center justify-between gap-2 rounded-lg border border-line bg-canvas px-2.5 py-1.5 font-mono"
			>
				<span class="truncate" :class="{ 'text-subtle': !types?.length }">{{ types?.length ? types.join(', ') : 'All types' }}</span>
				<Icon name="lucide:chevrons-up-down" class="size-3.5 shrink-0 text-subtle" />
			</ListboxButton>
			<ListboxOptions
				class="absolute z-10 mt-1 max-h-60 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
			>
				<ListboxOption v-for="t in icmpTypes" :key="t" v-slot="{ active, selected }" :value="t">
					<span class="flex items-center gap-2 rounded-lg px-2 py-1.5 font-mono" :class="{ 'bg-raised': active }">
						{{ t }}
						<Icon v-if="selected" name="lucide:check" class="ml-auto size-3.5" />
					</span>
				</ListboxOption>
			</ListboxOptions>
		</div>
	</Listbox>
</template>
