import type { EgressRule, ICMPType } from '@chan-mai/sandbox';

// hostは空, portsは標準ポートのみ, FTPのデータ用範囲は利用者が追記
export const ruleTemplates: { label: string; rule: EgressRule }[] = [
	{ label: 'HTTP(S)', rule: { host: '' } },
	{ label: 'HTTPS only', rule: { host: '', protocol: 'https' } },
	{ label: 'SSH', rule: { host: '', protocol: 'tcp', ports: [22] } },
	{ label: 'NTP', rule: { host: '', protocol: 'udp', ports: [123] } },
	{ label: 'ICMP', rule: { host: '', protocol: 'icmp' } },
	{ label: 'ICMP echo request', rule: { host: '', protocol: 'icmp', icmp_types: ['echo-request'] } },
	{ label: 'FTP (passive)', rule: { host: '', protocol: 'tcp', ports: [21] } },
	{ label: 'PostgreSQL', rule: { host: '', protocol: 'tcp', ports: [5432] } },
];

export const icmpTypes: ICMPType[] = [
	'echo-request',
	'echo-reply',
	'destination-unreachable',
	'time-exceeded',
	'parameter-problem',
	'timestamp-request',
	'timestamp-reply',
	'address-mask-request',
	'address-mask-reply',
	'router-solicitation',
	'router-advertisement',
	'redirect',
	'source-quench',
	'info-request',
	'info-reply',
];

export function isNetworkRule(r: EgressRule): boolean {
	return r.protocol === 'tcp' || r.protocol === 'udp' || r.protocol === 'icmp';
}

// 全プロトコルの拒否
export function blocksAll(r: EgressRule): boolean {
	return r.action === 'deny' && r.protocol === undefined && !r.methods?.length && !r.path && r.graphql === undefined;
}

// 数値のみの要素は数値, 他は範囲文字列
export function parsePorts(text: string): (number | string)[] {
	return text
		.split(',')
		.map(s => s.trim())
		.filter(Boolean)
		.map(s => (/^\d+$/.test(s) ? Number(s) : s));
}
