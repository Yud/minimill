<script setup lang="ts">
// One radio button of a ChoiceGroup: its label in the slot, and an optional
// description below it.
import { RadioGroupIndicator, RadioGroupItem } from 'reka-ui'

defineProps<{ value: string; description?: string }>()
</script>

<template>
  <RadioGroupItem :value="value" class="choice" :class="{ described: description }">
    <span class="radio"><RadioGroupIndicator class="dot" /></span>
    <span>
      <slot />
      <template v-if="description">{{ ' ' }}<small class="field-help">{{ description }}</small></template>
    </span>
  </RadioGroupItem>
</template>

<style scoped>
.choice {
  gap: var(--space-2);
  padding: 0;
  border: none;
  font-weight: 400;
}
.choice,
.choice:hover:not(:disabled) {
  background: none;
  color: var(--text);
}
.choice.described {
  align-items: flex-start;
  width: 100%;
  padding: var(--space-2) 0;
  text-align: left;
  white-space: normal;
}
.described small {
  display: block;
}
.radio {
  width: 14px;
  height: 14px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  flex: none;
}
.described .radio {
  margin-top: 3px;
}
.choice:hover .radio,
.choice[data-state='checked'] .radio {
  border-color: var(--accent);
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--accent);
}
</style>
