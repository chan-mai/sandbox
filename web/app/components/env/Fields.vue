<script setup lang="ts">
defineProps<{ heading?: boolean }>();
const rows = defineModel<EnvRow[]>({ required: true });

const field = 'min-w-0 rounded-lg border border-line bg-canvas px-2.5 py-1.5 outline-none focus:border-muted';
</script>

<template>
	<section class="flex flex-col gap-3">
		<div class="flex items-center" :class="heading ? 'justify-between' : 'justify-end'">
			<h2 v-if="heading" class="text-[11px] tracking-wider text-subtle uppercase">Environment variables</h2>
			<button
				type="button"
				class="flex items-center gap-1 rounded-lg px-2 py-1 text-muted hover:bg-raised hover:text-fg"
				@click="rows.push({ key: '', value: '' })"
			>
				<Icon name="lucide:plus" class="size-3.5" />Add variable
			</button>
		</div>
		<div v-if="rows.length" class="grid grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)_auto] items-center gap-2">
			<template v-for="(r, i) in rows" :key="i">
				<input
					v-model.trim="r.key"
					:readonly="r.saved"
					:class="[field, { 'border-danger': envKeyError(rows, i) }]"
					class="w-full font-mono read-only:text-muted"
					placeholder="NAME"
					autocomplete="off"
					aria-label="Name"
				/>
				<input
					v-model="r.value"
					type="password"
					autocomplete="new-password"
					:class="field"
					class="w-full font-mono"
					:placeholder="r.saved ? 'Unchanged' : 'Value'"
					aria-label="Value"
				/>
				<button
					type="button"
					class="grid size-7 place-items-center rounded-lg text-muted hover:bg-danger/15 hover:text-danger"
					aria-label="Delete variable"
					@click="rows.splice(i, 1)"
				>
					<Icon name="lucide:trash-2" class="size-4" />
				</button>
			</template>
		</div>
	</section>
</template>
