<script setup lang="ts">
// The step rail: where the run is, at a glance. Clicking a step shows it in
// the chat and its details; the step you're reading in the chat is
// highlighted.
import { computed } from 'vue'
import type { Run, Step } from '../api'
import { readable, took } from '../format'
import type { RailRow } from '../rail'
import { stepLabel } from '../steps'

const props = defineProps<{ rows: RailRow[]; run: Run; selected?: number; reading?: number }>()
const emit = defineEmits<{ select: [step: number]; toggle: [key: string, collapsed: boolean] }>()

const icon: Record<string, string> = {
  succeeded: '✓',
  failed: '✗',
  aborted: '✗',
  running: '◐',
  queued: '◷',
  retrying: '↻',
  waiting: '?',
  skipped: '↷',
  superseded: '·',
  cancelled: '■',
}

// A route step waits for events, not for you, unless something asked you.
const forEvents = (s: Step) => s.status === 'waiting' && s.id === props.run.route_wait?.step

// Bars show each step's share of the run's time so far.
const total = computed(() => {
  const start = props.run.started_at ?? props.run.created_at
  if (!start) return 1
  const end = props.run.ended_at ? new Date(props.run.ended_at) : new Date()
  return Math.max(1, end.getTime() - new Date(start).getTime())
})
function share(started?: string, ended?: string) {
  if (!started) return 0
  const ms = (ended ? new Date(ended) : new Date()).getTime() - new Date(started).getTime()
  return Math.min(100, Math.max(1, (100 * ms) / total.value))
}
const done = computed(() => props.rows.filter((r) => r.type === 'step' && r.depth === 0 && r.step.status === 'succeeded').length)
const all = computed(() => props.rows.filter((r) => r.depth === 0 && r.type !== 'round').length)
</script>

<template>
  <nav class="rail" aria-label="Steps">
    <div class="rail-head">
      <h2>Steps</h2>
      <span class="faint">{{ done }} of {{ all }} done</span>
    </div>
    <ul>
      <li v-for="r in rows" :key="r.key" :style="{ paddingLeft: `${8 + r.depth * 16}px` }">
        <button
          v-if="r.type === 'step'"
          class="row"
          :class="[forEvents(r.step) ? 'for-events' : r.step.status, { selected: r.step.id === selected, reading: r.step.id === reading }]"
          @click="emit('select', r.step.id)"
        >
          <span class="icon" :aria-label="forEvents(r.step) ? 'Waiting for events' : readable(r.step.status)">
            <span v-if="r.step.status === 'running'" class="live-dot" />
            <template v-else>{{ forEvents(r.step) ? icon.queued : (icon[r.step.status] ?? '·') }}</template>
          </span>
          <span class="name">
            <span class="step-name">{{ stepLabel(r.step) }}</span>
            <span class="faint">
              {{ r.step.kind }}<template v-if="r.step.attempts > 1"> · attempt {{ r.step.attempts }}</template>
            </span>
            <span class="bar" :style="{ width: `${share(r.step.started_at, r.step.ended_at)}%` }" />
          </span>
          <span class="faint tnum time">{{ took(r.step.started_at, r.step.ended_at) }}</span>
        </button>

        <button v-else-if="r.type === 'round'" class="row round" :class="r.status" @click="emit('toggle', r.key, !r.collapsed)">
          <span class="icon">{{ r.collapsed ? '▸' : '▾' }}</span>
          <span class="name">
            <span>Round {{ r.round }}</span>
            <span class="faint">{{ r.round === r.of ? 'latest' : 'earlier' }} · {{ readable(r.status).toLowerCase() }}</span>
          </span>
        </button>

        <div v-else class="row pending">
          <span class="icon">○</span>
          <span class="name">
            <span>{{ r.id }}</span>
            <span class="faint">{{ r.kind }} · not reached</span>
          </span>
        </div>
      </li>
    </ul>
  </nav>
</template>

<style scoped>
.rail {
  padding: var(--space-4) var(--space-3);
}
.rail-head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  padding: 0 var(--space-2) var(--space-2);
}
.rail-head h2 {
  margin: 0;
}
ul {
  list-style: none;
  margin: 0;
  padding: 0;
}
.row {
  all: unset;
  box-sizing: border-box;
  display: flex;
  gap: var(--space-2);
  align-items: flex-start;
  width: 100%;
  padding: var(--space-2) var(--space-2);
  border-radius: var(--radius);
  cursor: pointer;
}
.row:hover {
  background: var(--hover);
}
.row.reading {
  background: var(--hover);
}
.row.selected {
  background: var(--selected);
  box-shadow: inset 2px 0 0 var(--accent);
}
.pending {
  cursor: default;
  opacity: 0.7;
}
.pending .icon {
  color: var(--border-strong);
}
.icon {
  width: 16px;
  display: inline-grid;
  place-items: center;
  font-weight: 600;
  flex: none;
}
.step-name {
  font-weight: 500;
}
.succeeded > .icon {
  color: var(--ok);
}
.failed > .icon,
.aborted > .icon {
  color: var(--bad);
}
.running > .icon,
.retrying > .icon {
  color: var(--live);
}
.waiting > .icon {
  color: var(--you-strong);
}
.for-events > .icon {
  color: var(--muted);
}
.superseded {
  opacity: 0.5;
}
.name {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.name .faint {
  font-size: var(--text-sm);
}
.bar {
  height: 3px;
  margin-top: var(--space-1);
  border-radius: var(--radius-sm);
  background: var(--border-strong);
}
.succeeded .bar {
  background: var(--ok-border);
}
.failed .bar {
  background: var(--bad-border);
}
.running .bar,
.waiting .bar {
  background: var(--you-border);
}
.time {
  font-size: var(--text-sm);
}
</style>
