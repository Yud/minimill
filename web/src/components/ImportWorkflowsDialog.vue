<script setup lang="ts">
// The workflows you can import, from Minimill or another project, in a
// large dialog over the project's own list. Importing one closes it.
import { Search } from 'lucide-vue-next'
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { computed, ref, toRef, watch } from 'vue'
import type { Project, WorkflowInfo } from '../api'
import { useImportCatalog } from '../importCatalog'
import { pageOf } from '../pages'
import { defaultView, isNew, tabItems, tabs, type Tab } from '../workflowList'
import ImportConfirmation from './ImportConfirmation.vue'
import ImportDialog from './ImportDialog.vue'
import WorkflowRows from './WorkflowRows.vue'

const props = defineProps<{ project: string; projects: Project[]; ready: boolean }>()
const emit = defineEmits<{ imported: [name: string, tab: Tab] }>()
const open = defineModel<boolean>('open', { required: true })

const { sources, source, catalog, catalogError, listing } = useImportCatalog(
  'workflow', toRef(props, 'project'), toRef(props, 'projects'), toRef(props, 'ready'), open)

const view = ref(defaultView())
watch(open, (isOpen) => isOpen && (view.value = defaultView()))
watch([source, () => view.value.search], () => (view.value.pages = { main: 1, children: 1 }))
const sections = computed(() => tabs.map((sec) => {
  const all = tabItems(catalog.value?.workflows ?? [], sec.key, isNew, view.value, true)
  return { ...sec, total: all.length, ...pageOf(all, view.value.pages[sec.key]), empty: `No ${sec.title.toLowerCase()} available to import.` }
}))

function imported(name: string, w: WorkflowInfo) {
  open.value = false
  emit('imported', name, w.startable ? 'main' : 'children')
}
</script>

<template>
  <ImportDialog v-model:open="open" v-model:source="source" title="Import workflow" description="Choose a workflow to copy into this project."
    :sources="sources" :listing="listing" :error="catalogError">
    <template #filters>
      <label class="search">
        <Search :size="14" class="faint" aria-hidden="true" />
        <input v-model="view.search" type="search" placeholder="Search by name" aria-label="Search workflows to import by name" />
      </label>
    </template>
    <TabsRoot v-model="view.tab" activation-mode="manual">
      <TabsList class="tabs" aria-label="Workflows to import">
        <TabsTrigger v-for="sec in sections" :key="sec.key" :value="sec.key" class="tab">
          {{ sec.title }} <span class="count">{{ sec.total }}</span>
        </TabsTrigger>
      </TabsList>
      <TabsContent v-for="sec in sections" :key="sec.key" :value="sec.key">
        <WorkflowRows :page="sec.page" :total="sec.total" :items="sec.items" :empty="sec.empty" :filtered="!!view.search.trim()" :scope="`import/${source}`"
          @update:page="(p) => (view.pages[sec.key] = p)">
          <template #default="{ workflow: w }">
            <ImportConfirmation :project="project" kind="workflow" :name="w.name" :source="source" @imported="(name) => imported(name, w)" />
          </template>
        </WorkflowRows>
      </TabsContent>
    </TabsRoot>
  </ImportDialog>
</template>

<style scoped>
.tabs {
  margin-bottom: var(--space-4);
}
</style>
