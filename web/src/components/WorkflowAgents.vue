<script setup lang="ts">
// The workflow editor's Agents tab: the agents this workflow's steps run.
// Each opens on the agents page in a new tab, so following one doesn't
// leave this editor's unsaved changes.
import { ExternalLink } from 'lucide-vue-next'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import type { WorkflowDef } from '../api'
import { workflowAgents } from '../workflowAgents'

const props = defineProps<{
  project: string
  /** The workflow as last parsed. */
  def?: WorkflowDef
}>()

const router = useRouter()
const href = (name: string) => router.resolve({ path: '/agents/edit', query: { project: props.project, name } }).href
const agents = computed(() => workflowAgents(props.def))
</script>

<template>
  <div class="pane-body">
    <p v-if="!def" class="card pad faint">The agents show once workflow.yaml parses.</p>
    <p v-else-if="!agents.length" class="card pad faint">It runs no agents. An <span class="mono">agent</span> step would run one.</p>
    <div v-else class="card list">
      <div v-for="a in agents" :key="a.agent" class="row agent">
        <div class="what">
          <a class="name mono" :href="href(a.agent)" target="_blank" rel="noopener">{{ a.agent }}<ExternalLink :size="12" class="ext" aria-hidden="true" /></a>
          <dl v-for="(call, i) in a.calls" :key="i">
            <dt>Called by step</dt>
            <dd class="mono">{{ call.step }}</dd>
            <template v-if="call.prompt">
              <dt>Prompt</dt>
              <dd class="mono">{{ call.prompt }}</dd>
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
.agent {
  padding: var(--space-3) var(--space-4);
}
.name {
  font-weight: 600;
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
