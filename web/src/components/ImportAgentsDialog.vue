<script setup lang="ts">
// The agents you can import, in a large dialog over the project's own
// list. Importing one closes it.
import { toRef } from 'vue'
import type { Project } from '../api'
import { useImportCatalog } from '../importCatalog'
import ImportConfirmation from './ImportConfirmation.vue'
import ImportDialog from './ImportDialog.vue'
import ProblemList from './ProblemList.vue'

const props = defineProps<{ project: string; projects: Project[]; ready: boolean }>()
const emit = defineEmits<{ imported: [name: string] }>()
const open = defineModel<boolean>('open', { required: true })

const { sources, source, catalog, catalogError, listing } = useImportCatalog(
  'agent', toRef(props, 'project'), toRef(props, 'projects'), toRef(props, 'ready'), open)

function imported(name: string) {
  open.value = false
  emit('imported', name)
}
</script>

<template>
  <ImportDialog v-model:open="open" v-model:source="source" title="Import agent" description="Choose an agent to copy into this project."
    :sources="sources" :listing="listing" :error="catalogError">
    <p v-if="!catalog?.agents?.length">No agents available to import.</p>
    <div v-else :key="source" class="card list import-list">
      <div v-for="a in catalog.agents" :key="a.name" class="row agent">
        <div class="main">
          <span class="name">{{ a.name }}</span>
          <p v-if="a.description">{{ a.description }}</p>
          <p v-if="a.model">Model: <span class="mono">{{ a.model }}</span></p>
          <ProblemList :problems="(a.problems ?? []).map((p) => p.Field ? `${p.Field}: ${p.Message}` : p.Message)" />
        </div>
        <ImportConfirmation :project="project" kind="agent" :name="a.name" :source="source" @imported="imported" />
      </div>
    </div>
  </ImportDialog>
</template>

<style scoped>
.agent {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
}
.main {
  flex: 1;
  min-width: 0;
}
.main p {
  margin: var(--space-1) 0 0;
}
.name {
  font-weight: 500;
}
</style>
