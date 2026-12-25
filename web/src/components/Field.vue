<script setup lang="ts">
// A form field (guides/gui.md): the label above, the control in
// the slot, helper text or the error below. No placeholders: examples and
// the default go in the helper text. info explains the field in a tooltip
// on an icon next to the label.
import InfoTip from './InfoTip.vue'

defineProps<{ label: string; help?: string; error?: string; info?: string; required?: boolean; tag?: 'label' | 'div' }>()
</script>

<template>
  <component :is="tag ?? 'label'" class="field">
    <span class="field-label"
      >{{ label }}<InfoTip v-if="info" :text="info" :label="`About ${label.toLowerCase()}`" /><span v-if="required" class="field-req">Required</span></span
    >
    <slot />
    <small v-if="error" class="field-error">{{ error }}</small>
    <small v-else-if="help || $slots.help" class="field-help"><slot name="help">{{ help }}</slot></small>
  </component>
</template>

<style>
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}
.field-label {
  font-weight: 500;
  color: var(--text-2);
}
.field-req {
  margin-left: var(--space-2);
  font-size: var(--text-xs);
  font-weight: 500;
  color: var(--you);
}
.field-help {
  font-size: var(--text-sm);
  line-height: var(--leading-sm);
  color: var(--muted);
}
.field-error {
  font-size: var(--text-sm);
  line-height: var(--leading-sm);
  color: var(--bad);
}
</style>
