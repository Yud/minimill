<script setup lang="ts">
// A status as a pill: an icon and its words, never colour alone.
// Succeeded, failed, running (a live dot), needs you, waiting for events,
// queued, and grey for the rest.
import { Check, Circle, Clock, Diamond, X } from 'lucide-vue-next'
import { computed } from 'vue'
import { readable } from '../format'

const props = defineProps<{ status: string; label?: string }>()

const tone = computed(() => {
  switch (props.status) {
    case 'succeeded':
      return 'ok'
    case 'failed':
    case 'aborted':
      return 'bad'
    case 'waiting':
    case 'question':
    case 'decision':
    case 'interrupted':
      return 'you'
    case 'running':
    case 'retrying':
      return 'live'
    case 'queued':
      return 'queued'
    case 'waiting_for_events':
      return 'waiting'
    default:
      return 'plain'
  }
})

const text = computed(() => {
  if (props.label) return props.label
  return props.status === 'waiting' ? 'Waiting for you' : readable(props.status)
})
</script>

<template>
  <span class="badge" :class="tone">
    <Check v-if="tone === 'ok'" :size="12" :stroke-width="2.5" aria-hidden="true" />
    <X v-else-if="tone === 'bad'" :size="12" :stroke-width="2.5" aria-hidden="true" />
    <span v-else-if="tone === 'live'" class="live-dot" aria-hidden="true" />
    <Diamond v-else-if="tone === 'you'" :size="11" :stroke-width="2.5" aria-hidden="true" />
    <Clock v-else-if="tone === 'queued' || tone === 'waiting'" :size="11" :stroke-width="2.5" aria-hidden="true" />
    <Circle v-else :size="10" :stroke-width="2.5" aria-hidden="true" />
    {{ text }}
  </span>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  height: 20px;
  box-sizing: border-box;
  padding: 0 var(--space-2);
  border-radius: 999px;
  font-size: var(--text-xs);
  line-height: var(--leading-xs);
  font-weight: 500;
  white-space: nowrap;
  background: var(--hover);
  color: var(--text-2);
}
.ok {
  background: var(--ok-bg);
  color: var(--ok);
}
.bad {
  background: var(--bad-bg);
  color: var(--bad);
}
.you {
  background: var(--you-bg);
  color: var(--you);
}
.live {
  background: var(--live-bg);
  color: var(--live);
}
.queued {
  background: var(--queued-bg);
  color: var(--queued);
}
.waiting {
  background: var(--waiting-bg);
  color: var(--waiting);
}
</style>
