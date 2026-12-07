export { Client, SandboxError, type ClientOptions } from './client.js';
export { EgressPolicies, EgressPresets } from './egress.js';
export { Process, type ProcessOptions } from './process.js';
export { Pty, type PtyOptions } from './pty.js';
export {
	Recording,
	Sandbox,
	SandboxBrowser,
	SandboxDesktop,
	SandboxFiles,
	SandboxProcess,
	SandboxPty,
	type AccessScope,
	type CDPEndpoint,
	type SandboxOptions,
} from './sandbox.js';
export type * from './types.js';
