<script setup lang="ts">
// What a list or page shows when it has nothing: an icon, one line, and
// one primary action (the slot).
import type { Component } from 'vue'

defineProps<{ icon?: Component; text: string; big?: boolean }>()
</script>

<template>
  <div class="empty-state" :class="{ big }">
    <component :is="icon" v-if="icon" :size="big ? 28 : 20" class="empty-icon" aria-hidden="true" />
    <p>{{ text }}</p>
    <div v-if="$slots.default" class="empty-action"><slot /></div>
  </div>
</template>

<style>
.empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-6) var(--space-4);
  text-align: center;
  color: var(--muted);
}
.empty-state p {
  margin: 0;
}
.empty-state.big {
  padding: var(--space-10) var(--space-4);
}
.empty-state.big p {
  font-size: var(--text-xl);
  line-height: var(--leading-xl);
  font-weight: 600;
  color: var(--text);
}
.empty-icon {
  color: var(--muted);
}
.empty-action {
  margin-top: var(--space-2);
}
</style>
