<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue';

// drawerは狭い画面のドロワー表示, 折りたたみなし
const props = defineProps<{ drawer?: boolean }>();
const emit = defineEmits<{ close: [] }>();

const nav = [
	{ to: '/machines', label: 'Machines', icon: 'lucide:box' },
	{ to: '/snapshots', label: 'Snapshots', icon: 'lucide:layers' },
	{ to: '/images', label: 'Images', icon: 'lucide:disc-3' },
	{ to: '/egress-policies', label: 'Egress policies', icon: 'lucide:shield' },
	{ to: '/api-keys', label: 'API keys', icon: 'lucide:key-round' },
];

const adminNav = [
	{ to: '/admin/machines', label: 'All machines', icon: 'lucide:boxes' },
	{ to: '/admin/snapshots', label: 'All snapshots', icon: 'lucide:layers-2' },
	{ to: '/admin/users', label: 'Users', icon: 'lucide:users' },
	{ to: '/admin/nodes', label: 'Nodes', icon: 'lucide:server' },
];

const collapsedKey = 'sidebar-collapsed';
const collapsedSetting = ref(false);
const collapsed = computed(() => !props.drawer && collapsedSetting.value);
const session = useAuthSession();
const motion = useMotion('pop');
const route = useRoute();

const sections = computed(() =>
	session.value?.role === 'admin'
		? [
				{ label: undefined, items: nav },
				{ label: 'Admin', items: adminNav },
			]
		: [{ label: undefined, items: nav }],
);

onMounted(() => {
	collapsedSetting.value = localStorage.getItem(collapsedKey) === '1';
});

function toggle(): void {
	if (props.drawer) {
		emit('close');
		return;
	}
	collapsedSetting.value = !collapsedSetting.value;
	localStorage.setItem(collapsedKey, collapsedSetting.value ? '1' : '0');
}

async function signOut(): Promise<void> {
	await $fetch('/api/session', { method: 'DELETE' });
	session.value = null;
	await navigateTo('/login');
}
</script>

<template>
	<aside
		class="flex shrink-0 flex-col rounded-3xl border border-line bg-panel py-5 shadow-sm transition-[width] duration-200"
		:class="[collapsed ? 'w-[4.25rem] items-center px-2' : 'w-64 px-4', { 'h-full': drawer }]"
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
				:aria-label="drawer ? 'Close menu' : collapsed ? 'Expand sidebar' : 'Collapse sidebar'"
				@click="toggle"
			>
				<Icon :name="drawer ? 'lucide:x' : collapsed ? 'lucide:panel-left-open' : 'lucide:panel-left-close'" class="size-4" />
			</button>
		</div>

		<nav class="mt-7 flex flex-col gap-6" :class="{ 'items-center': collapsed }">
			<div v-for="section in sections" :key="section.label ?? ''" class="flex flex-col gap-1" :class="{ 'items-center': collapsed }">
				<span v-if="section.label && !collapsed" class="px-3 pb-1 text-[11px] tracking-wider text-subtle uppercase">{{
					section.label
				}}</span>
				<span v-else-if="section.label" class="mb-1 h-px w-8 bg-line" aria-hidden="true" />
				<NuxtLink
					v-for="item in section.items"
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
			</div>
		</nav>

		<Menu as="div" class="relative mt-auto" :class="{ 'w-full': !collapsed }">
			<div class="flex items-center gap-3" :class="collapsed ? '' : 'rounded-2xl border border-line py-2.5 pr-2 pl-2.5'">
				<MenuButton v-if="collapsed" class="grid size-9 place-items-center rounded-full bg-accent/10 text-accent" aria-label="Account">
					<Icon name="lucide:user" class="size-4" />
				</MenuButton>
				<template v-else>
					<span class="grid size-9 shrink-0 place-items-center rounded-full bg-accent/10 text-accent">
						<Icon name="lucide:user" class="size-4" />
					</span>
					<div class="flex min-w-0 flex-col">
						<span class="truncate text-[13px] font-semibold">{{ session?.user }}</span>
						<span class="truncate text-[11px] text-muted">{{ session?.role }}</span>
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
						<NuxtLink to="/account" class="flex items-center gap-2 rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
							<Icon name="lucide:user-round" class="size-4" />Account
						</NuxtLink>
					</MenuItem>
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
