<script setup lang="ts">
const { toasts, dismiss } = useToast();
const motion = useMotion('slide');
</script>

<template>
	<div class="pointer-events-none fixed right-4 bottom-4 z-[60] flex w-80 flex-col gap-2" aria-live="polite">
		<TransitionGroup :css="false" @enter="motion.onEnter" @leave="motion.onLeave">
			<div
				v-for="t in toasts"
				:key="t.id"
				class="pointer-events-auto flex items-start gap-2 rounded-2xl border bg-panel px-3.5 py-3 shadow-xl"
				:class="t.kind === 'error' ? 'border-danger/50' : 'border-line'"
			>
				<Icon
					:name="t.kind === 'error' ? 'lucide:circle-alert' : 'lucide:circle-check'"
					class="mt-0.5 size-4 shrink-0"
					:class="t.kind === 'error' ? 'text-danger' : 'text-ok'"
				/>
				<p class="min-w-0 flex-1 break-words">{{ t.message }}</p>
				<button type="button" class="text-subtle hover:text-fg" aria-label="Dismiss" @click="dismiss(t.id)">
					<Icon name="lucide:x" class="size-4" />
				</button>
			</div>
		</TransitionGroup>
	</div>
</template>
