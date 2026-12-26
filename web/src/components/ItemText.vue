<script setup lang="ts">
// A notification's text: its title on one line, which opens to show the
// details (Markdown, then the raw error word for word). With no details,
// just the title.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { ChevronRight } from 'lucide-vue-next'
import { computed } from 'vue'
import type { InboxItem } from '../api'
import { itemWords } from '../home'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ item: InboxItem }>()
const words = computed(() => itemWords(props.item))
</script>

<template>
  <!-- In a row that opens its run on click, a click in here only opens the text. -->
  <CollapsibleRoot v-if="words.body || words.error" class="item-text" @click.stop>
    <CollapsibleTrigger class="item-trigger">
      <ChevronRight :size="14" class="chev" aria-hidden="true" />
      <span class="item-title" :class="{ cut: words.repeats }">{{ words.title }}</span>
    </CollapsibleTrigger>
    <CollapsibleContent class="item-details">
      <MarkdownText v-if="words.body" :text="words.body" />
      <pre v-if="words.error" class="mono">{{ words.error }}</pre>
    </CollapsibleContent>
  </CollapsibleRoot>
  <div v-else class="item-text">{{ words.title }}</div>
</template>

<style scoped>
.item-text {
  min-width: 0;
  overflow-wrap: anywhere;
}
.item-trigger {
  all: unset;
  display: flex;
  align-items: flex-start;
  gap: var(--space-1);
  max-width: 100%;
  cursor: pointer;
}
.item-trigger:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
  border-radius: var(--radius-sm);
}
.item-trigger:hover .item-title {
  text-decoration: underline;
}
.chev {
  flex: 0 0 auto;
  margin-top: 3px;
  color: var(--muted);
  transition: transform 0.1s;
}
.item-trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.item-title {
  min-width: 0;
}
.item-trigger[data-state='closed'] .item-title,
.item-title.cut {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.item-details {
  margin: var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  background: var(--surface-2);
  border: 1px solid var(--border);
  border-radius: var(--radius);
}
/* Raw errors have long lines: wrap them, so nothing hides to the side. */
.item-details pre,
.item-details :deep(pre) {
  margin: var(--space-2) 0;
  padding: var(--space-2) var(--space-3);
  background: var(--hover);
  border-radius: var(--radius);
  font-size: var(--text-sm);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.item-details > pre:first-child {
  margin-top: 0;
}
.item-details > pre:last-child {
  margin-bottom: 0;
}
</style>
