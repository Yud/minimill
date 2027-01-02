<script setup lang="ts">
// The workflows you can import, from Minimill or another project, in a
// large dialog over the project's own list. Importing one closes it.
import { Search } from 'lucide-vue-next'
import {
  DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal,
  DialogRoot, DialogTitle, TabsContent, TabsList, TabsRoot, TabsTrigger, VisuallyHidden,
} from 'reka-ui'
import { computed, ref, toRef, watch } from 'vue'
import type { Project, WorkflowInfo } from '../api'
import { useImportCatalog } from '../importCatalog'
import { pageOf } from '../pages'
import { defaultView, isNew, tabItems, tabs, type Tab } from '../workflowList'
import ImportConfirmation from './ImportConfirmation.vue'
import ImportSource from './ImportSource.vue'
import WorkflowRows from './WorkflowRows.vue'

const props = defineProps<{ project: string; projects: Project[]; ready: boolean }>()
const emit = defineEmits<{ imported: [name: string, tab: Tab] }>()
const open = defineModel<boolean>('open', { required: true })

const picked = ref('builtin')
const { sources, source, catalog, catalogError, listing } = useImportCatalog(
  'workflow', toRef(props, 'project'), toRef(props, 'projects'), toRef(props, 'ready'), computed(() => (open.value ? 'import' : '')), picked)

const view = ref(defaultView())
watch(open, (isOpen) => {
  if (!isOpen) return
  picked.value = 'builtin'
  view.value = defaultView()
})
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
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog browser">
        <DialogTitle class="title">Import workflow</DialogTitle>
        <VisuallyHidden><DialogDescription>Choose a workflow to copy into this project.</DialogDescription></VisuallyHidden>
        <div class="filters">
          <ImportSource v-model="source" :options="sources" />
          <label class="search">
            <Search :size="14" class="faint" aria-hidden="true" />
            <input v-model="view.search" type="search" placeholder="Search by name" aria-label="Search workflows to import by name" />
          </label>
        </div>
        <div class="results">
          <p v-if="listing" role="status">Loading…</p>
          <p v-else-if="catalogError" class="banner bad" role="alert">{{ catalogError }}</p>
          <TabsRoot v-else v-model="view.tab" activation-mode="manual">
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
        </div>
        <div class="actions">
          <DialogClose as-child><button>Cancel</button></DialogClose>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
/* One size, so it doesn't jump between tabs and searches. */
.browser {
  box-sizing: border-box;
  top: var(--space-8);
  width: min(960px, calc(100vw - 32px));
  height: calc(100dvh - var(--space-8) * 2);
  display: flex;
  flex-direction: column;
}
.filters {
  margin: var(--space-2) 0 var(--space-4);
}
.results {
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.tabs {
  margin-bottom: var(--space-4);
}
</style>
