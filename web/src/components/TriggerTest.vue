<script setup lang="ts">
// Testing a trigger: a dry run on
// what matches its query now. What each connector fetched, every check on
// each item, and the trigger's recent decisions on real events.
import CheckBox from './CheckBox.vue'
import StatusBadge from './StatusBadge.vue'
import When from './When.vue'
import { ref, watch } from 'vue'
import { api, type Check, type JsonSchema, type Trigger, type TriggerDecision, type TriggerTest } from '../api'
import { ticketWords } from '../triggers'
import { changeableFields, checkBadge, checkLabels, checkValues, hasChangedFields, ticketsOf, verdictWords } from '../triggerTest'

const props = defineProps<{
  /** The trigger as the dialog has it, saved or not. */
  trigger: Trigger
  payloadSchema?: JsonSchema
}>()

const changed = ref<string[]>([])
const fields = changeableFields(props.payloadSchema)
const canPretend = hasChangedFields(props.payloadSchema)
function setChanged(f: string, on: boolean) {
  changed.value = on ? [...changed.value, f] : changed.value.filter((x) => x !== f)
}

const result = ref<TriggerTest>()
const error = ref<string>()
const busy = ref(false)
const decisions = ref<TriggerDecision[]>()
const decisionsError = ref<string>()

async function run() {
  busy.value = true
  error.value = undefined
  try {
    result.value = (await api.testTrigger(props.trigger, changed.value)).data
  } catch (e) {
    result.value = undefined
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
  if (!props.trigger.id) return
  try {
    decisions.value = (await api.triggerDecisions(props.trigger.id)).data.decisions
    decisionsError.value = undefined
  } catch (e) {
    decisionsError.value = e instanceof Error ? e.message : String(e)
  }
}
watch(changed, run)
defineExpose({ run })
run()

const title = (payload?: Record<string, unknown>) => ticketWords(payload) || '(no key)'
const status = (payload?: Record<string, unknown>) => (typeof payload?.status === 'string' ? payload.status : '')
const blocking = (checks?: Check[]) => checks?.find((c) => c.name === 'repeat' && c.status === 'failed' && c.run)?.run
</script>

<template>
  <section class="trigger-test" aria-live="polite">
    <h3>Test</h3>

    <div v-if="canPretend" class="pretend">
      <span class="label">Pretend these fields changed</span>
      <div class="fields">
        <CheckBox v-for="f in fields" :key="f" :model-value="changed.includes(f)" @update:model-value="(v: boolean) => setChanged(f, v)">
          <span class="mono">{{ f }}</span>
        </CheckBox>
      </div>
    </div>

    <p v-if="busy && !result" class="faint">Asking the connectors…</p>
    <p v-if="error" class="error">{{ error }}</p>

    <template v-if="result">
      <h4>Fetched</h4>
      <p v-if="!result.sources.length" class="faint">No connector reports this event now.</p>
      <div v-for="s in result.sources" :key="s.scope" class="source">
        <dl class="facts">
          <dt>Connector</dt>
          <dd>{{ s.connector }}</dd>
          <template v-if="s.account">
            <dt>Account</dt>
            <dd>{{ s.account }}</dd>
          </template>
          <dt>Query</dt>
          <dd class="mono">{{ s.query }}</dd>
          <template v-if="s.with && Object.keys(s.with).length">
            <dt>Parameters</dt>
            <dd class="mono">{{ JSON.stringify(s.with) }}</dd>
          </template>
          <dt>Asked at</dt>
          <dd><When :at="s.asked_at" /></dd>
          <template v-if="s.error">
            <dt>Error</dt>
            <dd class="error">{{ s.error }}</dd>
          </template>
          <template v-else>
            <dt>Items</dt>
            <dd>{{ s.count }}</dd>
          </template>
        </dl>
        <ul v-if="ticketsOf(s, result.tickets).length" class="items">
          <li v-for="t in ticketsOf(s, result.tickets)" :key="t.event.id">
            {{ title(t.event.payload) }}<span v-if="status(t.event.payload)" class="faint"> · Status: {{ status(t.event.payload) }}</span>
          </li>
        </ul>
      </div>

      <h4>Filtered</h4>
      <p v-if="!result.tickets.length" class="faint">Nothing to filter.</p>
      <div v-for="t in result.tickets" :key="`${t.event.scope}|${t.event.id}`" class="ticket">
        <div class="ticket-head">
          <span class="name">{{ title(t.event.payload) }}</span>
          <span :class="t.runs ? 'ok' : 'you'">{{ verdictWords(t) }}</span>
          <RouterLink v-if="blocking(t.checks)" :to="`/runs/${blocking(t.checks)}`" class="mono small">{{ blocking(t.checks) }}</RouterLink>
        </div>
        <table class="checks">
          <thead>
            <tr>
              <th>Check</th>
              <th>Status</th>
              <th>Details</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="c in t.checks ?? []" :key="c.name" :data-check="c.name">
              <td>{{ checkLabels[c.name] }}</td>
              <td><StatusBadge v-bind="checkBadge(c)" /></td>
              <td>
                <div v-if="c.reason">{{ c.reason }}</div>
                <div v-if="c.expr" class="mono small">{{ c.expr }}</div>
                <div v-for="v in checkValues(c)" :key="v.label" class="small">
                  <span class="faint">{{ v.label }}:</span> <span class="mono">{{ v.value }}</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <pre class="payload mono">{{ JSON.stringify(t.event.payload, null, 2) }}</pre>
      </div>
    </template>

    <template v-if="trigger.id">
      <h4>Recent events</h4>
      <p v-if="decisionsError" class="error">{{ decisionsError }}</p>
      <p v-else-if="decisions && !decisions.length" class="faint">This trigger hasn't decided on any event yet.</p>
      <div v-for="(d, i) in decisions ?? []" :key="i" class="ticket">
        <div class="ticket-head">
          <span class="faint"><When :at="d.decided_at" /></span>
          <span class="name">{{ title(d.event?.payload) }}</span>
          <template v-if="d.outcome === 'started' && d.run">
            <span class="ok">Started</span>
            <RouterLink :to="`/runs/${d.run}`" class="mono small">{{ d.run }}</RouterLink>
          </template>
          <span v-else class="you">Skipped{{ d.reason ? `: ${d.reason}` : '' }}</span>
        </div>
        <ul v-if="d.checks.length" class="decision-checks">
          <li v-for="c in d.checks" :key="c.name">
            <StatusBadge v-bind="checkBadge(c)" /> {{ checkLabels[c.name] }}<span v-if="c.reason" class="faint">: {{ c.reason }}</span>
          </li>
        </ul>
      </div>
    </template>
  </section>
</template>

<style scoped>
.trigger-test {
  margin-top: var(--space-4);
  padding-top: var(--space-4);
  border-top: 1px solid var(--border);
}
h3 {
  font-size: var(--text-md);
  margin: 0 0 var(--space-3);
}
h4 {
  font-size: var(--text-sm);
  font-weight: 600;
  margin: var(--space-4) 0 var(--space-2);
}
p {
  margin: var(--space-1) 0;
}
.label {
  font-weight: 500;
}
.pretend .fields {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-4);
  margin-top: var(--space-2);
}
.source,
.ticket {
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  padding: var(--space-3) var(--space-4);
  margin-bottom: var(--space-3);
}
.facts {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: 0;
}
.facts dt {
  color: var(--muted);
}
.facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.items,
.decision-checks {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-4);
}
.decision-checks {
  list-style: none;
  padding-left: 0;
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-3);
  font-size: var(--text-sm);
}
.ticket-head {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
  align-items: baseline;
  margin-bottom: var(--space-2);
}
.ticket-head .name {
  font-weight: 500;
}
.checks {
  width: 100%;
  border-collapse: collapse;
}
.checks th {
  text-align: left;
  color: var(--muted);
  font-size: var(--text-xs);
  font-weight: 500;
  padding: var(--space-1) var(--space-2);
  border-bottom: 1px solid var(--border);
}
.checks td {
  padding: var(--space-2);
  vertical-align: top;
  border-bottom: 1px solid var(--border);
  overflow-wrap: anywhere;
}
.checks td:first-child {
  white-space: nowrap;
}
.small {
  font-size: var(--text-sm);
}
.payload {
  margin: var(--space-3) 0 0;
  padding: var(--space-3);
  background: var(--surface-2);
  border-radius: var(--radius);
  font-size: var(--text-sm);
  overflow: auto;
  max-height: 240px;
}
.ok {
  color: var(--ok);
}
.you {
  color: var(--you);
}
</style>
