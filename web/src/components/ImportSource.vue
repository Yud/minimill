<script setup lang="ts">
import SelectBox from './SelectBox.vue'

defineProps<{ options: { label: string; value: string }[] }>()
const source = defineModel<string>({ required: true })
</script>

<template>
  <div class="source">
    <span>Source</span>
    <SelectBox v-model="source" :options="options" aria-label="Source" />
  </div>
</template>

<style scoped>
.source {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
</style>
