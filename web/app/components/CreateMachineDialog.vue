<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { SandboxInfo } from '@chan-mai/sandbox';

defineProps<{ open: boolean }>();
const emit = defineEmits<{ close: []; created: [SandboxInfo] }>();
const toast = useToast();

type Option = { value: number | undefined; label: string };

const imageDefault: Option = { value: undefined, label: 'Image default' };
const serverDefault: Option = { value: undefined, label: 'Server default' };
const cpuOptions: Option[] = [imageDefault, ...[1, 2, 4, 8].map(v => ({ value: v, label: `${v} vCPU` }))];
const memoryOptions: Option[] = [imageDefault, ...[1024, 2048, 4096, 8192, 16384].map(v => ({ value: v, label: formatMemory(v) }))];
const idleOptions: Option[] = [
	serverDefault,
	{ value: 600, label: '10m' },
	{ value: 1800, label: '30m' },
	{ value: 3600, label: '1h' },
	{ value: 0, label: 'Never' },
];

const name = ref('');
const cpu = ref(imageDefault);
const memory = ref(imageDefault);
const idle = ref(serverDefault);
const { policies } = useEgressPolicies();
const egressPolicy = ref('deny-all');
const env = ref<EnvRow[]>([]);
const pending = ref(false);

const fields = computed(() => [
	{ label: 'vCPUs', model: cpu, options: cpuOptions },
	{ label: 'Memory', model: memory, options: memoryOptions },
	{ label: 'Auto-hibernate', model: idle, options: idleOptions },
]);

async function submit(): Promise<void> {
	pending.value = true;
	try {
		const body: Record<string, unknown> = {};
		if (name.value.trim() !== '') body.name = name.value.trim();
		if (cpu.value.value !== undefined) body.vcpus = cpu.value.value;
		if (memory.value.value !== undefined) body.memory_mib = memory.value.value;
		if (idle.value.value !== undefined) body.idle_timeout = idle.value.value;
		body.egress_policy = egressPolicy.value;
		const vars = envBody(env.value);
		if (Object.keys(vars).length > 0) body.env = vars;
		emit('created', await api<SandboxInfo>('/v1/vms', { method: 'POST', body }));
		name.value = '';
		env.value = [];
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<AppDialog :open="open" title="Create machine" @close="emit('close')">
		<form class="flex flex-col gap-4" @submit.prevent="submit">
			<label class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Name</span>
				<input
					v-model="name"
					type="text"
					maxlength="64"
					placeholder="Optional"
					autocomplete="off"
					class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
				/>
			</label>
			<div v-for="f in fields" :key="f.label" class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">{{ f.label }}</span>
				<Listbox v-model="f.model.value" by="label">
					<div class="relative">
						<ListboxButton class="flex w-full items-center justify-between rounded-xl border border-line bg-canvas px-3 py-2">
							{{ f.model.value.label }}
							<Icon name="lucide:chevrons-up-down" class="size-3.5 text-subtle" />
						</ListboxButton>
						<ListboxOptions
							class="absolute z-10 mt-1 max-h-60 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
						>
							<ListboxOption v-for="o in f.options" :key="o.label" v-slot="{ active, selected }" :value="o">
								<span class="flex items-center justify-between rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
									{{ o.label }}
									<Icon v-if="selected" name="lucide:check" class="size-3.5" />
								</span>
							</ListboxOption>
						</ListboxOptions>
					</div>
				</Listbox>
			</div>
			<div class="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-3">
				<span class="text-muted">Egress policy</span>
				<EgressPolicySelect v-model="egressPolicy" :policies="policies" />
			</div>
			<EnvFields v-model="env" heading />
			<div class="flex justify-end gap-2">
				<AppButton @click="emit('close')">Cancel</AppButton>
				<AppButton type="submit" variant="primary" :disabled="pending || !envValid(env)">Create</AppButton>
			</div>
		</form>
	</AppDialog>
</template>
