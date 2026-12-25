<script setup lang="ts">
// Warnings, folded under one line ("2 warnings") that opens them. Hide
// warnings puts them away for this scope until they change.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { computed, ref } from 'vue'
import type { Problem } from '../api'
import { hide, isHidden } from '../warnings'

const props = defineProps<{ scope: string; warnings: Problem[] }>()

// Bumped on hide, so the hidden state is read again.
const version = ref(0)
const hidden = computed(() => (version.value, isHidden(props.scope, props.warnings)))

function hideAll() {
  hide(props.scope, props.warnings)
  version.value++
}
</script>

<template>
  <CollapsibleRoot v-if="warnings.length && !hidden" class="warnings" @click.stop>
    <div class="head">
      <CollapsibleTrigger class="trigger">
        <span class="chev" aria-hidden="true">▸</span>
        {{ warnings.length }} warning{{ warnings.length > 1 ? 's' : '' }}
      </CollapsibleTrigger>
      <button class="link hide" @click="hideAll">Hide warnings</button>
    </div>
    <CollapsibleContent>
      <ul class="list">
        <li v-for="(p, i) in warnings" :key="i">warning: {{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
      </ul>
    </CollapsibleContent>
  </CollapsibleRoot>
</template>

<style scoped>
.warnings {
  margin-top: var(--space-2);
  color: var(--muted);
  font-size: var(--text-sm);
}
.head {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}
.trigger {
  all: unset;
  display: inline-flex;
  align-items: baseline;
  gap: var(--space-2);
  cursor: pointer;
}
.chev {
  font-size: var(--text-xs);
  transition: transform 0.1s;
}
.trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.hide {
  font-size: var(--text-sm);
}
.list {
  margin: var(--space-1) 0 0;
  padding-left: var(--space-4);
}
</style>
