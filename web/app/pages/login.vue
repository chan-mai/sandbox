<script setup lang="ts">
definePageMeta({ layout: false });

const pending = ref(false);
const error = ref('');
const card = ref<HTMLElement>();

onMounted(async () => {
	if (card.value !== undefined) {
		staggerIn(card.value);
	}
	if (await setupRequired().catch(() => false)) {
		await navigateTo('/enroll', { replace: true });
	}
});

async function signIn(): Promise<void> {
	pending.value = true;
	error.value = '';
	try {
		useAuthSession().value = await signInWithPasskey();
		await navigateTo('/machines');
	} catch (err) {
		if (!isPasskeyCancel(err)) {
			error.value = errorMessage(err);
		}
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="grid min-h-dvh place-items-center px-4">
		<div ref="card" class="flex w-full max-w-sm flex-col gap-4 rounded-3xl border border-line bg-panel p-7 shadow-sm">
			<h1 class="flex items-center gap-2 text-lg font-semibold">
				<Icon name="lucide:boxes" class="size-5" />
				Sandbox
			</h1>
			<p v-if="error" class="text-danger">{{ error }}</p>
			<button
				type="button"
				:disabled="pending"
				class="flex items-center justify-center gap-2 rounded-xl bg-accent px-3 py-2 font-medium text-white disabled:opacity-60"
				@click="signIn"
			>
				<Icon name="lucide:key-round" class="size-4" />
				Sign in with passkey
			</button>
		</div>
	</div>
</template>
