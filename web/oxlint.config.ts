import { defineOxlintConfig } from '@chan-mai/oxc-config';
// nuxt prepare時に@vizejs/nuxtが生成
import vize from './.oxlint.vize.json' with { type: 'json' };

export default defineOxlintConfig({
	features: {
		nuxt: true,
	},
	overrides: {
		// extends内は相対パスのプラグイン指定不可
		extends: [{ ...vize, jsPlugins: [{ name: 'vize', specifier: 'oxlint-plugin-vize' }] }],
	},
});
