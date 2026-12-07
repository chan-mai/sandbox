<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { EgressMode } from '~/utils/egress';

const mode = defineModel<EgressMode>('mode', { required: true });
const text = defineModel<string>('text', { required: true });

const selected = computed({
	get: () => egressModes.find(m => m.value === mode.value) ?? egressModes[0],
	set: m => {
		if (m !== undefined) {
			mode.value = m.value;
		}
	},
});
</script>

<template>
	<div class="flex flex-col gap-2">
		<Listbox v-model="selected" by="value">
			<div class="relative">
				<ListboxButton class="flex w-full items-center justify-between rounded-xl border border-line bg-canvas px-3 py-2">
					{{ selected?.label }}
					<Icon name="lucide:chevrons-up-down" class="size-3.5 text-subtle" />
				</ListboxButton>
				<ListboxOptions
					class="absolute z-10 mt-1 max-h-60 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
				>
					<ListboxOption v-for="m in egressModes" :key="m.value" v-slot="{ active, selected: isSelected }" :value="m">
						<span class="flex items-center justify-between rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
							{{ m.label }}
							<Icon v-if="isSelected" name="lucide:check" class="size-3.5" />
						</span>
					</ListboxOption>
				</ListboxOptions>
			</div>
		</Listbox>
		<textarea
			v-if="mode === 'custom'"
			v-model="text"
			rows="10"
			spellcheck="false"
			aria-label="Egress policy JSON"
			class="rounded-xl border border-line bg-canvas px-3 py-2 font-mono text-xs outline-none focus:border-muted"
		/>
	</div>
</template>
