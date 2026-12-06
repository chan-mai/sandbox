import type { ImageInfo, SandboxInfo, SandboxState } from '@chan-mai/sandbox';

export type ImageStatus = ImageInfo & {
	current: boolean;
	vms: number;
	snapshots: number;
};

export type VMAction = 'start' | 'stop' | 'pause' | 'resume' | 'hibernate';

// orchestratorの状態遷移に対応
export const actionsByState: Record<SandboxState, VMAction[]> = {
	running: ['pause', 'hibernate', 'stop'],
	paused: ['resume', 'hibernate', 'stop'],
	stopped: ['start'],
	hibernated: ['start', 'stop'],
	unknown: ['stop'],
};

export const actionLabels: Record<VMAction, string> = {
	start: 'Start',
	stop: 'Stop',
	pause: 'Pause',
	resume: 'Resume',
	hibernate: 'Hibernate',
};

export const actionIcons: Record<VMAction, string> = {
	start: 'lucide:play',
	stop: 'lucide:square',
	pause: 'lucide:pause',
	resume: 'lucide:play',
	hibernate: 'lucide:moon',
};

export function isLive(vm: SandboxInfo): boolean {
	return vm.state === 'running' && vm.ready !== false;
}

let adminScope = false;

// /admin/以下の表示中は全ユーザ対象の管理者用API
export function setAdminScope(admin: boolean): void {
	adminScope = admin;
}

export function apiBase(): string {
	return adminScope ? '/v1/admin' : '/v1';
}

// 画面遷移先のパスの接頭辞
export function pagePrefix(): string {
	return adminScope ? '/admin' : '';
}

export function vmPath(id: string, suffix = ''): string {
	return `${apiBase()}/vms/${encodeURIComponent(id)}${suffix}`;
}
