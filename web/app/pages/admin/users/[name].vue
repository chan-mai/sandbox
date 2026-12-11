<script setup lang="ts">
import type { APIKeyInfo, PasskeyInfo, Role, UserInfo } from '@chan-mai/sandbox';

const route = useRoute();
const toast = useToast();
const session = useAuthSession();
const name = computed(() => String(route.params.name));
const self = computed(() => session.value?.user === name.value);
const user = ref<UserInfo>();
const deletingUser = ref(false);
const passkeys = ref<PasskeyInfo[]>();
const apiKeys = ref<APIKeyInfo[]>();
const enrolling = ref<string>();
const deletingPasskey = ref<PasskeyInfo>();
const deletingKey = ref<APIKeyInfo>();
const pending = ref(false);

async function load(): Promise<void> {
	const path = `/v1/admin/users/${encodeURIComponent(name.value)}`;
	[user.value, passkeys.value, apiKeys.value] = await Promise.all([
		api<UserInfo>(path),
		api<PasskeyInfo[]>(`${path}/passkeys`),
		api<APIKeyInfo[]>('/v1/admin/api-keys', { query: { user: name.value } }),
	]);
}

onMounted(() => load().catch(err => toast.error(err)));

async function update(body: { role?: Role; disabled?: boolean }): Promise<void> {
	pending.value = true;
	try {
		user.value = await api<UserInfo>(`/v1/admin/users/${encodeURIComponent(name.value)}`, { method: 'PATCH', body });
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

async function deleteUser(): Promise<void> {
	pending.value = true;
	try {
		await api(`/v1/admin/users/${encodeURIComponent(name.value)}`, { method: 'DELETE' });
		await navigateTo('/admin/users');
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
		deletingUser.value = false;
	}
}

async function remove(path: string, done: () => void): Promise<void> {
	pending.value = true;
	try {
		await api(path, { method: 'DELETE' });
		done();
		await load();
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}
</script>

<template>
	<div class="flex flex-col gap-8 p-4 sm:p-6">
		<header class="flex flex-wrap items-center gap-3">
			<NuxtLink
				to="/admin/users"
				class="grid size-7 place-items-center rounded-lg text-muted hover:bg-raised hover:text-fg"
				aria-label="Back to users"
			>
				<Icon name="lucide:arrow-left" class="size-4" />
			</NuxtLink>
			<h1 class="min-w-0 truncate text-2xl font-semibold">{{ name }}</h1>
			<span v-if="user?.disabled" class="text-warn">Disabled</span>
			<div class="ml-auto flex flex-wrap items-center gap-2">
				<AppButton icon="lucide:link" @click="enrolling = name">Enrollment link</AppButton>
				<template v-if="user && !self">
					<AppButton v-if="user.disabled" icon="lucide:user-check" :disabled="pending" @click="update({ disabled: false })"
						>Enable</AppButton
					>
					<AppButton v-else icon="lucide:user-x" :disabled="pending" @click="update({ disabled: true })">Disable</AppButton>
					<AppButton icon="lucide:trash-2" variant="danger" @click="deletingUser = true">Delete</AppButton>
				</template>
			</div>
		</header>

		<dl v-if="user" class="grid max-w-md grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
			<dt class="text-muted">Role</dt>
			<dd>
				<AccountRoleSelect :model-value="user.role" :disabled="self || pending" @update:model-value="role => update({ role })" />
			</dd>
			<dt class="text-muted">Created</dt>
			<dd>{{ formatRelative(user.created_at) }}</dd>
		</dl>

		<section class="flex flex-col gap-3">
			<h2 class="text-base font-semibold">Passkeys</h2>
			<AccountPasskeyTable :passkeys="passkeys" @delete="p => (deletingPasskey = p)" />
		</section>

		<section class="flex flex-col gap-3">
			<h2 class="text-base font-semibold">API keys</h2>
			<AccountAPIKeyTable :api-keys="apiKeys" @delete="k => (deletingKey = k)" />
		</section>

		<AccountEnrollmentDialog :user="enrolling" @close="enrolling = undefined" />
		<ConfirmDialog
			:open="deletingUser"
			title="Delete user"
			confirm-label="Delete"
			:pending="pending"
			@close="deletingUser = false"
			@confirm="deleteUser"
		>
			<span class="text-fg">{{ name }}</span> and their passkeys, API keys, machines, snapshots, and egress policies are deleted.
		</ConfirmDialog>
		<ConfirmDialog
			:open="deletingPasskey !== undefined"
			title="Delete passkey"
			confirm-label="Delete"
			:pending="pending"
			@close="deletingPasskey = undefined"
			@confirm="
				remove(
					`/v1/admin/users/${encodeURIComponent(name)}/passkeys/${encodeURIComponent(deletingPasskey?.id ?? '')}`,
					() => (deletingPasskey = undefined),
				)
			"
		>
			{{ name }} can no longer sign in with <span class="text-fg">{{ deletingPasskey?.name }}</span>.
		</ConfirmDialog>
		<ConfirmDialog
			:open="deletingKey !== undefined"
			title="Delete API key"
			confirm-label="Delete"
			:pending="pending"
			@close="deletingKey = undefined"
			@confirm="remove(`/v1/admin/api-keys/${encodeURIComponent(deletingKey?.id ?? '')}`, () => (deletingKey = undefined))"
		>
			Requests with <span class="text-fg">{{ deletingKey?.name }}</span> are rejected immediately.
		</ConfirmDialog>
	</div>
</template>
