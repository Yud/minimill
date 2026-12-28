<script setup lang="ts">
// The selected step's details: what the chat doesn't show: every attempt, the structured output,
// and the step's diff.
import When from './When.vue'
import { TabsContent, TabsList, TabsRoot, TabsTrigger, ToggleGroupItem, ToggleGroupRoot } from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, type Attempt, type Diff, type Step } from '../api'
import { RotateCw, SkipForward } from 'lucide-vue-next'
import { took, usageModel, usageRows } from '../format'
import { servedWords, useKinds } from '../kinds'
import { agentOf, canSkip, stepLabel } from '../steps'
import DiffView from './DiffView.vue'
import ErrorText from './ErrorText.vue'
import StatusBadge from './StatusBadge.vue'
import Tip from './Tip.vue'
import { X } from 'lucide-vue-next'

const props = defineProps<{ run: string; step: Step; canRetry: boolean; definition?: unknown; versions?: Record<string, string> }>()
const emit = defineEmits<{ close: []; retry: [step: number]; skip: [step: number] }>()

const kinds = useKinds()
const served = computed(() => servedWords(kinds.value, props.step))
const tab = ref('attempts')
const attempts = ref<Attempt[]>([])
const diff = ref<Diff>()
const diffError = ref<string>()
const loadingDiff = ref(false)
// Whose diff: the selected step's, or the whole run's so far.
const scope = ref<'step' | 'run'>('step')
// Clicking the chosen one again would choose neither.
watch(scope, (v) => !v && (scope.value = 'step'))

watch(
  () => [props.step.id, props.step.attempts, props.step.status],
  async () => {
    attempts.value = (await api.attempts(props.run, props.step.id)).data
  },
  { immediate: true },
)

// A step without a starting commit ran before the run had a workspace, such
// as the one that reads the ticket: it changed no files, and has no diff.
const noDiff = computed(() => scope.value === 'step' && !props.step.head)

async function loadDiff() {
  if (noDiff.value) return
  loadingDiff.value = true
  diffError.value = undefined
  try {
    diff.value = (scope.value === 'run' ? await api.runDiff(props.run) : await api.diff(props.run, props.step.id)).data
  } catch (e) {
    diff.value = undefined
    diffError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loadingDiff.value = false
  }
}
watch(
  () => [tab.value, scope.value, props.step.id, props.step.status, props.step.head],
  () => tab.value === 'diff' && loadDiff(),
)

const short = (c?: string) => c?.slice(0, 8)
// Attempts newest first, with runs of the same failure grouped: the error
// shows once ("2 attempts, same error").
const groups = computed(() => {
  const out: { attempts: Attempt[]; first: Attempt }[] = []
  for (const a of [...attempts.value].reverse()) {
    const last = out[out.length - 1]
    if (last && a.error && a.status === last.first.status && a.error === last.first.error) last.attempts.push(a)
    else out.push({ attempts: [a], first: a })
  }
  return out
})
// An agent step: which agent, and which version of it, to compare
// results before and after a change.
const agent = computed(() => (props.step.kind === 'agent' ? agentOf(props.definition, props.step) : undefined))
const agentVersion = computed(() => (agent.value ? props.versions?.[`agent:${agent.value}`]?.replace('sha256:', '').slice(0, 8) : undefined))
// The model the latest attempt ran on, as the runtime named it.
const model = computed(() => {
  for (const a of [...attempts.value].reverse()) {
    const m = usageModel(a.usage)
    if (m) return m
  }
  return undefined
})
const sandbox = computed(() => {
  const usage = attempts.value.at(-1)?.usage
  return usage && typeof usage === 'object' && 'sandbox' in usage && typeof usage.sandbox === 'string' ? usage.sandbox : undefined
})
const live = computed(() => ['running', 'waiting', 'retrying'].includes(props.step.status))
</script>

<template>
  <aside class="details">
    <header>
      <div>
        <h3>{{ stepLabel(step) }}</h3>
        <p class="faint">{{ step.kind }} · {{ step.workflow }}<template v-if="step.round"> · round {{ step.round }}</template></p>
        <p v-if="step.action" class="faint">
          calls <span class="mono">{{ step.action }}</span><template v-if="served">, served by {{ served }}</template>
        </p>
        <p v-if="agent" class="faint">
          agent <span class="mono">{{ agent }}</span><template v-if="agentVersion">, version <span class="mono">{{ agentVersion }}</span></template><template v-if="model">, model <span class="mono">{{ model }}</span></template>
        </p>
        <p v-if="agent && sandbox" class="faint">Ran in {{ sandbox }}.</p>
      </div>
      <div class="head-actions">
        <Tip text="Run this step again, and the steps after it">
          <button v-if="canRetry && step.kind !== 'prepare' && step.status !== 'superseded'" class="retry" @click="emit('retry', step.id)">
            <RotateCw :size="14" aria-hidden="true" /> Retry step
          </button>
        </Tip>
        <Tip v-if="canSkip(step)" text="Stop this step and go on with the run">
          <button class="retry" @click="emit('skip', step.id)"><SkipForward :size="14" aria-hidden="true" /> Skip step</button>
        </Tip>
        <Tip text="Close details">
          <button class="icon small" aria-label="Close details" @click="emit('close')"><X :size="14" aria-hidden="true" /></button>
        </Tip>
      </div>
    </header>

    <TabsRoot v-model="tab">
      <TabsList class="tabs" aria-label="Step details">
        <TabsTrigger value="attempts" class="tab">Attempts</TabsTrigger>
        <TabsTrigger value="output" class="tab">Output</TabsTrigger>
        <TabsTrigger value="diff" class="tab">Diff</TabsTrigger>
      </TabsList>

      <TabsContent value="attempts">
        <p v-if="!attempts.length" class="faint">Not started.</p>
        <div v-for="g in groups" :key="g.first.attempt" class="attempt">
          <div class="attempt-head">
            <strong v-if="g.attempts.length === 1">Attempt {{ g.first.attempt }}</strong>
            <strong v-else>Attempts {{ g.attempts[g.attempts.length - 1]!.attempt }}–{{ g.first.attempt }}</strong>
            <StatusBadge :status="g.first.status" />
          </div>
          <p v-if="g.attempts.length > 1" class="faint">{{ g.attempts.length }} attempts, same error</p>
          <p v-for="a in g.attempts" :key="a.attempt" class="faint">
            <template v-if="g.attempts.length > 1">{{ a.attempt }}: </template>
            <When :at="a.started_at" />
            <template v-if="a.started_at"> · <span class="tnum">{{ took(a.started_at, a.ended_at) }}</span></template>
            <template v-if="a.commit"> · commit <code>{{ short(a.commit) }}</code></template>
          </p>
          <p v-if="g.first.error" class="error"><ErrorText :error="g.first.error" /></p>
          <template v-for="a in g.attempts" :key="`u${a.attempt}`">
            <dl v-if="usageRows(a.usage).length" class="usage">
              <template v-for="r in usageRows(a.usage)" :key="r.label">
                <dt class="faint">{{ r.label }}</dt>
                <dd class="mono">{{ r.value }}</dd>
              </template>
            </dl>
          </template>
        </div>
      </TabsContent>

      <TabsContent value="output">
        <p v-if="step.output === undefined" class="faint">{{ live ? 'Not finished yet.' : 'No output.' }}</p>
        <pre v-else class="mono json">{{ JSON.stringify(step.output, null, 2) }}</pre>
        <p v-if="step.head" class="faint">Started at commit <code>{{ short(step.head) }}</code></p>
      </TabsContent>

      <TabsContent value="diff">
        <ToggleGroupRoot v-model="scope" type="single" class="scope" aria-label="Diff of" :disabled="loadingDiff">
          <ToggleGroupItem value="step" class="scope-item">This step</ToggleGroupItem>
          <ToggleGroupItem value="run" class="scope-item">Whole run</ToggleGroupItem>
        </ToggleGroupRoot>
        <p v-if="noDiff" class="faint">No changes.</p>
        <template v-else>
          <div class="diff-head">
            <span class="faint">
              <template v-if="diff"><code>{{ short(diff.from) }}</code> → <code>{{ diff.to ? short(diff.to) : 'working tree' }}</code></template>
            </span>
            <button :disabled="loadingDiff" @click="loadDiff">Refresh</button>
          </div>
          <p v-if="diffError" class="error">{{ diffError }}</p>
          <DiffView v-else-if="diff" :patch="diff.patch" />
          <p v-else class="faint">Loading…</p>
        </template>
      </TabsContent>
    </TabsRoot>
  </aside>
</template>

<style scoped>
.details {
  padding: var(--space-4) var(--space-4);
}
header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
}
h3 {
  margin: 0;
  font-size: var(--text-md);
}
header p {
  margin: 2px 0 var(--space-3);
}
.head-actions {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}
.close {
  border: none;
  background: none;
  padding: 2px var(--space-2);
  color: var(--muted);
}
.tabs {
  margin-bottom: var(--space-3);
}
.attempt {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  margin-bottom: var(--space-2);
  background: var(--surface);
}
.attempt p {
  margin: var(--space-1) 0 0;
}
.attempt-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
.usage {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 2px var(--space-3);
  margin: var(--space-2) 0 0;
  font-size: var(--text-sm);
}
.usage dd {
  margin: 0;
  word-break: break-all;
}
.json {
  font-size: var(--text-sm);
  background: var(--sidebar);
  border: 1px solid var(--border);
  padding: var(--space-2);
  border-radius: var(--radius);
  white-space: pre-wrap;
  word-break: break-word;
}
.scope {
  display: inline-flex;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  overflow: hidden;
  margin-bottom: var(--space-2);
}
.scope-item {
  all: unset;
  padding: var(--space-1) var(--space-3);
  cursor: pointer;
  font-size: var(--text-base);
  color: var(--muted);
}
.scope-item + .scope-item {
  border-left: 1px solid var(--border-strong);
}
.scope-item[data-state='on'] {
  background: var(--accent-bg);
  color: var(--accent);
}
.diff-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: var(--space-2);
}
.retry {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  white-space: nowrap;
}
</style>
