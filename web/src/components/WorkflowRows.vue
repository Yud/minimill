<script setup lang="ts">
import { Search, Workflow } from 'lucide-vue-next'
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
  scope: string
}>()
const emit = defineEmits<{ 'update:page': [page: number]; edit: [workflow: WorkflowInfo] }>()
const warningsOf = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => p.Warning)
</script>

<template>
  <Pager :page="page" :total="total" @update:page="(p) => emit('update:page', p)">
    <div class="card list">
      <EmptyState v-if="!total" :icon="filtered ? Search : Workflow" :text="filtered ? 'Nothing matches the search' : empty" />
      <div v-for="w in items" :key="w.name" class="row wf" :class="{ 'row-link': editable }" @click="emit('edit', w)">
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
        </div>
        <slot :workflow="w" />
      </div>
    </div>
  </Pager>
</template>

<style scoped>
.wf {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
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
