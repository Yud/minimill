<script setup lang="ts">
// The workflow editor's live diagram, drawn with Vue Flow from the graph
// workflowGraph.ts lays out. Clicking a step of the workflow being edited
// goes to its line; a child workflow opens in place.
import { Maximize, ZoomIn, ZoomOut } from 'lucide-vue-next'
import Tip from './Tip.vue'
import { Handle, MarkerType, Position, VueFlow, useVueFlow, type Edge, type Node } from '@vue-flow/core'
import '@vue-flow/core/dist/style.css'
import { computed, nextTick, onMounted, onUnmounted, ref, watch, h } from 'vue'
import type { WorkflowDef } from '../api'
import { buildGraph, kindLabel, shape, type GraphNode, type StepChanges } from '../workflowGraph'

const props = defineProps<{
  root: string
  workflows: Record<string, WorkflowDef>
  errorLines?: number[]
  /** The workflow shown is the last that parsed, not the current text. */
  stale?: boolean
  /** Vue Flow's id: each diagram on screen needs its own. */
  flowId?: string
  /** A proposal's preview: its changes, marked on the steps. */
  changes?: StepChanges
}>()
const emit = defineEmits<{ select: [line: number] }>()

const expanded = ref(new Set<string>())
const flowId = props.flowId ?? 'workflow-diagram'
const { setViewport, zoomIn, zoomOut } = useVueFlow({ id: flowId })
const box = ref<HTMLElement>()

const graph = computed(() => buildGraph(props.root, props.workflows, { expanded: expanded.value, errorLines: new Set(props.errorLines ?? []), changes: props.changes }))

const nodes = computed<Node<GraphNode>[]>(() =>
  graph.value.nodes.map((n) => ({
    id: n.id,
    type: n.kind,
    position: { x: n.x, y: n.y },
    data: n,
    draggable: false,
    selectable: false,
    connectable: false,
    zIndex: n.kind === 'group' ? -1 : 1,
    style: { width: `${n.width}px`, height: `${n.height}px` },
  })),
)
const edges = computed<Edge[]>(() =>
  graph.value.edges.map((e) => ({
    id: e.id,
    source: e.source,
    target: e.target,
    // A clipped condition shows in full on hover.
    label: e.full ? h('tspan', [h('title', e.full), e.label]) : e.label,
    type: 'smoothstep',
    markerEnd: MarkerType.ArrowClosed,
    animated: !!e.loop,
    class: e.loop ? 'loop' : undefined,
    labelBgPadding: [4, 2] as [number, number],
    labelBgBorderRadius: 4,
  })),
)

// Fit the view when the shape changes (a step added, removed, opened),
// not on every keystroke.
watch(
  () => shape(graph.value),
  async () => {
    await nextTick()
    setTimeout(fit, 30)
  },
  { immediate: true },
)

// The whole graph if it's readable that small; else its width, from the
// top, and the wheel pans down.
function fit() {
  const el = box.value
  const ns = graph.value.nodes
  if (!el || !ns.length) return
  const minX = Math.min(...ns.map((n) => n.x))
  const minY = Math.min(...ns.map((n) => n.y))
  const w = Math.max(...ns.map((n) => n.x + n.width)) - minX
  const h = Math.max(...ns.map((n) => n.y + n.height)) - minY
  const pad = 16
  const cw = el.clientWidth - 2 * pad
  const ch = el.clientHeight - 2 * pad
  // Not below 0.9: smaller, the step names get too small to read.
  const zoom = Math.min(1, Math.max(cw / w, 0.9), Math.max(ch / h, 0.9))
  const x = pad + (cw - w * zoom) / 2 - minX * zoom
  const y = pad + (h * zoom < ch ? (ch - h * zoom) / 2 : 0) - minY * zoom
  void setViewport({ x, y, zoom })
}

// And again when its box changes size, such as when the Ask Minimill
// drawer opens beside it.
let resized: ReturnType<typeof setTimeout> | undefined
const observer = new ResizeObserver(() => {
  clearTimeout(resized)
  resized = setTimeout(fit, 60)
})
onMounted(() => box.value && observer.observe(box.value))
onUnmounted(() => {
  observer.disconnect()
  clearTimeout(resized)
})

function toggle(id: string) {
  const s = new Set(expanded.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  expanded.value = s
}

function click(n: GraphNode) {
  if (n.line) emit('select', n.line)
}
</script>

<template>
  <div ref="box" class="diagram" :class="{ stale }">
    <p v-if="stale" class="stale-note">Out of date: workflow.yaml doesn't parse. Showing the last version that did.</p>
    <p v-if="changes && (changes.removed.length || changes.deleted.length)" class="removed-note">
      <span v-if="changes.removed.length">Removed: <span class="mono">{{ changes.removed.join(', ') }}</span></span>
      <span v-if="changes.deleted.length">Deleted child workflows: <span class="mono">{{ changes.deleted.join(', ') }}</span></span>
    </p>
    <VueFlow
      :id="flowId"
      :nodes="nodes"
      :edges="edges"
      :nodes-draggable="false"
      :nodes-connectable="false"
      :elements-selectable="false"
      :min-zoom="0.2"
      pan-on-scroll
      :max-zoom="1.5"
    >
      <template #node-start="{ data }">
        <div class="n start">{{ data.label }}</div>
        <Handle type="source" :position="Position.Bottom" />
      </template>
      <template #node-step="{ data }">
        <Handle type="target" :position="Position.Top" />
        <div
          class="n step"
          :class="[data.stepKind, data.change, { error: data.error, link: !!data.line }]"
          :title="data.line ? `Line ${data.line}` : `In ${data.workflow}`"
          @click="click(data)"
        >
          <div class="head">
            <span class="kind">{{ kindLabel(data.stepKind) }}</span>
            <span class="id">{{ data.label }}</span>
            <Tip v-if="data.prepares" text="The run's workspace is prepared just before this step. The steps above it run without one.">
              <span class="prepares">prepares workspace</span>
            </Tip>
          </div>
          <div v-if="data.detail" class="detail">
            {{ data.detail }}<span v-if="data.childChange" class="child-change">{{ data.childChange === 'added' ? ' (new)' : ' (changed)' }}</span>
          </div>
          <span v-if="data.change" class="badge" :class="data.change">{{ data.change === 'added' ? 'new' : 'changed' }}</span>
          <button v-if="data.child" class="open" @click.stop="toggle(data.id)">{{ data.expanded ? '− hide' : '+ show' }}</button>
        </div>
        <Handle type="source" :position="Position.Bottom" />
      </template>
      <template #node-case="{ data }">
        <Handle type="target" :position="Position.Top" />
        <div class="n step case" :class="[data.stepKind, data.change, { error: data.error, link: !!data.line }]" @click="click(data)">
          <div class="head">
            <span class="kind">{{ kindLabel(data.stepKind) }}</span>
            <span class="id">{{ data.label }}</span>
          </div>
          <div v-if="data.detail" class="detail">{{ data.detail }}</div>
          <button v-if="data.child" class="open" @click.stop="toggle(data.id)">{{ data.expanded ? '− hide' : '+ show' }}</button>
        </div>
        <Handle type="source" :position="Position.Bottom" />
      </template>
      <template #node-outcome="{ data }">
        <Handle type="target" :position="Position.Top" />
        <div class="n outcome" :class="data.status">{{ data.label }}</div>
        <Handle type="source" :position="Position.Bottom" />
      </template>
      <template #node-group="{ data }">
        <div class="n group">
          <span class="mono">{{ data.label }}</span>
        </div>
      </template>
    </VueFlow>
    <div class="zoom" role="group" aria-label="Zoom">
      <Tip text="Zoom in"><button class="icon small" aria-label="Zoom in" @click="zoomIn()"><ZoomIn :size="14" aria-hidden="true" /></button></Tip>
      <Tip text="Zoom out"><button class="icon small" aria-label="Zoom out" @click="zoomOut()"><ZoomOut :size="14" aria-hidden="true" /></button></Tip>
      <Tip text="Fit"><button class="icon small" aria-label="Fit" @click="fit"><Maximize :size="14" aria-hidden="true" /></button></Tip>
    </div>
  </div>
</template>

<style scoped>
.diagram {
  position: relative;
  height: 100%;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface);
  overflow: hidden;
}
.diagram.stale :deep(.vue-flow__viewport) {
  opacity: 0.45;
}
.stale-note {
  position: absolute;
  z-index: 5;
  top: 8px;
  left: 8px;
  right: 8px;
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
  background: var(--you-bg);
  border: 1px solid var(--you-border);
  color: var(--you);
  font-size: var(--text-sm);
}
.n {
  width: 100%;
  height: 100%;
  box-sizing: border-box;
  font-size: var(--text-sm);
}
.start {
  display: grid;
  place-items: center;
  border-radius: 999px;
  background: var(--strong);
  color: var(--on-strong);
  font-weight: 600;
}
.step {
  position: relative;
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-strong);
  border-left: 4px solid var(--border-strong);
  border-radius: var(--radius);
  background: var(--surface);
  overflow: hidden;
}
.step.link {
  cursor: pointer;
}
.step.link:hover {
  border-color: var(--text);
}
.step.agent {
  border-left-color: var(--kind-agent);
}
.step.shell {
  border-left-color: var(--kind-shell);
}
.step.action {
  border-left-color: var(--kind-action);
}
.step.ask_human {
  border-left-color: var(--you-strong);
  background: var(--you-bg);
}
.step.branch {
  border-left-color: var(--kind-branch);
  border-style: dashed;
  border-left-style: solid;
}
.step.uses {
  border-left-color: var(--kind-uses);
}
.step.added {
  border-color: var(--ok-border);
  background: var(--ok-bg);
}
.step.changed {
  border-color: var(--you-border);
  background: var(--you-bg);
}
.badge {
  position: absolute;
  right: 6px;
  bottom: 4px;
  font-size: var(--text-xs);
  font-weight: 600;
  text-transform: uppercase;
  letter-spacing: 0.04em;
}
.badge.added {
  color: var(--ok);
}
.badge.changed {
  color: var(--you);
}
.child-change {
  color: var(--you);
}
.prepares {
  flex-shrink: 0;
  margin-left: auto;
  font-size: var(--text-xs);
  color: var(--muted);
}
.removed-note {
  position: absolute;
  z-index: 5;
  bottom: 8px;
  left: 8px;
  right: 8px;
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
  background: var(--bad-bg);
  border: 1px solid var(--bad-border);
  color: var(--bad);
  font-size: var(--text-sm);
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-4);
}
.step.error {
  border-color: var(--bad);
  background: var(--bad-bg);
}
.case {
  background: var(--hover);
}
.head {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
  white-space: nowrap;
  overflow: hidden;
}
.kind {
  font-size: var(--text-sm);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--muted);
}
.id {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
}
.detail {
  margin-top: 2px;
  color: var(--muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.open {
  position: absolute;
  right: 6px;
  top: 5px;
  padding: 0 var(--space-2);
  font-size: var(--text-xs);
  border-radius: var(--radius-sm);
}
.outcome {
  display: grid;
  place-items: center;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  background: var(--hover);
  font-weight: 600;
}
.outcome.succeeded {
  background: var(--ok-bg);
  border-color: var(--ok-border);
  color: var(--ok);
}
.outcome.failed {
  background: var(--bad-bg);
  border-color: var(--bad-border);
  color: var(--bad);
}
.group {
  border: 1px dashed var(--kind-uses-border);
  border-radius: var(--radius-lg);
  background: var(--group-bg);
  padding: var(--space-1) var(--space-3);
  color: var(--kind-uses);
  font-size: var(--text-xs);
}
/* Vue Flow turns pointer events off on nodes that can't be selected or
   dragged; steps are clicked to go to their line. */
:deep(.vue-flow__node:not(.vue-flow__node-group)) {
  pointer-events: all !important;
}
:deep(.vue-flow__handle) {
  opacity: 0;
  pointer-events: none;
}
:deep(.vue-flow__edge.loop path) {
  stroke-dasharray: 5 4;
}
:deep(.vue-flow__edge-textbg) {
  fill: var(--bg);
}
:deep(.vue-flow__edge-text) {
  font-size: var(--text-sm);
  fill: var(--muted);
}
</style>
<style scoped>
.zoom {
  position: absolute;
  right: var(--space-2);
  bottom: var(--space-2);
  z-index: 5;
  display: flex;
  gap: 2px;
  padding: 2px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  box-shadow: var(--shadow-sm);
}
</style>
