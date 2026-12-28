<script setup lang="ts">
// A change the chief of staff proposes: what it
// does, its diff, and for a workflow its diagram, with Apply, Open in
// editor and Discard. Nothing changes until you apply it; a workflow
// proposal can be undone after. In the workflow editor its diagram shows
// on the editor's, instead of in the card.
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, type Proposal, type WorkflowDef } from '../api'
import { kindLabel } from '../chief'
import DiffView from './DiffView.vue'
import WorkflowDiagram from './WorkflowDiagram.vue'

const props = defineProps<{
  id: string
  project: string
  proposal: Proposal
  /** An apply, undo or discard is under way. */
  busy?: boolean
  inEditor?: boolean
  /** It's the one on the editor's diagram. */
  previewing?: boolean
}>()
const emit = defineEmits<{ apply: []; undo: []; discard: []; open: []; preview: [] }>()

const tab = ref('diff')
const workflows = ref<Record<string, WorkflowDef>>()
const diagramError = ref<string>()

const open = computed(() => props.proposal.status === 'open')
const statusLabel = computed(() => ({ open: '', applied: 'Applied', discarded: 'Discarded', undone: 'Undone' })[props.proposal.status])
const undoable = computed(() => props.proposal.status === 'applied' && (!!props.proposal.applied?.length || props.proposal.kind === 'trigger'))
const errorText = computed(() => {
  const e = props.proposal.error
  return !e || e.startsWith('Not undone') ? e : `Not applied: ${e}`
})
const ownDiagram = computed(() => props.proposal.kind === 'workflow' && !props.inEditor)
const editorLabel = computed(() => (props.proposal.kind === 'settings' ? 'Open settings' : 'Open in editor'))

// The diagram is drawn from the proposed folder, parsed by the same check
// as the editor's, the first time you look at it.
watch(tab, async (t) => {
  const p = props.proposal
  if (t !== 'diagram' || workflows.value || !(p.changes?.length || p.workflow)) return
  try {
    const res = p.changes?.length
      ? await api.checkWorkflowChanges(props.project, p.name, p.changes)
      : await api.checkWorkflow(props.project, p.name, p.workflow!)
    workflows.value = res.data.workflows
    if (!res.data.workflows[props.proposal.name]) diagramError.value = "It doesn't parse any more: the workflows it uses changed."
  } catch (e) {
    diagramError.value = e instanceof Error ? e.message : String(e)
  }
})
</script>

<template>
  <div class="card proposal" :class="[proposal.status, { previewing }]">
    <header>
      <span class="kind">{{ kindLabel[proposal.kind] }}</span>
      <span class="name mono">{{ proposal.name }}</span>
      <span v-if="statusLabel" class="status" :class="proposal.status">{{ statusLabel }}</span>
    </header>
    <p class="summary">{{ proposal.summary }}</p>

    <ul v-if="proposal.import_items?.length">
      <li v-for="item in proposal.import_items" :key="`${item.kind}:${item.name}`">
        {{ item.target }} ({{ item.kind }})
        <span v-if="item.reuse">· Already in this project</span>
        <span v-else-if="item.target !== item.name">· Renamed from {{ item.name }}</span>
      </li>
    </ul>

    <TabsRoot v-if="proposal.diff || ownDiagram" v-model="tab">
      <TabsList class="tabs" aria-label="Proposal">
        <TabsTrigger value="diff" class="tab">{{ proposal.kind === 'import' ? 'Source files' : 'Changes' }}</TabsTrigger>
        <TabsTrigger v-if="ownDiagram" value="diagram" class="tab">Diagram</TabsTrigger>
      </TabsList>
      <TabsContent value="diff" class="pane">
        <DiffView :patch="proposal.diff" :file-list="false" />
      </TabsContent>
      <TabsContent v-if="ownDiagram" value="diagram" class="pane">
        <p v-if="diagramError" class="error">{{ diagramError }}</p>
        <div v-else-if="workflows?.[proposal.name]" class="diagram-box">
          <WorkflowDiagram :flow-id="`proposal-${id}`" :root="proposal.name" :workflows="workflows" />
        </div>
        <p v-else class="faint">Drawing…</p>
      </TabsContent>
    </TabsRoot>

    <p v-if="errorText" class="error apply-error">{{ errorText }}</p>
    <footer v-if="open">
      <button class="positive" :disabled="busy" @click="emit('apply')">Apply and save</button>
      <template v-if="inEditor">
        <button v-if="proposal.kind === 'workflow'" :disabled="busy || previewing" @click="emit('preview')">
          {{ previewing ? 'On the diagram' : 'Show on diagram' }}
        </button>
      </template>
      <button v-else-if="proposal.kind !== 'trigger' && proposal.kind !== 'import'" :disabled="busy" @click="emit('open')">{{ editorLabel }}</button>
      <button class="discard negative" :disabled="busy" @click="emit('discard')">Discard</button>
    </footer>
    <footer v-else-if="undoable">
      <button :disabled="busy" @click="emit('undo')">Undo</button>
    </footer>
  </div>
</template>

<style scoped>
.proposal {
  padding: var(--space-3) var(--space-3);
  border-color: var(--you-border);
}
.proposal.applied {
  border-color: var(--ok-border);
}
.proposal.previewing {
  box-shadow: 0 0 0 2px var(--you-border);
}
.proposal.discarded,
.proposal.undone {
  opacity: 0.7;
  border-color: var(--border);
}
header {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
}
.kind {
  font-size: var(--text-xs);
  font-weight: 600;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  color: var(--you);
}
.name {
  font-weight: 600;
}
.status {
  margin-left: auto;
  font-size: var(--text-sm);
  font-weight: 500;
}
.status.applied {
  color: var(--ok);
}
.status.discarded,
.status.undone {
  color: var(--muted);
}
.summary {
  margin: var(--space-2) 0 var(--space-2);
}
.tabs {
  margin-bottom: var(--space-2);
}
.pane {
  max-height: 320px;
  overflow: auto;
}
.diagram-box {
  height: 300px;
}
.apply-error {
  margin: var(--space-2) 0 0;
  font-size: var(--text-base);
}
footer {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-3);
}
.discard {
  margin-left: auto;
}
</style>
