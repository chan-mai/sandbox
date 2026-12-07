<script setup lang="ts">
import type { EgressPolicy, SavedEgressPolicy } from '@chan-mai/sandbox';

const props = defineProps<{ editing?: SavedEgressPolicy; pending: boolean }>();
const emit = defineEmits<{ close: []; save: [{ name: string; policy: EgressPolicy }] }>();

const saved = computed(() => Object.keys(props.editing?.policy?.credentials ?? {}));
</script>

<template>
	<AppDialog :open="editing !== undefined" title="Edit egress policy" wide @close="emit('close')">
		<EgressPolicyForm
			v-if="editing"
			:key="editing.id"
			:name="editing.name"
			:policy="editing.policy ?? { rules: [] }"
			:saved="saved"
			:pending="pending"
			submit-label="Save"
			@cancel="emit('close')"
			@save="v => emit('save', v)"
		/>
	</AppDialog>
</template>
