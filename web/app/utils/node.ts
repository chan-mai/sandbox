import type { Shape } from '@chan-mai/sandbox';

export type NodeStatus = 'pending' | 'online' | 'offline';

export type NodeCapacity = {
	vcpus: number;
	vcpus_allocated: number;
	memory_mib: number;
	memory_free_mib: number;
	shapes: Shape[];
	vms: number;
	snapshots: number;
};

export type NodeInfo = {
	id: string;
	name: string;
	created_at: string;
	status: NodeStatus;
	connected_at?: string;
	last_seen_at?: string;
	address?: string;
	cert_expires_at?: string;
	version?: string;
	capacity?: NodeCapacity;
};

export type JoinToken = {
	token: string;
	expires_at: string;
	command: string;
};

// 配置先ノード名
export type Placed = { node?: string };
