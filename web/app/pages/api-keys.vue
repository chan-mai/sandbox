<script setup lang="ts">
import { Listbox, ListboxButton, ListboxOption, ListboxOptions } from '@headlessui/vue';

import type { APIKeyInfo } from '@chan-mai/sandbox';

const toast = useToast();
const apiKeys = ref<APIKeyInfo[]>();
const defaultExpiry = { days: 90, label: '90 days' };
const expiryOptions = [{ days: 30, label: '30 days' }, defaultExpiry, { days: 365, label: '1 year' }, { days: 0, label: 'Never' }];
const creatingKey = ref(false);
const keyName = ref('');
const keyExpiry = ref(defaultExpiry);
const createdToken = ref<string>();
const deletingKey = ref<APIKeyInfo>();
const pending = ref(false);
const { selected, allSelected, someSelected, toggle, toggleAll, clear } = useSelection(() => (apiKeys.value ?? []).map(k => k.id));
const bulkDeleting = ref(false);

async function load(): Promise<void> {
	apiKeys.value = await api<APIKeyInfo[]>('/v1/api-keys');
}

onMounted(() => load().catch(err => toast.error(err)));

async function submit(fn: () => Promise<void>): Promise<void> {
	pending.value = true;
	try {
		await fn();
		await load();
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

function createKey(): Promise<void> {
	return submit(async () => {
		const res = await api<APIKeyInfo & { token: string }>('/v1/api-keys', {
			method: 'POST',
			body: { name: keyName.value.trim(), expires_in_days: keyExpiry.value.days },
		});
		createdToken.value = res.token;
		keyName.value = '';
	});
}

function closeCreateKey(): void {
	creatingKey.value = false;
	createdToken.value = undefined;
}

async function deleteSelected(): Promise<void> {
	pending.value = true;
	try {
		const { ok, error } = await runBulk([...selected.value], id => api(`/v1/api-keys/${encodeURIComponent(id)}`, { method: 'DELETE' }));
		if (error !== undefined) {
			toast.error(error);
		}
		if (ok > 0) {
			toast.info(`${plural(ok, 'API key')} deleted`);
		}
		bulkDeleting.value = false;
		clear();
		await load();
	} catch (err) {
		toast.error(err);
	} finally {
		pending.value = false;
	}
}

function deleteKey(): Promise<void> {
	return submit(async () => {
		const k = deletingKey.value;
		if (k !== undefined) {
			await api(`/v1/api-keys/${encodeURIComponent(k.id)}`, { method: 'DELETE' });
			deletingKey.value = undefined;
		}
	});
}
</script>

<template>
	<div class="flex flex-col gap-5 p-4 sm:p-6">
		<PageHeader title="API keys" :count="apiKeys?.length">
			<BulkBar v-if="selected.size > 0" :count="selected.size" @clear="clear">
				<AppButton variant="danger" icon="lucide:trash-2" :disabled="pending" @click="bulkDeleting = true">Delete</AppButton>
			</BulkBar>
			<AppButton v-else icon="lucide:plus" variant="primary" @click="creatingKey = true">Create API key</AppButton>
		</PageHeader>
		<AccountAPIKeyTable
			:api-keys="apiKeys"
			:selected="selected"
			:all-selected="allSelected"
			:some-selected="someSelected"
			@delete="k => (deletingKey = k)"
			@toggle="toggle"
			@toggle-all="toggleAll"
		/>

		<AppDialog :open="creatingKey" title="Create API key" @close="closeCreateKey">
			<div v-if="createdToken" class="flex flex-col gap-4">
				<p class="text-muted">Copy this key now. It is not shown again.</p>
				<CopyField :value="createdToken" label="API key" />
				<div class="flex justify-end">
					<AppButton variant="primary" @click="closeCreateKey">Done</AppButton>
				</div>
			</div>
			<form v-else class="flex flex-col gap-4" @submit.prevent="createKey">
				<label class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
					<span class="text-muted">Name</span>
					<input
						v-model="keyName"
						required
						maxlength="64"
						autocomplete="off"
						class="rounded-xl border border-line bg-canvas px-3 py-2 outline-none focus:border-muted"
					/>
				</label>
				<div class="grid grid-cols-[6rem_minmax(0,1fr)] items-center gap-3">
					<span class="text-muted">Expires</span>
					<Listbox v-model="keyExpiry" by="days">
						<div class="relative">
							<ListboxButton class="flex w-full items-center justify-between rounded-xl border border-line bg-canvas px-3 py-2">
								{{ keyExpiry.label }}
								<Icon name="lucide:chevrons-up-down" class="size-3.5 text-subtle" />
							</ListboxButton>
							<ListboxOptions
								class="absolute z-10 mt-1 w-full overflow-auto rounded-xl border border-line bg-panel p-1 shadow-xl outline-none"
							>
								<ListboxOption v-for="o in expiryOptions" :key="o.days" v-slot="{ active, selected }" :value="o">
									<span class="flex items-center justify-between rounded-lg px-2 py-1.5" :class="{ 'bg-raised': active }">
										{{ o.label }}
										<Icon v-if="selected" name="lucide:check" class="size-3.5" />
									</span>
								</ListboxOption>
							</ListboxOptions>
						</div>
					</Listbox>
				</div>
				<div class="flex justify-end gap-2">
					<AppButton @click="closeCreateKey">Cancel</AppButton>
					<AppButton type="submit" variant="primary" :disabled="pending">Create</AppButton>
				</div>
			</form>
		</AppDialog>
		<ConfirmDialog
			:open="deletingKey !== undefined"
			title="Delete API key"
			confirm-label="Delete"
			:pending="pending"
			@close="deletingKey = undefined"
			@confirm="deleteKey"
		>
			Requests with <span class="text-fg">{{ deletingKey?.name }}</span> are rejected immediately.
		</ConfirmDialog>
		<ConfirmDialog
			:open="bulkDeleting"
			title="Delete API keys"
			confirm-label="Delete"
			:pending="pending"
			@close="bulkDeleting = false"
			@confirm="deleteSelected"
		>
			Requests with the selected <span class="text-fg">{{ plural(selected.size, 'API key') }}</span> are rejected immediately.
		</ConfirmDialog>
	</div>
</template>
