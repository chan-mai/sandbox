<script setup lang="ts">
import type { UserInfo } from '@chan-mai/sandbox';

const users = ref<UserInfo[]>();
const enrolling = ref<string>();
const inviting = ref(false);

usePolling(async () => {
	users.value = await api<UserInfo[]>('/v1/admin/users');
}, 10000);
</script>

<template>
	<div class="flex flex-col gap-5 p-4 sm:p-6">
		<PageHeader title="Users" :count="users?.length">
			<AppButton icon="lucide:user-plus" variant="primary" @click="inviting = true">Invite user</AppButton>
		</PageHeader>
		<div class="overflow-x-auto rounded-2xl border border-line">
			<table class="w-full border-collapse text-left whitespace-nowrap">
				<thead class="text-[11px] tracking-wider text-subtle uppercase">
					<tr class="border-b border-line">
						<th class="px-4 py-2.5 font-medium">Name</th>
						<th class="px-4 py-2.5 font-medium">Role</th>
						<th class="px-4 py-2.5 font-medium">Status</th>
						<th class="px-4 py-2.5 font-medium">Passkeys</th>
						<th class="px-4 py-2.5 font-medium">API keys</th>
						<th class="w-44" />
					</tr>
				</thead>
				<tbody>
					<tr
						v-for="u in users"
						:key="u.name"
						class="cursor-pointer border-b border-line last:border-0 hover:bg-raised/60"
						@click="navigateTo(`/admin/users/${u.name}`)"
					>
						<td class="px-4 py-3 font-medium">{{ u.name }}</td>
						<td class="px-4 py-3 text-muted">{{ u.role }}</td>
						<td class="px-4 py-3" :class="u.disabled ? 'text-warn' : 'text-muted'">{{ u.disabled ? 'Disabled' : 'Active' }}</td>
						<td class="px-4 py-3" :class="u.passkeys === 0 ? 'text-warn' : 'text-muted'">{{ u.passkeys }}</td>
						<td class="px-4 py-3 text-muted">{{ u.api_keys }}</td>
						<td class="px-4 py-3" @click.stop>
							<div class="flex justify-end">
								<AppButton icon="lucide:link" @click="enrolling = u.name">Enrollment link</AppButton>
							</div>
						</td>
					</tr>
				</tbody>
			</table>
			<p v-if="users?.length === 0" class="px-4 py-10 text-center text-muted">No users.</p>
			<p v-if="users === undefined" class="flex justify-center px-4 py-10 text-muted">
				<Icon name="lucide:loader-circle" class="size-5 animate-spin" />
			</p>
		</div>
		<AccountEnrollmentDialog :user="enrolling" @close="enrolling = undefined" />
		<AccountInviteDialog :open="inviting" @close="inviting = false" />
	</div>
</template>
