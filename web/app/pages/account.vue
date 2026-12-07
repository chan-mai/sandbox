<script setup lang="ts">
import type { PasskeyInfo, Principal } from '@chan-mai/sandbox';

const toast = useToast();
const session = useAuthSession();
const passkeys = ref<PasskeyInfo[]>();
const userName = ref(session.value?.user ?? '');
const addingPasskey = ref(false);
const passkeyName = ref('');
const deletingPasskey = ref<PasskeyInfo>();
const pending = ref(false);

async function load(): Promise<void> {
	passkeys.value = await api<PasskeyInfo[]>('/v1/me/passkeys');
}

onMounted(() => load().catch(err => toast.error(err)));

async function submit(fn: () => Promise<void>): Promise<void> {
	pending.value = true;
	try {
		await fn();
		await load();
	} catch (err) {
		if (!isPasskeyCancel(err)) {
			toast.error(err);
		}
	} finally {
		pending.value = false;
	}
}

function rename(): Promise<void> {
	return submit(async () => {
		const me = await api<Principal>('/v1/me', { method: 'PATCH', body: { name: userName.value.trim() } });
		session.value = { user: me.user, role: me.role };
		userName.value = me.user;
		toast.info('User name changed');
	});
}

function createPasskey(): Promise<void> {
	return submit(async () => {
		await addPasskey(passkeyName.value.trim());
		addingPasskey.value = false;
		passkeyName.value = '';
		toast.info('Passkey added');
	});
}

function deletePasskey(): Promise<void> {
	return submit(async () => {
		const p = deletingPasskey.value;
		if (p !== undefined) {
			await api(`/v1/me/passkeys/${encodeURIComponent(p.id)}`, { method: 'DELETE' });
			deletingPasskey.value = undefined;
		}
	});
}
</script>

<template>
	<div class="flex flex-col gap-8 p-4 sm:p-6">
		<PageHeader title="Account" />

		<form class="grid max-w-md grid-cols-[6rem_minmax(0,1fr)_auto] items-center gap-3" @submit.prevent="rename">
			<label for="user-name" class="text-muted">User name</label>
			<input
				id="user-name"
				v-model="userName"
				required
				maxlength="32"
				pattern="[a-z0-9][a-z0-9._\-]*"
				autocomplete="username"
				autocapitalize="off"
				spellcheck="false"
				class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
			/>
			<AppButton type="submit" :disabled="pending || userName.trim() === session?.user">Save</AppButton>
			<span class="text-muted">Role</span>
			<span class="col-span-2">{{ session?.role }}</span>
		</form>

		<section class="flex flex-col gap-3">
			<div class="flex items-center">
				<h2 class="text-base font-semibold">Passkeys</h2>
				<AppButton class="ml-auto" icon="lucide:plus" @click="addingPasskey = true">Add passkey</AppButton>
			</div>
			<AccountPasskeyTable :passkeys="passkeys" @delete="p => (deletingPasskey = p)" />
		</section>

		<AppDialog :open="addingPasskey" title="Add passkey" @close="addingPasskey = false">
			<form class="flex flex-col gap-4" @submit.prevent="createPasskey">
				<label class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
					<span class="text-muted">Name</span>
					<input
						v-model="passkeyName"
						required
						maxlength="64"
						autocomplete="off"
						class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
					/>
				</label>
				<div class="flex justify-end gap-2">
					<AppButton @click="addingPasskey = false">Cancel</AppButton>
					<AppButton type="submit" variant="primary" :disabled="pending">Continue</AppButton>
				</div>
			</form>
		</AppDialog>

		<ConfirmDialog
			:open="deletingPasskey !== undefined"
			title="Delete passkey"
			confirm-label="Delete"
			:pending="pending"
			@close="deletingPasskey = undefined"
			@confirm="deletePasskey"
		>
			<span class="text-fg">{{ deletingPasskey?.name }}</span> can no longer be used to sign in.
		</ConfirmDialog>
	</div>
</template>
