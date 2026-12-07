<script setup lang="ts">
import type { EgressPolicy } from '@chan-mai/sandbox';

// savedは値を保存済みのクレデンシャル名
const props = defineProps<{ name: string; policy: EgressPolicy; saved?: string[]; pending: boolean; submitLabel: string }>();
const emit = defineEmits<{ cancel: []; save: [{ name: string; policy: EgressPolicy }] }>();
const toast = useToast();

const modes = ['Visual', 'JSON'] as const;
const mode = ref<(typeof modes)[number]>('Visual');
const name = ref(props.name);
const policy = ref<EgressPolicy>(structuredClone(toRaw(props.policy)));
const text = ref('');

function parse(): EgressPolicy | undefined {
	try {
		return JSON.parse(text.value) as EgressPolicy;
	} catch {
		toast.error(new Error('Policy is not valid JSON'));
		return undefined;
	}
}

function switchMode(next: (typeof modes)[number]): void {
	if (next === mode.value) {
		return;
	}
	if (next === 'JSON') {
		text.value = JSON.stringify(policy.value, null, 2);
	} else {
		const p = parse();
		if (p === undefined) {
			return;
		}
		p.rules ??= [];
		policy.value = p;
	}
	mode.value = next;
}

function submit(): void {
	const p = mode.value === 'JSON' ? parse() : policy.value;
	if (p !== undefined) {
		emit('save', { name: name.value.trim(), policy: p });
	}
}
</script>

<template>
	<form class="flex flex-col gap-5" @submit.prevent="submit">
		<label class="grid max-w-md grid-cols-[4rem_minmax(0,1fr)] items-center gap-3">
			<span class="text-muted">Name</span>
			<input
				v-model="name"
				type="text"
				maxlength="64"
				required
				autocomplete="off"
				placeholder="github-readonly"
				class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
			/>
		</label>
		<div role="tablist" class="flex w-fit gap-0.5 rounded-xl bg-raised p-1">
			<button
				v-for="m in modes"
				:key="m"
				type="button"
				role="tab"
				:aria-selected="mode === m"
				class="rounded-lg px-3 py-1 outline-none"
				:class="mode === m ? 'bg-panel font-semibold text-fg shadow-sm' : 'text-muted hover:text-fg'"
				@click="switchMode(m)"
			>
				{{ m }}
			</button>
		</div>
		<EgressVisualEditor v-if="mode === 'Visual'" v-model="policy" :saved="saved" />
		<EgressJsonEditor v-else v-model="text" />
		<div class="flex justify-end gap-2">
			<AppButton @click="emit('cancel')">Cancel</AppButton>
			<AppButton type="submit" variant="primary" :disabled="pending">{{ submitLabel }}</AppButton>
		</div>
	</form>
</template>
