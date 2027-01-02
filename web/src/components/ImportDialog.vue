<script setup lang="ts">
// The large dialog that lists what you can import, from Minimill or
// another project: its frame, the source, and loading and errors. The list
// is the slot.
import { DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle, VisuallyHidden } from 'reka-ui'
import ImportSource from './ImportSource.vue'

defineProps<{
  title: string
  description: string
  sources: { label: string; value: string }[]
  listing: boolean
  error: string
}>()
const open = defineModel<boolean>('open', { required: true })
const source = defineModel<string>('source', { required: true })
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog browser">
        <DialogTitle class="title">{{ title }}</DialogTitle>
        <VisuallyHidden><DialogDescription>{{ description }}</DialogDescription></VisuallyHidden>
        <div class="filters">
          <ImportSource v-model="source" :options="sources" />
          <slot name="filters" />
        </div>
        <div class="results">
          <p v-if="listing" role="status">Loading…</p>
          <p v-else-if="error" class="banner bad" role="alert">{{ error }}</p>
          <slot v-else />
        </div>
        <div class="actions">
          <DialogClose as-child><button>Cancel</button></DialogClose>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
/* One size, so it doesn't jump between tabs and searches. */
.browser {
  box-sizing: border-box;
  top: var(--space-8);
  width: min(960px, calc(100vw - 32px));
  height: calc(100dvh - var(--space-8) * 2);
  display: flex;
  flex-direction: column;
}
.filters {
  margin: var(--space-2) 0 var(--space-4);
}
.results {
  flex: 1;
  min-height: 0;
  overflow: auto;
}
</style>
