<script setup lang="ts">
// A checkbox on Reka UI's Checkbox, in the theme's colours; the label is
// the slot.
import { Check } from 'lucide-vue-next'
import { CheckboxIndicator, CheckboxRoot } from 'reka-ui'

defineProps<{ disabled?: boolean }>()
const model = defineModel<boolean>({ required: true })
</script>

<template>
  <label class="checkbox" :class="{ disabled }">
    <CheckboxRoot v-model="model" class="checkbox-box" :disabled="disabled">
      <CheckboxIndicator class="checkbox-tick"><Check :size="12" aria-hidden="true" /></CheckboxIndicator>
    </CheckboxRoot>
    <slot />
  </label>
</template>

<style>
.checkbox {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  cursor: pointer;
}
.checkbox.disabled {
  cursor: not-allowed;
  color: var(--disabled-text);
}
.checkbox-box {
  all: unset;
  flex: none;
  width: 16px;
  height: 16px;
  box-sizing: border-box;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm);
  background: var(--surface);
  display: grid;
  place-items: center;
  cursor: inherit;
}
.checkbox-box:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.checkbox-box[data-state='checked'] {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--surface);
}
.checkbox-box[data-disabled] {
  background: var(--disabled-bg);
  border-color: var(--disabled-border);
}
</style>
