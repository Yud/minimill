<script setup lang="ts">
// A confirmation before something that can't be undone (skip a step,
// abort, cancel, retry), on Reka UI's AlertDialog: focus is trapped, Esc
// and "Keep" back out. It stays open while the action runs, and shows its
// error if it fails.
import {
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogOverlay,
  AlertDialogPortal,
  AlertDialogRoot,
  AlertDialogTitle,
} from 'reka-ui'
import { ref } from 'vue'

const props = defineProps<{
  title: string
  confirmLabel: string
  cancelLabel?: string
  danger?: boolean
  /** It can't be done now: the title and text say why, and there's only Close. */
  blocked?: boolean
  /** Runs on confirm; the dialog closes when it resolves. */
  action: () => Promise<unknown>
}>()
const open = defineModel<boolean>('open', { required: true })

const busy = ref(false)
const error = ref<string>()

async function confirm() {
  busy.value = true
  error.value = undefined
  try {
    await props.action()
    open.value = false
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AlertDialogRoot v-model:open="open">
    <AlertDialogPortal>
      <AlertDialogOverlay class="overlay" />
      <AlertDialogContent class="dialog">
        <AlertDialogTitle class="title">{{ title }}</AlertDialogTitle>
        <AlertDialogDescription as="div" class="body">
          <slot />
        </AlertDialogDescription>
        <p v-if="error" class="error">{{ error }}</p>
        <div class="actions">
          <AlertDialogCancel as-child>
            <button :disabled="busy">{{ blocked ? 'Close' : (cancelLabel ?? 'Keep going') }}</button>
          </AlertDialogCancel>
          <button v-if="!blocked" :class="danger ? 'negative' : 'positive'" :disabled="busy" @click="confirm">{{ confirmLabel }}</button>
        </div>
      </AlertDialogContent>
    </AlertDialogPortal>
  </AlertDialogRoot>
</template>

<style>
/* Not scoped: the dialog is portalled to <body>. The z-index keeps it
   above sticky tabs, drawers and the mobile sidebar. Menus and selects
   use the same value; they open later in <body>, so they show on top. */
.overlay {
  position: fixed;
  inset: 0;
  z-index: 50;
  background: var(--overlay);
}
.dialog {
  position: fixed;
  z-index: 50;
  top: 18vh;
  left: 50%;
  transform: translateX(-50%);
  width: min(520px, calc(100vw - 32px));
  background: var(--surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  padding: var(--space-5) var(--space-5);
  box-shadow: var(--shadow-lg);
}
.dialog .title {
  font-size: var(--text-md);
  margin: 0 0 var(--space-2);
  /* Reka renders it as an h2; not the uppercase section heading. */
  text-transform: none;
  letter-spacing: normal;
  color: var(--text);
}
.dialog .body ul {
  margin: var(--space-2) 0 var(--space-3);
  padding-left: var(--space-5);
}
.dialog .body li {
  margin: var(--space-1) 0;
}
.dialog .actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  margin-top: var(--space-4);
}
</style>
