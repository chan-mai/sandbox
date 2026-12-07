<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { SavedEgressPolicy } from '@chan-mai/sandbox';

defineProps<{ policies?: SavedEgressPolicy[] }>();
const selected = defineModel<string>({ required: true });
</script>

<template>
	<Listbox v-model="selected">
		<div class="relative">
			<ListboxButton class="flex w-full items-center justify-between rounded-xl border border-line bg-canvas px-3 py-2">
				<span class="truncate">{{ policies?.find(p => p.id === selected)?.name ?? (selected === 'custom' ? 'Custom' : selected) }}</span>
				<Icon name="lucide:chevrons-up-down" class="size-3.5 shrink-0 text-subtle" />
			</ListboxButton>
			<ListboxOptions
				class="absolute z-10 mt-1 max-h-60 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
			>
				<ListboxOption v-for="p in policies" :key="p.id" v-slot="{ active, selected: isSelected }" :value="p.id">
					<span class="flex items-center gap-2 rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
						<span class="truncate">{{ p.name }}</span>
						<span v-if="p.preset" class="text-xs text-subtle">preset</span>
						<Icon v-if="isSelected" name="lucide:check" class="ml-auto size-3.5" />
					</span>
				</ListboxOption>
			</ListboxOptions>
		</div>
	</Listbox>
</template>
