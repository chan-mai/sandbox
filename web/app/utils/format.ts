export function formatMemory(mib: number): string {
	return mib >= 1024 && mib % 1024 === 0 ? `${mib / 1024} GiB` : `${mib} MiB`;
}

export function formatBytes(bytes: number): string {
	const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
	let v = bytes;
	let i = 0;
	while (v >= 1024 && i < units.length - 1) {
		v /= 1024;
		i++;
	}
	return i === 0 ? `${v} ${units[i]}` : `${v.toFixed(1)} ${units[i]}`;
}

const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto', style: 'short' });
const steps: [Intl.RelativeTimeFormatUnit, number][] = [
	['second', 60],
	['minute', 60],
	['hour', 24],
	['day', 30],
	['month', 12],
	['year', Number.POSITIVE_INFINITY],
];

export function formatRelative(iso: string | undefined, now = Date.now()): string {
	if (iso === undefined) {
		return '—';
	}
	let diff = (Date.parse(iso) - now) / 1000;
	for (const [unit, size] of steps) {
		if (Math.abs(diff) < size) {
			return relative.format(Math.round(diff), unit);
		}
		diff /= size;
	}
	return iso;
}

export function formatDateTime(iso: string | undefined): string {
	return iso === undefined ? '—' : new Date(iso).toLocaleString();
}

export function formatDuration(seconds: number): string {
	if (seconds === 0) {
		return 'disabled';
	}
	if (seconds % 3600 === 0) {
		return `${seconds / 3600}h`;
	}
	return seconds % 60 === 0 ? `${seconds / 60}m` : `${seconds}s`;
}

export function plural(n: number, noun: string): string {
	return `${n} ${n === 1 ? noun : `${noun}s`}`;
}
