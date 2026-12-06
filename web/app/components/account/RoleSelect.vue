<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { Role } from '@chan-mai/sandbox';

const role = defineModel<Role>({ required: true });
defineProps<{ disabled?: boolean }>();
const roles: Role[] = ['user', 'admin'];
</script>

<template>
	<Listbox v-model="role" :disabled="disabled">
		<div class="relative">
			<ListboxButton class="flex w-full items-center justify-between rounded-xl border border-line bg-canvas px-3 py-2 disabled:opacity-60">
				{{ role }}
				<Icon name="lucide:chevrons-up-down" class="size-3.5 text-subtle" />
			</ListboxButton>
			<ListboxOptions class="absolute z-10 mt-1 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none">
				<ListboxOption v-for="r in roles" :key="r" v-slot="{ active, selected }" :value="r">
					<span class="flex items-center justify-between rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
						{{ r }}
						<Icon v-if="selected" name="lucide:check" class="size-3.5" />
					</span>
				</ListboxOption>
			</ListboxOptions>
		</div>
	</Listbox>
</template>
