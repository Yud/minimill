<script setup lang="ts">
import { X } from 'lucide-vue-next'
import { ToastClose, ToastProvider, ToastRoot, ToastTitle, ToastViewport } from 'reka-ui'
import { dismiss, toasts } from '../toast'
</script>

<template>
  <ToastProvider :duration="3000" swipe-direction="right">
    <ToastRoot v-for="t in toasts" :key="t.id" class="toast" :class="t.tone" @update:open="(o: boolean) => !o && dismiss(t.id)">
      <ToastTitle class="toast-title">{{ t.text }}</ToastTitle>
      <ToastClose class="icon small" aria-label="Dismiss"><X :size="14" aria-hidden="true" /></ToastClose>
    </ToastRoot>
    <ToastViewport class="toast-viewport" />
  </ToastProvider>
</template>

<style>
.toast-viewport {
  position: fixed;
  bottom: var(--space-4);
  right: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
  z-index: 200;
  outline: none;
}
.toast {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 200px;
  padding: var(--space-2) var(--space-2) var(--space-2) var(--space-4);
  background: var(--surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  box-shadow: var(--shadow-md);
  color: var(--text);
}
.toast.ok {
  border-left: 3px solid var(--ok);
}
.toast.bad {
  border-left: 3px solid var(--bad);
}
.toast-title {
  flex: 1;
  font-size: var(--text-base);
}
</style>
