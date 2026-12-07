import type { SavedEgressPolicy } from '@chan-mai/sandbox';

// ownerはadmin用, nullで取得省略
export function useEgressPolicies(owner?: MaybeRefOrGetter<string | null | undefined>) {
	const policies = ref<SavedEgressPolicy[]>();
	const toast = useToast();

	async function load(): Promise<void> {
		const o = toValue(owner);
		if (o === null) {
			return;
		}
		policies.value =
			o === undefined
				? await api<SavedEgressPolicy[]>('/v1/egress-policies')
				: await api<SavedEgressPolicy[]>('/v1/admin/egress-policies', { query: { owner: o } });
	}

	onMounted(() => {
		watch(
			() => toValue(owner),
			() => load().catch(err => toast.error(err)),
			{ immediate: true },
		);
	});
	return { policies, load };
}
