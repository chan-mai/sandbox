<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue';

import type { EgressCredential, EgressPolicy, EgressRule } from '@chan-mai/sandbox';

// savedは値を保存済みのクレデンシャル名
defineProps<{ saved?: string[] }>();
const policy = defineModel<EgressPolicy>({ required: true });

type Protocol = NonNullable<EgressRule['protocol']> | '';
const protocols: { value: Protocol; label: string }[] = [
	{ value: '', label: 'HTTP(S)' },
	{ value: 'http', label: 'HTTP' },
	{ value: 'https', label: 'HTTPS' },
	{ value: 'tcp', label: 'TCP' },
	{ value: 'udp', label: 'UDP' },
	{ value: 'icmp', label: 'ICMP' },
];
const field = 'min-w-0 rounded-lg border border-line bg-canvas px-2.5 py-1.5 outline-none focus:border-muted';

const credentialNames = computed(() => Object.keys(policy.value.credentials ?? {}));

function addRule(rule: EgressRule): void {
	policy.value.rules.push(structuredClone(rule));
}

function move(i: number, d: -1 | 1): void {
	const rules = policy.value.rules;
	const [r] = rules.splice(i, 1);
	if (r !== undefined) {
		rules.splice(i + d, 0, r);
	}
}

function setProtocol(r: EgressRule, value: Protocol): void {
	if (value === '') {
		delete r.protocol;
	} else {
		r.protocol = value;
	}
	if (isNetworkRule(r)) {
		delete r.methods;
		delete r.path;
		delete r.graphql;
		delete r.credential;
		if (r.protocol === 'icmp') {
			delete r.ports;
		} else {
			delete r.icmp_types;
			r.ports ??= [];
		}
	} else {
		delete r.ports;
		delete r.icmp_types;
		if (r.protocol === 'http') {
			delete r.credential;
		}
	}
}

function setAction(r: EgressRule, value: string): void {
	if (value === 'deny') {
		r.action = 'deny';
		delete r.credential;
	} else {
		delete r.action;
	}
}

function protocolLabel(r: EgressRule, p: { value: Protocol; label: string }): string {
	return p.value === '' && blocksAll(r) ? 'All' : p.label;
}

function setText(r: EgressRule, key: 'path' | 'credential', value: string): void {
	if (value === '') {
		delete r[key];
	} else {
		r[key] = value;
	}
}

function setMethods(r: EgressRule, text: string): void {
	const methods = text
		.split(',')
		.map(s => s.trim().toUpperCase())
		.filter(Boolean);
	if (methods.length === 0) {
		delete r.methods;
	} else {
		r.methods = methods;
	}
}

function addCredential(): void {
	// 名前未入力の行は1つまで
	const creds = (policy.value.credentials ??= {});
	creds[''] ??= { header: '' };
}

// 参照中の規則も追従
function renameCredential(from: string, to: string): void {
	const creds = policy.value.credentials;
	if (creds === undefined || to === '' || to === from || creds[to] !== undefined) {
		return;
	}
	policy.value.credentials = Object.fromEntries(Object.entries(creds).map(([k, v]) => [k === from ? to : k, v]));
	for (const r of policy.value.rules) {
		if (r.credential === from) {
			r.credential = to;
		}
	}
}

function removeCredential(name: string): void {
	const creds = policy.value.credentials;
	if (creds !== undefined) {
		delete creds[name];
	}
	for (const r of policy.value.rules) {
		if (r.credential === name) {
			delete r.credential;
		}
	}
}

function setValue(c: EgressCredential, value: string): void {
	if (value === '') {
		delete c.value;
	} else {
		c.value = value;
	}
}
</script>

<template>
	<div class="flex flex-col gap-6">
		<section class="flex flex-col gap-3">
			<div class="flex items-center justify-between">
				<h2 class="text-[11px] tracking-wider text-subtle uppercase">Rules</h2>
				<Menu as="div" class="relative">
					<MenuButton class="flex items-center gap-1 rounded-lg px-2 py-1 text-muted hover:bg-raised hover:text-fg">
						<Icon name="lucide:plus" class="size-3.5" />Add rule
					</MenuButton>
					<MenuItems
						class="absolute right-0 z-30 mt-1 flex w-44 flex-col rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
					>
						<MenuItem v-for="t in ruleTemplates" :key="t.label" v-slot="{ active }">
							<button type="button" class="rounded-md px-2 py-1.5 text-start" :class="{ 'bg-raised': active }" @click="addRule(t.rule)">
								{{ t.label }}
							</button>
						</MenuItem>
					</MenuItems>
				</Menu>
			</div>
			<p v-if="policy.rules.length === 0" class="rounded-xl border border-dashed border-line px-4 py-6 text-center text-muted">
				No rules. All egress traffic is denied.
			</p>
			<div v-for="(r, i) in policy.rules" :key="i" class="flex flex-col gap-2 rounded-xl border border-line p-3">
				<div class="flex items-center gap-2">
					<span class="w-6 text-center text-subtle">{{ i + 1 }}</span>
					<select
						:value="r.action ?? 'allow'"
						:class="[field, r.action === 'deny' ? 'text-danger' : '']"
						class="w-24 shrink-0"
						aria-label="Action"
						@change="setAction(r, ($event.target as HTMLSelectElement).value)"
					>
						<option value="allow">Allow</option>
						<option value="deny">Deny</option>
					</select>
					<select
						:value="r.protocol ?? ''"
						:class="field"
						class="flex-1 sm:w-36 sm:flex-none"
						aria-label="Protocol"
						@change="setProtocol(r, ($event.target as HTMLSelectElement).value as Protocol)"
					>
						<option v-for="p in protocols" :key="p.value" :value="p.value">{{ protocolLabel(r, p) }}</option>
					</select>
					<div class="ml-auto flex">
						<button
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg disabled:opacity-30"
							:disabled="i === 0"
							aria-label="Move up"
							@click="move(i, -1)"
						>
							<Icon name="lucide:arrow-up" class="size-4" />
						</button>
						<button
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg disabled:opacity-30"
							:disabled="i === policy.rules.length - 1"
							aria-label="Move down"
							@click="move(i, 1)"
						>
							<Icon name="lucide:arrow-down" class="size-4" />
						</button>
						<button
							type="button"
							class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
							aria-label="Delete rule"
							@click="policy.rules.splice(i, 1)"
						>
							<Icon name="lucide:trash-2" class="size-4" />
						</button>
					</div>
				</div>
				<div class="grid grid-cols-[5rem_minmax(0,1fr)] items-center gap-2 sm:grid-cols-[6rem_minmax(0,1fr)] sm:pl-8">
					<label :for="`rule-${i}-host`" class="text-muted">Host</label>
					<input
						:id="`rule-${i}-host`"
						v-model.trim="r.host"
						:class="field"
						class="w-full font-mono"
						placeholder="example.com, *.example.com, *, 192.0.2.10 or 192.0.2.0/24"
					/>
					<template v-if="r.protocol === 'tcp' || r.protocol === 'udp'">
						<label :for="`rule-${i}-ports`" class="text-muted">Ports</label>
						<input
							:id="`rule-${i}-ports`"
							:value="r.ports?.join(', ')"
							:class="field"
							class="w-full font-mono"
							placeholder="22, 60000-60100"
							@change="r.ports = parsePorts(($event.target as HTMLInputElement).value)"
						/>
					</template>
					<template v-else-if="r.protocol === 'icmp'">
						<label :for="`rule-${i}-icmp-types`" class="text-muted">Types</label>
						<EgressICMPTypeSelect :id="`rule-${i}-icmp-types`" v-model="r.icmp_types" />
					</template>
					<template v-else>
						<label :for="`rule-${i}-methods`" class="text-muted">Methods</label>
						<input
							:id="`rule-${i}-methods`"
							:value="r.methods?.join(', ')"
							:class="field"
							class="w-full font-mono"
							placeholder="Any (e.g. GET, POST)"
							@change="setMethods(r, ($event.target as HTMLInputElement).value)"
						/>
						<label :for="`rule-${i}-path`" class="text-muted">Path</label>
						<input
							:id="`rule-${i}-path`"
							:value="r.path ?? ''"
							:class="field"
							class="w-full font-mono"
							placeholder="Any (e.g. /repos/**)"
							@change="setText(r, 'path', ($event.target as HTMLInputElement).value.trim())"
						/>
						<template v-if="r.protocol !== 'http' && r.action !== 'deny'">
							<label :for="`rule-${i}-credential`" class="text-muted">Credential</label>
							<select
								:id="`rule-${i}-credential`"
								:value="r.credential ?? ''"
								:class="field"
								class="w-full sm:w-64"
								@change="setText(r, 'credential', ($event.target as HTMLSelectElement).value)"
							>
								<option value="">None</option>
								<option v-for="c in credentialNames" :key="c" :value="c">{{ c }}</option>
							</select>
						</template>
						<template v-if="r.graphql">
							<span class="text-muted">GraphQL</span>
							<span class="text-[12px] text-subtle">Edit in JSON</span>
						</template>
					</template>
				</div>
			</div>
		</section>

		<section class="flex flex-col gap-3">
			<div class="flex items-center justify-between">
				<h2 class="text-[11px] tracking-wider text-subtle uppercase">Credentials</h2>
				<button
					type="button"
					class="flex items-center gap-1 rounded-lg px-2 py-1 text-muted hover:bg-raised hover:text-fg"
					@click="addCredential"
				>
					<Icon name="lucide:plus" class="size-3.5" />Add credential
				</button>
			</div>
			<div
				v-if="credentialNames.length"
				class="grid grid-flow-row-dense grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-2 sm:grid-cols-[10rem_12rem_minmax(0,1fr)_auto]"
			>
				<span class="hidden text-[11px] tracking-wider text-subtle uppercase sm:inline">Name</span>
				<span class="hidden text-[11px] tracking-wider text-subtle uppercase sm:inline">Header</span>
				<span class="hidden text-[11px] tracking-wider text-subtle uppercase sm:inline">Value</span>
				<span class="hidden sm:inline" />
				<template v-for="(c, name) in policy.credentials" :key="name">
					<input
						:value="name"
						:class="field"
						class="w-full font-mono"
						placeholder="github"
						aria-label="Credential name"
						@change="renameCredential(String(name), ($event.target as HTMLInputElement).value.trim())"
					/>
					<input v-model.trim="c.header" :class="field" class="w-full font-mono" placeholder="Authorization" aria-label="Header" />
					<input
						:value="c.value ?? ''"
						type="password"
						autocomplete="new-password"
						:class="field"
						class="col-span-3 w-full font-mono sm:col-span-1"
						:placeholder="saved?.includes(String(name)) ? 'Unchanged' : 'Bearer <token>'"
						aria-label="Value"
						@input="setValue(c, ($event.target as HTMLInputElement).value)"
					/>
					<button
						type="button"
						class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
						aria-label="Delete credential"
						@click="removeCredential(String(name))"
					>
						<Icon name="lucide:trash-2" class="size-4" />
					</button>
				</template>
			</div>
		</section>
	</div>
</template>
