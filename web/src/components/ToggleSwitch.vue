<script setup lang="ts">
// An on/off switch on Reka UI's Switch, in the theme's colours; the label
// is the slot. Clicking the label flips it too. With no slot, label names it
// for screen readers.
import { SwitchRoot, SwitchThumb } from 'reka-ui'

defineProps<{ disabled?: boolean; label?: string }>()
const model = defineModel<boolean>({ required: true })
</script>

<template>
  <label class="toggle" :class="{ disabled }">
    <SwitchRoot v-model="model" class="toggle-track" :disabled="disabled" :aria-label="label">
      <SwitchThumb class="toggle-thumb" />
    </SwitchRoot>
    <span v-if="$slots.default" class="toggle-label"><slot /></span>
  </label>
</template>

<style>
.toggle {
  display: inline-flex;
  align-items: flex-start;
  gap: var(--space-3);
  cursor: pointer;
}
.toggle.disabled {
  cursor: not-allowed;
  color: var(--disabled-text);
}
.toggle-track {
  all: unset;
  flex: none;
  position: relative;
  box-sizing: border-box;
  width: 34px;
  height: 20px;
  margin-top: 1px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  background: var(--border-strong);
  cursor: inherit;
  transition: background 0.12s;
}
.toggle-track:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
/* :hover here outranks the app's button:hover rule, which would grey the track. */
.toggle-track:hover:not([data-disabled]) {
  background: var(--border-strong);
}
.toggle-track[data-state='checked'],
.toggle-track[data-state='checked']:hover:not([data-disabled]) {
  background: var(--accent);
  border-color: var(--accent);
}
.toggle-thumb {
  display: block;
  width: 14px;
  height: 14px;
  border-radius: 999px;
  background: var(--surface);
  transform: translateX(2px);
  transition: transform 0.12s;
}
.toggle-thumb[data-state='checked'] {
  transform: translateX(16px);
}
.toggle-label {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
@media (prefers-reduced-motion: reduce) {
  .toggle-track,
  .toggle-thumb {
    transition: none;
  }
}
</style>
