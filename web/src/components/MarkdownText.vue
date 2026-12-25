<script setup lang="ts">
// An agent's message, rendered as Markdown. Raw HTML in the text is shown
// as text, never rendered.
import MarkdownIt from 'markdown-it'
import { computed } from 'vue'

const md = new MarkdownIt({ html: false, linkify: true, breaks: true })
// inline: one line, like a title from a ticket: no paragraphs.
const props = defineProps<{ text: string; inline?: boolean }>()
const html = computed(() => (props.inline ? md.renderInline(props.text) : md.render(props.text)))
</script>

<template>
  <!-- eslint-disable-next-line vue/no-v-html -- markdown-it escapes HTML (html: false) -->
  <span v-if="inline" class="md" v-html="html" />
  <!-- eslint-disable-next-line vue/no-v-html -- markdown-it escapes HTML (html: false) -->
  <div v-else class="md" v-html="html" />
</template>

<style scoped>
.md :deep(p) {
  margin: 0 0 var(--space-2);
}
.md :deep(p:last-child) {
  margin-bottom: 0;
}
.md :deep(code) {
  font-family: var(--mono);
  font-size: 0.9em;
  background: var(--hover);
  padding: 1px var(--space-1);
  border-radius: var(--radius-sm);
}
.md :deep(pre) {
  background: var(--hover);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
  overflow-x: auto;
}
.md :deep(pre code) {
  background: none;
  padding: 0;
}
.md :deep(ul),
.md :deep(ol) {
  margin: var(--space-1) 0 var(--space-2);
  padding-left: var(--space-6);
}
</style>
