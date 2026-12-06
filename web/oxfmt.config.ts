import { defineOxfmtConfig } from '@chan-mai/oxc-config';

export default defineOxfmtConfig({
	features: {
		tailwindcss: { stylesheet: './app/assets/css/main.css' },
	},
	overrides: {
		ignorePatterns: ['.nuxt/**', '.output/**', '.oxlint.vize.json'],
	},
});
