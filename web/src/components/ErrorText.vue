<script setup lang="ts">
// An error in words, with its raw text under "Details" when they differ.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { ChevronRight } from 'lucide-vue-next'
import { computed } from 'vue'
import { errorWords } from '../format'

const props = defineProps<{ error: string }>()
const words = computed(() => errorWords(props.error))
</script>

<template>
  <span class="error-text">
    <span>{{ words }}</span>
    <CollapsibleRoot v-if="words !== error" class="error-details">
      <CollapsibleTrigger class="error-details-trigger">
        <ChevronRight :size="12" class="chev" aria-hidden="true" /> Details
      </CollapsibleTrigger>
      <CollapsibleContent>
        <code class="error-raw">{{ error }}</code>
      </CollapsibleContent>
    </CollapsibleRoot>
  </span>
</template>

<style>
.error-details {
  display: inline;
}
.error-details-trigger {
  all: unset;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  margin-left: var(--space-2);
  font-size: var(--text-sm);
  text-decoration: underline;
  cursor: pointer;
}
.error-details-trigger .chev {
  transition: transform 0.1s;
}
.error-details-trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.error-raw {
  display: block;
  margin-top: var(--space-1);
  overflow-wrap: anywhere;
}
</style>
