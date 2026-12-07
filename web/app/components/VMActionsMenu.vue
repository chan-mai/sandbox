<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue';

import type { SandboxState } from '@chan-mai/sandbox';
import type { VMAction } from '~/utils/sandbox';

const props = defineProps<{ state: SandboxState; disabled?: boolean }>();
const emit = defineEmits<{ action: [VMAction]; open: []; rename: []; egress: []; snapshot: []; delete: [] }>();
const motion = useMotion('pop');

const actions = computed(() => actionsByState[props.state]);
const canSnapshot = computed(() => props.state === 'running' || props.state === 'paused');
</script>

<template>
	<Menu as="div" class="relative inline-block">
		<MenuButton
			:disabled="disabled"
			class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg disabled:opacity-50"
			aria-label="Actions"
		>
			<Icon name="lucide:ellipsis" class="size-4" />
		</MenuButton>
		<Transition :css="false" @enter="motion.onEnter" @leave="motion.onLeave">
			<MenuItems
				class="absolute right-0 z-30 mt-1 flex w-44 origin-top-right flex-col rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
			>
				<MenuItem v-slot="{ active }">
					<button type="button" class="menu-item" :class="{ 'bg-raised': active }" @click="emit('open')">
						<Icon name="lucide:panel-right-open" class="size-4" />Open
					</button>
				</MenuItem>
				<MenuItem v-slot="{ active }">
					<button type="button" class="menu-item" :class="{ 'bg-raised': active }" @click="emit('rename')">
						<Icon name="lucide:pencil" class="size-4" />Rename
					</button>
				</MenuItem>
				<MenuItem v-slot="{ active }">
					<button type="button" class="menu-item" :class="{ 'bg-raised': active }" @click="emit('egress')">
						<Icon name="lucide:shield" class="size-4" />Egress policy
					</button>
				</MenuItem>
				<MenuItem v-for="a in actions" :key="a" v-slot="{ active }">
					<button type="button" class="menu-item" :class="{ 'bg-raised': active }" @click="emit('action', a)">
						<Icon :name="actionIcons[a]" class="size-4" />{{ actionLabels[a] }}
					</button>
				</MenuItem>
				<MenuItem v-slot="{ active, disabled: off }" :disabled="!canSnapshot">
					<button type="button" class="menu-item" :class="{ 'bg-raised': active, 'opacity-50': off }" @click="emit('snapshot')">
						<Icon name="lucide:save" class="size-4" />Save snapshot
					</button>
				</MenuItem>
				<div class="my-1 h-px bg-line" />
				<MenuItem v-slot="{ active }">
					<button type="button" class="menu-item text-danger" :class="{ 'bg-danger/15': active }" @click="emit('delete')">
						<Icon name="lucide:trash-2" class="size-4" />Delete
					</button>
				</MenuItem>
			</MenuItems>
		</Transition>
	</Menu>
</template>

<style scoped>
.menu-item {
	display: flex;
	align-items: center;
	gap: 0.5rem;
	border-radius: 0.375rem;
	padding: 0.375rem 0.5rem;
	text-align: start;
}
</style>
