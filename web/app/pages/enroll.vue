<script setup lang="ts">
definePageMeta({ layout: false });

const route = useRoute();
const pending = ref(false);
const error = ref('');
const name = ref('');
const enrollment = ref<Enrollment>();
const token = computed(() => new URLSearchParams(route.hash.slice(1)).get('token') ?? '');

onMounted(async () => {
	try {
		if (token.value !== '') {
			enrollment.value = await getEnrollment(token.value);
		} else if (await setupRequired()) {
			enrollment.value = { role: 'admin' };
		} else {
			error.value = 'This link has no enrollment token. Ask an admin for a new link.';
		}
	} catch (err) {
		error.value = errorMessage(err);
	}
});

async function enroll(): Promise<void> {
	pending.value = true;
	error.value = '';
	try {
		const t = token.value === '' ? undefined : token.value;
		useAuthSession().value = await enrollPasskey(t, enrollment.value?.user === undefined ? name.value : undefined);
		await navigateTo('/machines', { replace: true });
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
		<form class="flex w-full max-w-sm flex-col gap-4 rounded-3xl border border-line bg-panel p-7 shadow-sm" @submit.prevent="enroll">
			<h1 class="flex items-center gap-2 text-lg font-semibold">
				<Icon name="lucide:boxes" class="size-5" />
				{{ enrollment?.user ?? 'Create account' }}
			</h1>
			<p v-if="error" class="text-danger">{{ error }}</p>
			<template v-if="enrollment">
				<label v-if="enrollment.user === undefined" class="flex flex-col gap-1.5">
					<span class="text-muted">User name</span>
					<input
						v-model="name"
						required
						maxlength="32"
						pattern="[a-z0-9][a-z0-9._\-]*"
						autocomplete="username"
						autocapitalize="off"
						spellcheck="false"
						class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
					/>
				</label>
				<button
					type="submit"
					:disabled="pending"
					class="flex items-center justify-center gap-2 rounded-xl bg-accent px-3 py-2 font-medium text-white disabled:opacity-60"
				>
					<Icon name="lucide:key-round" class="size-4" />
					Create passkey
				</button>
			</template>
		</form>
	</div>
</template>
