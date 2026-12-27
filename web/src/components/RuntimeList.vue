<script setup lang="ts">
// The runtimes Minimill knows: whether each is installed, and a test that
// opens a session without a prompt, so it spends nothing.
import { Copy } from 'lucide-vue-next'
import { reactive } from 'vue'
import { api, type Setup, type TestResult } from '../api'
import { runTest } from '../settings'
import { copyText } from '../toast'
import Tip from './Tip.vue'

defineProps<{ runtimes: Setup['runtimes'] }>()
const emit = defineEmits<{ tested: [runtime: string, result: TestResult] }>()
const tests = reactive<Record<string, TestResult | 'running'>>({})

async function test(name: string) {
  tests[name] = 'running'
  const r = await runTest(() => api.testRuntime(name))
  tests[name] = r
  emit('tested', name, r)
}
/** The command a runtime lacks, when its error says it isn't installed; else ''. */
const missing = (r: Setup['runtimes'][number]) => /: (\S+) isn't installed or isn't on PATH$/.exec(r.error ?? '')?.[1] ?? ''
const done = (name: string) => (tests[name] && tests[name] !== 'running' ? (tests[name] as TestResult) : undefined)
</script>

<template>
  <div v-for="r in runtimes" :key="r.name" class="status-row">
    <span class="mono">{{ r.name }}</span>
    <template v-if="r.error && missing(r)">
      <span><span class="error">Not installed</span> <span class="faint">· needs {{ missing(r) }} on your PATH</span></span>
      <span v-if="r.install_command" class="install">
        <span class="faint">Install:</span> <code>{{ r.install_command }}</code>
        <Tip text="Copy the command">
          <button type="button" class="icon small" :aria-label="`Copy the install command for ${r.name}`" @click="copyText(r.install_command)"><Copy :size="14" aria-hidden="true" /></button>
        </Tip>
      </span>
    </template>
    <span v-else-if="r.error" class="error">{{ r.error }}</span>
    <template v-else>
      <span class="ok">Installed</span>
      <button class="small" :disabled="tests[r.name] === 'running'" @click="test(r.name)">{{ tests[r.name] === 'running' ? 'Testing…' : 'Test' }}</button>
      <span v-if="done(r.name)" :class="done(r.name)!.ok ? 'ok' : 'error'">
        {{ done(r.name)!.ok ? 'works: it opened a session' : done(r.name)!.error }}
      </span>
    </template>
  </div>
</template>

<style scoped>
.status-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-3);
  font-size: var(--text-base);
}
.install {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.ok {
  color: var(--ok);
}
</style>
