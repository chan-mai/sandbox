import tailwindcss from '@tailwindcss/vite';

export default defineNuxtConfig({
	compatibilityDate: '2026-12-01',
	ssr: false,
	modules: ['@vizejs/nuxt', '@nuxt/icon', '@nuxt/fonts'],
	css: ['~/assets/css/main.css'],
	app: {
		head: {
			title: 'Sandbox',
			htmlAttrs: { lang: 'en' },
		},
	},
	runtimeConfig: {
		// NUXT_SANDBOX_API_URLで上書き
		sandboxApiUrl: 'http://127.0.0.1:7070',
	},
	nitro: {
		experimental: { websocket: true },
	},
	icon: {
		clientBundle: { scan: true },
	},
	fonts: {
		families: [
			{ name: 'Inter', provider: 'google' },
			{ name: 'Noto Sans JP', provider: 'google' },
			{ name: 'JetBrains Mono', provider: 'google' },
		],
	},
	vite: {
		plugins: [tailwindcss()],
	},
	typescript: {
		strict: true,
	},
});
