import type { EgressPolicy } from '@chan-mai/sandbox';

export type EgressMode = 'deny' | 'web' | 'custom';

export const egressModes: { value: EgressMode; label: string }[] = [
	{ value: 'deny', label: 'Deny all' },
	{ value: 'web', label: 'Allow HTTP/HTTPS' },
	{ value: 'custom', label: 'Custom' },
];

export const egressTemplate = JSON.stringify(
	{
		rules: [{ host: 'api.example.com', methods: ['GET'], path: '/**', credential: 'example' }, { host: 'registry.npmjs.org' }],
		credentials: { example: { header: 'Authorization', value: 'Bearer <token>' } },
	},
	null,
	2,
);

export function egressPolicy(mode: EgressMode, text: string): EgressPolicy | null {
	switch (mode) {
		case 'deny':
			return null;
		case 'web':
			return { rules: [{ host: '*' }] };
		case 'custom':
			try {
				return JSON.parse(text) as EgressPolicy;
			} catch {
				throw new Error('Egress policy is not valid JSON');
			}
	}
}
