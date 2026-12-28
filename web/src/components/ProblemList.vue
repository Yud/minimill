<script setup lang="ts">
// Why something doesn't load. One problem shows as it is; more are folded
// under one line ("9 problems") that opens them.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { ChevronRight } from 'lucide-vue-next'

defineProps<{ problems: string[] }>()
</script>

<template>
  <p v-if="problems.length === 1" class="problem-list error">{{ problems[0] }}</p>
  <!-- In a row that opens its page on click, a click in here only opens the list. -->
  <CollapsibleRoot v-else-if="problems.length" class="problem-list" @click.stop>
    <CollapsibleTrigger class="problem-trigger error">
      <ChevronRight :size="14" class="chev" aria-hidden="true" />{{ problems.length }} problems
    </CollapsibleTrigger>
    <CollapsibleContent>
      <ul>
        <li v-for="(p, i) in problems" :key="i">{{ p }}</li>
      </ul>
    </CollapsibleContent>
  </CollapsibleRoot>
</template>

<style scoped>
.problem-list {
  margin: var(--space-1) 0 0;
  overflow-wrap: anywhere;
}
.problem-trigger {
  all: unset;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  color: var(--bad);
  cursor: pointer;
}
.problem-trigger:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
  border-radius: var(--radius-sm);
}
.problem-trigger:hover {
  text-decoration: underline;
}
.chev {
  transition: transform 0.1s;
}
.problem-trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
ul {
  margin: var(--space-1) 0 0;
  padding-left: var(--space-5);
  font-size: var(--text-sm);
}
</style>
