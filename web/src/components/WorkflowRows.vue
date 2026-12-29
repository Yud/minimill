<script setup lang="ts">
import { Search, Workflow } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import type { WorkflowInfo } from '../api'
import EmptyState from './EmptyState.vue'
import Pager from './Pager.vue'
import ProblemList from './ProblemList.vue'
import WarningList from './WarningList.vue'
import { errorsOf, isNew } from '../workflowList'

defineProps<{
  page: number
  total: number
  items: WorkflowInfo[]
  empty: string
  filtered: boolean
  editable?: boolean
  showRuns?: boolean
  showUsers?: boolean
  scope: string
}>()
const emit = defineEmits<{ 'update:page': [page: number]; edit: [workflow: WorkflowInfo] }>()
const warningsOf = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => p.Warning)
</script>

<template>
  <Pager :page="page" :total="total" @update:page="(p) => emit('update:page', p)">
    <div class="card list">
      <EmptyState v-if="!total" :icon="filtered ? Search : Workflow" :text="filtered ? 'Nothing matches the search' : empty" />
      <div v-if="showRuns && total" class="row wf runs-header">
        <span>Workflow</span>
        <span class="runs">Runs</span>
      </div>
      <div v-for="w in items" :key="w.name" class="row wf" :class="{ 'row-link': editable, 'with-runs': showRuns }" @click="emit('edit', w)">
        <div class="main">
          <div class="title">
            <span class="name">{{ w.name }}</span>
            <span v-if="isNew(w)" class="changed">new: accept it to use it</span>
            <span v-else-if="w.changes?.length" class="changed" title="files it uses that changed since you accepted them">
              uses {{ w.changes.length }} changed file{{ w.changes.length > 1 ? 's' : '' }}
            </span>
          </div>
          <p v-if="w.description" class="desc">{{ w.description }}</p>
          <ProblemList :problems="errorsOf(w).map((p) => (p.Field ? `${p.Field}: ${p.Message}` : p.Message))" />
          <WarningList :scope="`${scope}/${w.name}`" :warnings="warningsOf(w)" />
          <p class="faint mono path">{{ w.source.path }}</p>
          <CollapsibleRoot v-if="showUsers" class="used-by faint" @click.stop>
            <CollapsibleTrigger v-if="w.used_by?.length" class="quiet used-by-trigger">
              <span class="chev" aria-hidden="true">▸</span>
              Used by {{ w.used_by.length }} workflow{{ w.used_by.length !== 1 ? 's' : '' }}
            </CollapsibleTrigger>
            <p v-else>Used by 0 workflows</p>
            <CollapsibleContent>
              <ul>
                <li v-for="name in w.used_by" :key="name">
                  <RouterLink :to="{ path: '/workflows/edit', query: { project: scope, name } }">{{ name }}</RouterLink>
                </li>
              </ul>
            </CollapsibleContent>
          </CollapsibleRoot>
        </div>
        <RouterLink v-if="showRuns" class="runs" :to="{ path: '/runs', query: { project: scope, workflow: w.name } }" :aria-label="`View ${w.runs ?? 0} runs for ${w.name}`" @click.stop>{{ w.runs ?? 0 }}</RouterLink>
        <slot :workflow="w" />
      </div>
    </div>
  </Pager>
</template>

<style scoped>
.wf {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
}
.with-runs,
.runs-header {
  display: grid;
  grid-template-columns: minmax(0, 1fr) calc(2 * var(--control)) calc(3 * var(--control) + 2 * var(--space-2));
}
.runs-header {
  padding-block: var(--space-2);
  background: var(--surface-2);
  color: var(--muted);
  font-size: var(--text-xs);
}
.runs {
  text-align: right;
  font-variant-numeric: tabular-nums;
}
.with-runs :deep(.row-actions) {
  justify-self: end;
}
.used-by p,
.used-by ul {
  margin: var(--space-1) 0 0;
}
.used-by ul {
  padding-left: var(--space-4);
}
.used-by-trigger {
  height: auto;
  padding: 0;
  color: inherit;
  font-weight: 400;
}
.chev {
  font-size: var(--text-xs);
}
.used-by-trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.main {
  flex: 1;
  min-width: 0;
}
.title {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.name {
  font-weight: 500;
}
.changed {
  font-size: var(--text-sm);
  color: var(--you);
}
.desc {
  margin: var(--space-1) 0 0;
}
.path {
  margin: var(--space-1) 0 0;
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
}
</style>
