<script setup lang="ts">
import { Pty } from '@chan-mai/sandbox';
import { FitAddon } from '@xterm/addon-fit';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';

const props = defineProps<{ vmId: string; live: boolean }>();

const el = ref<HTMLElement>();
const status = ref<'idle' | 'connecting' | 'connected' | 'closed'>('idle');
let session: { term: Terminal; pty?: Pty; observer: ResizeObserver } | undefined;

function dispose(): void {
	session?.observer.disconnect();
	session?.pty?.close();
	session?.term.dispose();
	session = undefined;
}

async function connect(): Promise<void> {
	if (el.value === undefined) {
		return;
	}
	dispose();
	status.value = 'connecting';
	const term = new Terminal({
		fontFamily: "'JetBrains Mono', monospace",
		fontSize: 13,
		cursorBlink: true,
		theme: { background: '#fafafa', foreground: '#1f1f1f', cursor: '#1f1f1f', selectionBackground: '#d4d4d4' },
		// ANSIの淡色の可読性確保
		minimumContrastRatio: 4.5,
	});
	const fit = new FitAddon();
	term.loadAddon(fit);
	term.open(el.value);
	fit.fit();
	const observer = new ResizeObserver(() => fit.fit());
	observer.observe(el.value);
	const current = { term, observer } as NonNullable<typeof session>;
	session = current;
	try {
		const a = await vmAccess(props.vmId, 'agent');
		const u = new URL(`${a.path}/pty`, location.href);
		u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
		u.searchParams.set('access_token', a.token);
		u.searchParams.set('cols', String(term.cols));
		u.searchParams.set('rows', String(term.rows));
		const pty = await Pty.open(u.toString());
		if (session !== current) {
			pty.close();
			return;
		}
		current.pty = pty;
		pty.onData(data => term.write(data));
		pty.onExit(code => {
			status.value = 'closed';
			term.write(`\r\n[process exited${code === null ? '' : ` with code ${code}`}]\r\n`);
		});
		term.onData(data => pty.write(data));
		term.onResize(({ cols, rows }) => pty.resize(cols, rows));
		status.value = 'connected';
		term.focus();
	} catch (err) {
		status.value = 'closed';
		term.write(`[connection failed: ${errorMessage(err)}]\r\n`);
	}
}

watch(
	() => props.live,
	async live => {
		if (live && status.value !== 'connected') {
			await nextTick();
			await connect();
		}
	},
	{ immediate: true },
);
onBeforeUnmount(dispose);
</script>

<template>
	<div class="relative min-h-0">
		<div ref="el" class="h-full overflow-hidden bg-[#fafafa] p-2" />
		<AppButton v-if="status === 'closed'" icon="lucide:rotate-cw" class="absolute top-2 right-2" @click="connect">Reconnect</AppButton>
	</div>
</template>
