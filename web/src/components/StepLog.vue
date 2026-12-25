<script setup lang="ts">
// A shell step's output (or a setup hook's), followed while it runs.
import { toRef } from 'vue'
import { useAttemptFile } from '../attemptFile'
import type { AttemptFile } from '../api'

const props = defineProps<{ run: string; step: number; attempt: number; live: boolean; file?: AttemptFile }>()
const { lines, error } = useAttemptFile(props.run, props.step, props.attempt, props.file ?? 'output', toRef(props, 'live'))
</script>

<template>
  <p v-if="error" class="error">Couldn't read the output: {{ error }}</p>
  <pre v-else class="log mono">{{ lines.length ? lines.join('\n') : live ? 'Waiting for output…' : '(no output)' }}</pre>
</template>

<style scoped>
.log {
  margin: var(--space-2) 0 0;
  padding: var(--space-2) var(--space-3);
  background: var(--log-bg);
  color: var(--log-text);
  border-radius: var(--radius);
  font-size: var(--text-sm);
  max-height: 360px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
