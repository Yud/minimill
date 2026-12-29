<script setup lang="ts" generic="V extends string">
// Radio buttons in one box: a ChoiceItem for each choice in the slot.
import { RadioGroupRoot } from 'reka-ui'

const model = defineModel<V>()
</script>

<template>
  <RadioGroupRoot v-model="model" class="choices"><slot /></RadioGroupRoot>
</template>

<style scoped>
.choices {
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  background: var(--surface-2);
}
</style>
