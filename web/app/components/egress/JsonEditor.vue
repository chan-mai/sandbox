<script setup lang="ts">
import { json, jsonParseLinter } from '@codemirror/lang-json';
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language';
import { linter, lintGutter } from '@codemirror/lint';
import { EditorView } from '@codemirror/view';
import { tags } from '@lezer/highlight';
import { basicSetup } from 'codemirror';

const model = defineModel<string>({ required: true });
const host = ref<HTMLElement>();
let view: EditorView | undefined;

// main.cssのテーマ色
const highlight = HighlightStyle.define([
	{ tag: tags.propertyName, color: 'var(--color-accent)' },
	{ tag: tags.string, color: 'var(--color-ok)' },
	{ tag: tags.number, color: 'var(--color-warn)' },
	{ tag: [tags.bool, tags.null], color: 'var(--color-danger)' },
	{ tag: [tags.brace, tags.squareBracket, tags.separator, tags.punctuation], color: 'var(--color-muted)' },
]);

const theme = EditorView.theme({
	'&': { fontSize: '12px', backgroundColor: 'var(--color-canvas)' },
	'&.cm-focused': { outline: 'none' },
	'.cm-scroller': { fontFamily: 'var(--font-mono)', minHeight: '24rem' },
	'.cm-gutters': { backgroundColor: 'var(--color-canvas)', borderRight: '1px solid var(--color-line)', color: 'var(--color-subtle)' },
	'.cm-activeLine, .cm-activeLineGutter': { backgroundColor: 'var(--color-raised)' },
});

onMounted(() => {
	view = new EditorView({
		parent: host.value,
		doc: model.value,
		extensions: [
			basicSetup,
			json(),
			syntaxHighlighting(highlight),
			linter(jsonParseLinter()),
			lintGutter(),
			theme,
			EditorView.updateListener.of(u => {
				if (u.docChanged) {
					model.value = u.state.doc.toString();
				}
			}),
		],
	});
});

watch(model, text => {
	if (view !== undefined && text !== view.state.doc.toString()) {
		view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } });
	}
});

onBeforeUnmount(() => view?.destroy());
</script>

<template>
	<div ref="host" class="overflow-hidden rounded-xl border border-line" />
</template>
