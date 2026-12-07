<script setup lang="ts">
import { Dialog, DialogPanel, DialogTitle } from '@headlessui/vue';
import { gsap } from 'gsap';

// wideは編集フォーム用
const props = defineProps<{ open: boolean; title: string; wide?: boolean }>();
const emit = defineEmits<{ close: [] }>();

// 退場アニメーション完了まで表示継続
const visible = ref(false);
const overlay = ref<HTMLElement>();
const panel = ref<{ $el: HTMLElement }>();

watch(
	() => props.open,
	async open => {
		if (open) {
			visible.value = true;
			await nextTick();
			if (overlay.value === undefined || panel.value === undefined) {
				return;
			}
			gsap.fromTo(overlay.value, { autoAlpha: 0 }, { autoAlpha: 1, duration: motionDuration(0.2) });
			gsap.fromTo(
				panel.value.$el,
				{ autoAlpha: 0, scale: 0.96, y: 8 },
				{ autoAlpha: 1, scale: 1, y: 0, duration: motionDuration(0.22), ease: 'power2.out' },
			);
			return;
		}
		if (overlay.value !== undefined && panel.value !== undefined) {
			await Promise.all([
				gsap.to(overlay.value, { autoAlpha: 0, duration: motionDuration(0.15) }),
				gsap.to(panel.value.$el, { autoAlpha: 0, scale: 0.96, duration: motionDuration(0.15), ease: 'power2.in' }),
			]);
		}
		visible.value = false;
	},
	{ immediate: true },
);
</script>

<template>
	<Dialog :open="visible" class="relative z-50" @close="emit('close')">
		<div ref="overlay" class="fixed inset-0 bg-black/20" aria-hidden="true" />
		<div class="fixed inset-0 grid place-items-center p-3 sm:p-4">
			<DialogPanel
				ref="panel"
				class="flex max-h-full w-full flex-col gap-5 overflow-y-auto rounded-3xl border border-line bg-panel p-5 shadow-2xl sm:p-6"
				:class="wide ? 'max-w-4xl' : 'max-w-md'"
			>
				<DialogTitle class="text-base font-semibold">{{ title }}</DialogTitle>
				<slot />
			</DialogPanel>
		</div>
	</Dialog>
</template>
