<script setup lang="ts">
// The workflow editor's Child workflows tab: the workflows this one runs as
// steps, and when it runs each. Each opens in its own editor in a new tab,
// so following one doesn't leave this editor's unsaved changes.
import { ExternalLink } from 'lucide-vue-next'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import type { WorkflowDef } from '../api'
import { childWorkflows, type ChildCall } from '../childWorkflows'
import { filterWords } from '../triggers'

const props = defineProps<{
  project: string
  /** The workflow as last parsed, and the children it uses. */
  def?: WorkflowDef
  workflows: Record<string, WorkflowDef>
}>()

const router = useRouter()
const href = (name: string) => router.resolve({ path: '/workflows/edit', query: { project: props.project, name } }).href
const children = computed(() => childWorkflows(props.def))

function when(c: ChildCall): string {
  switch (c.kind) {
    case 'step':
      return c.after ? `After step ${c.after}` : 'As the first step'
    case 'case':
      return c.when ? `When branch ${c.branch} matches ${c.when}` : `When branch ${c.branch} matches none of its other cases`
    case 'route':
      return c.every ? `Every ${c.every}, while step ${c.step} waits` : `On each ${c.event} event, while step ${c.step} waits`
  }
}
</script>

<template>
  <div class="pane-body">
    <p v-if="!def" class="card pad faint">The child workflows show once workflow.yaml parses.</p>
    <p v-else-if="!children.length" class="card pad faint">It runs no child workflows. A <span class="mono">uses</span> or <span class="mono">route</span> step would run one.</p>
    <div v-else class="card list">
      <div v-for="c in children" :key="c.workflow" class="row child">
        <div class="what">
          <a class="name mono" :href="href(c.workflow)" target="_blank" rel="noopener">{{ c.workflow }}<ExternalLink :size="12" class="ext" aria-hidden="true" /></a>
          <p v-if="workflows[c.workflow]?.description" class="faint desc">{{ workflows[c.workflow]!.description }}</p>
          <dl v-for="(call, i) in c.calls" :key="i">
            <dt>Called by step</dt>
            <dd class="mono">{{ call.step }}</dd>
            <dt>When</dt>
            <dd>{{ when(call) }}</dd>
            <template v-if="call.if">
              <dt>If</dt>
              <dd class="mono">{{ filterWords(call.if) }}</dd>
            </template>
            <template v-if="call.repeatUntil">
              <dt>Repeats until</dt>
              <dd class="mono">{{ call.repeatUntil }}</dd>
            </template>
            <template v-if="call.doneWhen?.length">
              <dt>Waits until</dt>
              <dd>a child ends with {{ call.doneWhen.join(' or ') }}</dd>
            </template>
          </dl>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.pane-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  overflow: auto;
}
.pad {
  margin: 0;
  padding: var(--space-3) var(--space-4);
}
.child {
  padding: var(--space-3) var(--space-4);
}
.name {
  font-weight: 600;
  font-size: var(--text-base);
}
.desc {
  margin: var(--space-1) 0 0;
  font-size: var(--text-base);
}
dl {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: var(--space-2) 0 0;
  font-size: var(--text-base);
}
dl + dl {
  padding-top: var(--space-2);
  border-top: 1px solid var(--border);
}
dt {
  color: var(--muted);
}
dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.ext {
  margin-left: var(--space-1);
  vertical-align: -1px;
}
</style>
