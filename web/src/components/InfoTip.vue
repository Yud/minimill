<script setup lang="ts">
// An info icon that explains the thing next to it, in a tooltip, on hover
// and keyboard focus.
import { Info } from 'lucide-vue-next'
import Tip from './Tip.vue'

defineProps<{ text: string; label?: string }>()
</script>

<template>
  <Tip :text="text">
    <button type="button" class="info-tip" :aria-label="label ?? 'More about this'" @click.prevent>
      <Info :size="14" aria-hidden="true" />
    </button>
  </Tip>
</template>

<style>
.info-tip {
  all: unset;
  display: inline-flex;
  vertical-align: -2px;
  margin-left: var(--space-1);
  color: var(--muted);
  cursor: default;
  border-radius: 999px;
}
.info-tip:hover,
.info-tip:focus-visible {
  color: var(--text);
}
.info-tip:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 1px;
}
</style>
