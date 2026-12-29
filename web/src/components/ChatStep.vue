<script setup lang="ts">
// One step in the run chat: a divider, then what the step did, by
// kind. Shell and action steps are a line or two, an agent step is its
// conversation, a question is asked where it happened. Steps that run
// other steps (uses, branch) hold them, by round.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { ChevronRight } from 'lucide-vue-next'
import { computed, ref, watch } from 'vue'
import { api, type Attempt, type InboxItem } from '../api'
import { waitSubject } from '../waitWords'
import { closedWords } from '../home'
import { readable, took } from '../format'
import { repeats, stepLabel, type StepNode } from '../steps'
import AgentTranscript from './AgentTranscript.vue'
import ItemText from './ItemText.vue'
import MarkdownText from './MarkdownText.vue'
import QuestionBox from './QuestionBox.vue'
import StatusBadge from './StatusBadge.vue'
import StepLog from './StepLog.vue'

const props = defineProps<{ node: StepNode; run: string; project?: string; items: InboxItem[]; linkedItem?: number; linkedSteps?: ReadonlySet<number> }>()
const emit = defineEmits<{ answered: [] }>()

const s = computed(() => props.node.step)
const out = computed(() => (s.value.output ?? {}) as Record<string, unknown>)
const active = computed(() => ['running', 'waiting', 'retrying', 'queued'].includes(s.value.status))
const openItem = computed(() => props.items.find((i) => i.step === s.value.id && i.status === 'open' && i.kind !== 'failed' && i.kind !== 'notice'))
// Notices tell you something and need no answer: a child of a route step
// that failed while the route keeps waiting, or a step's notify:.
const notices = computed(() => props.items.filter((i) => i.step === s.value.id && i.status === 'open' && i.kind === 'notice'))
const dismiss = async (id: number) => {
  await api.dismiss(id)
  emit('answered')
}
const retryError = ref('')
const retryChild = async (id: number) => {
  retryError.value = ''
  try {
    await api.retryChild(id)
  } catch (e) {
    retryError.value = e instanceof Error ? e.message : String(e)
    return
  }
  emit('answered')
}
const historyItem = computed(() => props.items.find((i) =>
  i.id === props.linkedItem && i.step === s.value.id && i.status !== 'answered' && i.id !== openItem.value?.id &&
  !notices.value.some((n) => n.id === i.id),
))
const answered = computed(() => props.items.filter((i) => i.step === s.value.id && i.status === 'answered'))
const repeated = computed(() => repeats(props.node))
const lastRound = computed(() => Math.max(0, ...props.node.rounds.map((r) => r.round)))

// Earlier attempts, for a step that was retried.
const attempts = ref<Attempt[]>([])
watch(
  () => [s.value.attempts, s.value.status],
  async () => {
    if (s.value.attempts > 1) attempts.value = (await api.attempts(props.run, s.value.id)).data
  },
  { immediate: true },
)
const earlier = computed(() => attempts.value.filter((a) => a.attempt < s.value.attempts))

/** The repo command a skipped shell step needed and the project doesn't set. */
const missing = computed(() => (s.value.status === 'skipped' && typeof out.value.missing_command === 'string' ? out.value.missing_command : ''))
const summary = computed(() => (typeof out.value.summary === 'string' ? out.value.summary : ''))
const resultLists = computed(() => {
  const fields = Array.isArray(s.value.output) ? [['Results', s.value.output] as const] : Object.entries(out.value)
  return fields.flatMap(([label, value]) => {
    if (!Array.isArray(value) || !value.length ||
        !value.every((item) => item && typeof item === 'object' && !Array.isArray(item))) return []
    return [{ label: readable(label), items: value as Record<string, unknown>[] }]
  })
})
const pretty = (v: unknown) => JSON.stringify(v, null, 2)
</script>

<template>
  <section :id="`step-${s.id}`" class="chat-step" :data-step="s.id">
    <header class="divider">
      <span class="name">{{ stepLabel(s) }}</span>
      <span class="faint">{{ s.kind === 'route_case' ? 'event' : s.kind }}<template v-if="s.attempts > 1"> · attempt {{ s.attempts }}</template></span>
      <span class="line" />
      <StatusBadge v-if="s.status !== 'succeeded'" :status="s.kind === 'route' && s.status === 'waiting' && !openItem ? 'waiting_for_events' : s.status" />
      <span class="faint tnum">{{ s.status === 'succeeded' ? '✓ ' : '' }}{{ took(s.started_at, s.ended_at) }}</span>
    </header>

    <p v-if="s.status === 'queued'" class="line-entry queued">
      Waiting for an agent slot: as many agents as your limits allow are running. It starts when one ends; raise
      <code>limits.agents</code> in your settings to run more at once.
    </p>

    <p v-for="(reason, i) in s.skipped_waits" :key="i" class="line-entry faint">
      You continued without waiting for {{ waitSubject(reason) }}
    </p>

    <!-- Earlier attempts: their error, and an agent's conversation on demand. -->
    <CollapsibleRoot v-for="a in earlier" :key="a.attempt" class="earlier">
      <CollapsibleTrigger class="link-like faint">
        <ChevronRight :size="12" class="chev" aria-hidden="true" />
        Attempt {{ a.attempt }}: {{ readable(a.status).toLowerCase() }}
        <template v-if="s.kind === 'agent'"> · show the conversation</template>
        <template v-else-if="s.kind === 'shell'"> · show the output</template>
      </CollapsibleTrigger>
      <CollapsibleContent class="expanded">
        <AgentTranscript v-if="s.kind === 'agent'" :run="run" :step="s.id" :attempt="a.attempt" :live="false" />
        <StepLog v-else-if="s.kind === 'shell'" :run="run" :step="s.id" :attempt="a.attempt" :live="false" />
      </CollapsibleContent>
    </CollapsibleRoot>

    <!-- prepare: the workspace. -->
    <p v-if="s.kind === 'prepare' && out.branch" class="line-entry faint">
      Workspace ready on branch <code>{{ out.branch }}</code>
    </p>

    <!-- shell: one line, output on demand (open when it failed or runs). -->
    <CollapsibleRoot v-else-if="s.kind === 'shell' && !missing" :default-open="active || s.status === 'failed'" class="line-entry">
      <CollapsibleTrigger class="link-like">
        <span class="faint">exit {{ out.exit_code ?? '…' }} · output</span>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <StepLog :run="run" :step="s.id" :attempt="Math.max(1, s.attempts)" :live="active" />
      </CollapsibleContent>
    </CollapsibleRoot>

    <!-- action: its result. -->
    <details v-else-if="s.kind === 'action' && s.output !== undefined" class="line-entry">
      <summary class="faint">result</summary>
      <pre class="mono json">{{ pretty(s.output) }}</pre>
    </details>

    <!-- agent: the conversation; once done, its summary first. -->
    <template v-else-if="s.kind === 'agent'">
      <div v-if="summary && !active" class="summary">
        <strong>Summary</strong>
        <MarkdownText :text="summary" />
      </div>
      <div v-for="list in resultLists" :key="list.label" class="summary results">
        <strong>{{ list.label }}</strong>
        <ul>
          <li v-for="(item, index) in list.items" :key="index">
            <div v-for="(value, key) in item" :key="key">
              <strong>{{ readable(key) }}:</strong> {{ typeof value === 'object' ? JSON.stringify(value) : value }}
            </div>
          </li>
        </ul>
      </div>
      <AgentTranscript v-if="active" :run="run" :step="s.id" :attempt="Math.max(1, s.attempts)" :live="true" :queued="s.status === 'queued'" />
      <CollapsibleRoot v-else-if="s.attempts > 0">
        <CollapsibleTrigger class="link-like show"><ChevronRight :size="14" class="chev" aria-hidden="true" /> Show the conversation</CollapsibleTrigger>
        <CollapsibleContent class="expanded">
          <AgentTranscript :run="run" :step="s.id" :attempt="s.attempts" :live="false" />
        </CollapsibleContent>
      </CollapsibleRoot>
    </template>

    <!-- Questions answered here, and the one waiting. -->
    <p v-for="i in answered" :id="`inbox-${i.id}`" :key="i.id" class="line-entry answered">
      <span class="faint">{{ i.title }}</span> — you answered <strong>{{ i.answer?.choice || 'in your own words' }}</strong>
      <template v-if="i.answer?.text">: “{{ i.answer.text }}”</template>
    </p>
    <div v-for="n in notices" :id="`inbox-${n.id}`" :key="n.id" class="card notice">
      <ItemText :item="n" />
      <div class="notice-actions">
        <button v-if="n.body?.retry" class="small positive" @click="retryChild(n.id)">Retry</button>
        <a v-if="n.body?.link" class="button small" :href="n.body.link" target="_blank" rel="noopener noreferrer">Open ↗</a>
        <button class="small negative" @click="dismiss(n.id)">Dismiss</button>
      </div>
    </div>
    <p v-if="retryError" class="error">{{ retryError }}</p>
    <div v-if="openItem" :id="`inbox-${openItem.id}`" class="card you ask">
      <div class="ask-head">
        {{ openItem.kind === 'question' ? 'The agent asks' : openItem.kind === 'interrupted' ? 'Minimill stopped during this step' : 'Your decision' }}
      </div>
      <QuestionBox :item="openItem" @done="emit('answered')" />
    </div>

    <div v-if="historyItem" :id="`inbox-${historyItem.id}`" class="card notice">
      <ItemText :item="historyItem" />
      <span class="faint">{{ closedWords(historyItem) }}</span>
    </div>

    <p v-if="missing" class="line-entry">
      Skipped: this project has no <strong>{{ missing }}</strong> command.
      <RouterLink :to="{ path: '/settings', query: project ? { project } : {}, hash: '#commands' }">Add one in Settings</RouterLink>
    </p>
    <!-- A failure's error shows once, in the step's details and the run's banner. -->
    <p v-else-if="s.error && ['aborted', 'skipped'].includes(s.status)" class="line-entry">
      {{ s.error }}
    </p>

    <!-- Steps it ran, by round. -->
    <div v-for="r in node.rounds" :key="r.round" class="children">
      <CollapsibleRoot v-if="repeated" :default-open="r.round === lastRound || r.children.some((c) => linkedSteps?.has(c.step.id))">
        <CollapsibleTrigger class="round-head link-like">
          <span class="mono">{{ s.step_id }}</span> round {{ r.round }} of {{ lastRound }}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <ChatStep v-for="c in r.children" :key="c.step.id" :node="c" :run="run" :project="project" :items="items" :linked-item="linkedItem" :linked-steps="linkedSteps" @answered="emit('answered')" />
        </CollapsibleContent>
      </CollapsibleRoot>
      <template v-else>
        <ChatStep v-for="c in r.children" :key="c.step.id" :node="c" :run="run" :project="project" :items="items" :linked-item="linkedItem" :linked-steps="linkedSteps" @answered="emit('answered')" />
      </template>
    </div>
  </section>
</template>

<style scoped>
.chat-step {
  padding: var(--space-1) 0 var(--space-3);
  scroll-margin-top: var(--space-3);
}
.divider {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: var(--space-3) 0 var(--space-2);
}
.name {
  font-weight: 600;
}
.line {
  flex: 1;
  height: 1px;
  background: var(--border);
}
.line-entry {
  margin: var(--space-1) 0;
}
.link-like {
  all: unset;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  cursor: pointer;
}
.link-like .chev {
  transition: transform 0.1s;
}
.link-like[data-state='open'] .chev {
  transform: rotate(90deg);
}
/* What a "show" opens: framed, on the nested surface. */
.expanded {
  margin: var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  background: var(--surface-2);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.link-like:hover {
  color: var(--text);
}
.show {
  color: var(--link);
  font-size: var(--text-base);
}
.earlier {
  margin: var(--space-1) 0;
  font-size: var(--text-base);
}
.summary {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: var(--space-3) var(--space-3);
  margin-bottom: var(--space-2);
}
.results ul {
  margin: var(--space-2) 0 0;
  padding-inline-start: var(--space-5);
}
.results li {
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.results li + li {
  margin-top: var(--space-2);
}
.json {
  font-size: var(--text-sm);
  background: var(--sidebar);
  padding: var(--space-2);
  border-radius: var(--radius);
  white-space: pre-wrap;
}
.ask {
  padding: var(--space-3) var(--space-4);
  margin: var(--space-3) 0;
  background: var(--ask-bg);
}
/* Stacked: the column is narrow, so buttons beside the text squeeze it. */
.notice {
  padding: var(--space-3) var(--space-4);
  margin: var(--space-3) 0;
}
.notice-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-3);
}
.ask-head {
  color: var(--you);
  font-weight: 500;
  margin-bottom: var(--space-2);
}
.children {
  border-left: 2px solid var(--border);
  padding-left: var(--space-4);
  margin: var(--space-1) 0 0 var(--space-1);
}
.round-head {
  display: block;
  color: var(--muted);
  font-size: var(--text-base);
  margin: var(--space-2) 0 2px;
}
.queued {
  color: var(--muted);
  font-size: var(--text-base);
}
.answered {
  font-size: var(--text-base);
}
</style>
