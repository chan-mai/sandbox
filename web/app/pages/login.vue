<script setup lang="ts">
definePageMeta({ layout: false });

const token = ref('');
const pending = ref(false);
const error = ref('');
const card = ref<HTMLElement>();

onMounted(() => {
	if (card.value !== undefined) {
		staggerIn(card.value);
	}
});

async function submit(): Promise<void> {
	pending.value = true;
	error.value = '';
	try {
		await $fetch('/api/session', { method: 'POST', body: { token: token.value } });
		useState('authenticated').value = true;
		await navigateTo('/machines');
	} catch (err) {
		error.value = errorMessage(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="grid min-h-dvh place-items-center px-4">
		<form
			ref="card"
			class="flex w-full max-w-sm flex-col gap-4 rounded-3xl border border-line bg-panel p-7 shadow-sm"
			@submit.prevent="submit"
		>
			<h1 class="flex items-center gap-2 text-lg font-semibold">
				<Icon name="lucide:boxes" class="size-5" />
				Sandbox
			</h1>
			<label class="flex flex-col gap-1.5">
				<span class="text-muted">API token</span>
				<input
					v-model="token"
					type="password"
					autocomplete="current-password"
					required
					class="rounded-xl border border-line bg-canvas px-3 py-2 font-mono outline-none focus:border-muted"
				/>
			</label>
			<p v-if="error" class="text-danger">{{ error }}</p>
			<button type="submit" :disabled="pending" class="rounded-xl bg-accent px-3 py-2 font-medium text-white disabled:opacity-60">
				Sign in
			</button>
		</form>
	</div>
</template>
