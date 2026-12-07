<script setup lang="ts">
import { Dialog, DialogPanel } from '@headlessui/vue';
import { gsap } from 'gsap';
import AppSidebar from './AppSidebar.vue';

// lg未満はサイドバーをドロワー表示
const menuOpen = ref(false);
const visible = ref(false);
const overlay = ref<HTMLElement>();
const panel = ref<{ $el: HTMLElement }>();
const route = useRoute();

watch(
	() => route.path,
	() => (menuOpen.value = false),
);

watch(menuOpen, async open => {
	if (open) {
		visible.value = true;
		await nextTick();
		if (overlay.value === undefined || panel.value === undefined) {
			return;
		}
		gsap.fromTo(overlay.value, { autoAlpha: 0 }, { autoAlpha: 1, duration: motionDuration(0.2) });
		gsap.fromTo(panel.value.$el, { x: -24, autoAlpha: 0 }, { x: 0, autoAlpha: 1, duration: motionDuration(0.22), ease: 'power2.out' });
		return;
	}
	if (overlay.value !== undefined && panel.value !== undefined) {
		await Promise.all([
			gsap.to(overlay.value, { autoAlpha: 0, duration: motionDuration(0.15) }),
			gsap.to(panel.value.$el, { x: -24, autoAlpha: 0, duration: motionDuration(0.15), ease: 'power2.in' }),
		]);
	}
	visible.value = false;
});
</script>

<template>
	<div class="flex h-dvh flex-col gap-2 p-2 sm:gap-3 sm:p-3 lg:flex-row">
		<div class="hidden lg:flex">
			<AppSidebar />
		</div>
		<header class="flex items-center gap-2 px-2 lg:hidden">
			<button
				type="button"
				class="grid size-9 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Open menu"
				@click="menuOpen = true"
			>
				<Icon name="lucide:menu" class="size-5" />
			</button>
			<NuxtLink to="/machines" class="flex items-center gap-2.5 font-semibold">
				<Icon name="lucide:boxes" class="size-5" />
				Sandbox
			</NuxtLink>
		</header>
		<main class="min-h-0 min-w-0 flex-1 overflow-y-auto rounded-3xl border border-line bg-panel shadow-sm">
			<slot />
		</main>
		<Dialog :open="visible" class="relative z-50 lg:hidden" @close="menuOpen = false">
			<div ref="overlay" class="fixed inset-0 bg-black/20" aria-hidden="true" />
			<DialogPanel ref="panel" class="fixed inset-y-0 left-0 flex p-2 sm:p-3">
				<AppSidebar drawer @close="menuOpen = false" />
			</DialogPanel>
		</Dialog>
	</div>
</template>
