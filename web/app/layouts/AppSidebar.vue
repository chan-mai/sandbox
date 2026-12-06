<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue';

const nav = [
	{ to: '/machines', label: 'Machines', icon: 'lucide:box' },
	{ to: '/snapshots', label: 'Snapshots', icon: 'lucide:layers' },
	{ to: '/images', label: 'Images', icon: 'lucide:disc-3' },
];

const collapsedKey = 'sidebar-collapsed';
const collapsed = ref(false);
const endpoint = ref<string>();
const motion = useMotion('pop');
const route = useRoute();

onMounted(async () => {
	collapsed.value = localStorage.getItem(collapsedKey) === '1';
	const s = await $fetch<{ endpoint?: string }>('/api/session').catch(() => undefined);
	endpoint.value = s?.endpoint;
});

function toggle(): void {
	collapsed.value = !collapsed.value;
	localStorage.setItem(collapsedKey, collapsed.value ? '1' : '0');
}

async function signOut(): Promise<void> {
	await $fetch('/api/session', { method: 'DELETE' });
	useState('authenticated').value = false;
	await navigateTo('/login');
}
</script>

<template>
	<aside
		class="flex shrink-0 flex-col rounded-3xl border border-line bg-panel py-5 shadow-sm transition-[width] duration-200"
		:class="collapsed ? 'w-[4.25rem] items-center px-2' : 'w-64 px-4'"
	>
		<div class="flex items-center gap-2.5" :class="collapsed ? 'flex-col gap-4' : 'px-2'">
			<NuxtLink to="/machines" class="flex items-center gap-2.5 font-semibold" aria-label="Sandbox">
				<Icon name="lucide:boxes" class="size-5" />
				<span v-if="!collapsed">Sandbox</span>
			</NuxtLink>
			<button
				type="button"
				class="grid size-8 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				:class="{ 'ml-auto': !collapsed }"
				:aria-label="collapsed ? 'Expand sidebar' : 'Collapse sidebar'"
				@click="toggle"
			>
				<Icon :name="collapsed ? 'lucide:panel-left-open' : 'lucide:panel-left-close'" class="size-4" />
			</button>
		</div>

		<nav class="mt-7 flex flex-col gap-1" :class="{ 'items-center': collapsed }">
			<NuxtLink
				v-for="item in nav"
				:key="item.to"
				:to="item.to"
				:title="collapsed ? item.label : undefined"
				class="flex items-center gap-3 rounded-xl transition-colors hover:bg-raised hover:text-fg"
				:class="[
					collapsed ? 'size-10 justify-center' : 'px-3 py-2',
					route.path.startsWith(item.to) ? 'bg-raised font-semibold text-fg' : 'text-muted',
				]"
			>
				<Icon :name="item.icon" class="size-[18px] shrink-0" />
				<span v-if="!collapsed">{{ item.label }}</span>
			</NuxtLink>
		</nav>

		<Menu as="div" class="relative mt-auto" :class="{ 'w-full': !collapsed }">
			<div class="flex items-center gap-3" :class="collapsed ? '' : 'rounded-2xl border border-line py-2.5 pr-2 pl-2.5'">
				<MenuButton v-if="collapsed" class="grid size-9 place-items-center rounded-full bg-accent/10 text-accent" aria-label="Account">
					<Icon name="lucide:server" class="size-4" />
				</MenuButton>
				<template v-else>
					<span class="grid size-9 shrink-0 place-items-center rounded-full bg-accent/10 text-accent">
						<Icon name="lucide:server" class="size-4" />
					</span>
					<div class="flex min-w-0 flex-col">
						<span class="truncate text-[13px] font-semibold">Orchestrator</span>
						<span class="truncate font-mono text-[11px] text-muted">{{ endpoint }}</span>
					</div>
					<MenuButton
						class="ml-auto grid size-7 shrink-0 place-items-center rounded-md text-muted hover:bg-raised hover:text-fg"
						aria-label="Account"
					>
						<Icon name="lucide:ellipsis" class="size-4" />
					</MenuButton>
				</template>
			</div>
			<Transition :css="false" @enter="motion.onEnter" @leave="motion.onLeave">
				<MenuItems
					class="absolute bottom-full z-30 mb-2 flex w-44 origin-bottom-left flex-col rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
					:class="collapsed ? 'left-0' : 'right-0'"
				>
					<MenuItem v-slot="{ active }">
						<button
							type="button"
							class="flex items-center gap-2 rounded-lg px-2 py-1.5 text-left"
							:class="{ 'bg-raised': active }"
							@click="signOut"
						>
							<Icon name="lucide:log-out" class="size-4" />Sign out
						</button>
					</MenuItem>
				</MenuItems>
			</Transition>
		</Menu>
	</aside>
</template>
