<script setup lang="ts">
// Workflows: what a project can run, where each comes from,
// and the files that changed since you accepted them, to review and
// accept. Files change outside Minimill (your editor, git pull), so the
// page looks again when you come back to it.
import { currentProject, pickProject, setCurrentProject, projectName } from '../project'
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { Pencil, Play, Search, Trash2, Workflow } from 'lucide-vue-next'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { applied } from '../chief'
import { setChangeCount, visibleChanges } from '../changes'
import { api, type Change, type Project, type WorkflowDoc, type WorkflowInfo } from '../api'
import ChangeItem from '../components/ChangeItem.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import ImportDialog from '../components/ImportDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SelectBox from '../components/SelectBox.vue'
import WorkflowRows from '../components/WorkflowRows.vue'
import RowActions from '../components/RowActions.vue'
import { toast } from '../toast'
import { pageOf } from '../pages'
import { defaultView, errorsOf, isNew, loadView, saveView, tabItems } from '../workflowList'

const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>([])
const projectsLoaded = ref(false)
const project = ref(String(route.query.project ?? ''))
const workflows = ref<WorkflowInfo[]>([])
const changes = ref<Change[]>([])
const error = ref<string>()
const accepting = ref(false)

const acceptable = computed(() => changes.value.filter((c) => !(c.problems ?? []).some((p) => !p.Warning)))
const view = ref(loadView())
const fallbackTab = view.value.tab
watch(view, (v) => saveView(v), { deep: true })
const activeTab = computed(() => {
  const tab = route.query.tab
  return tab === 'main' || tab === 'children' || tab === 'import' ? tab : fallbackTab
})
function selectTab(tab: string | number) {
  if (tab === 'main' || tab === 'children') view.value.tab = tab
  void router.push({ query: { ...route.query, project: project.value, tab: String(tab),
    source: tab === 'import' ? source.value : undefined, importTab: undefined } })
}

const sources = computed(() => [
  { label: 'Built-in', value: 'builtin' },
  ...projects.value.filter((p) => p.id !== project.value && !p.broken)
    .sort((a, b) => a.name.localeCompare(b.name)).map((p) => ({ label: p.name, value: p.id })),
])
const source = computed({
  get: () => sources.value.find((s) => s.value === route.query.source)?.value ?? 'builtin',
  set: (value) => void router.push({ query: { ...route.query, source: value } }),
})
const catalog = ref<WorkflowInfo[]>([])
const catalogError = ref('')
const listing = ref(false)
const refreshCatalog = ref(0)
const importView = ref(defaultView())
const importTab = computed({
  get: () => route.query.importTab === 'children' ? 'children' : 'main',
  set: (tab: string | number) => void router.push({ query: { ...route.query, importTab: tab === 'children' ? tab : undefined } }),
})
watch([activeTab, project, source, refreshCatalog, projectsLoaded], async ([tab, destination, origin, , ready], _, onCleanup) => {
  catalog.value = []
  catalogError.value = ''
  listing.value = tab === 'import' && !!destination
  if (!listing.value || !ready) return
  let active = true
  onCleanup(() => { active = false })
  try {
    const { data } = await api.previewImport(destination, { source: origin, kind: 'workflow', name: '' })
    if (active) catalog.value = data.workflows ?? []
  } catch (e) {
    if (active) catalogError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (active) listing.value = false
  }
}, { immediate: true })
watch(source, () => { importView.value.pages = { main: 1, children: 1 } })

const listView = computed(() => activeTab.value === 'import' ? importView.value : view.value)
const filtered = computed(() => listView.value.search.trim() !== '')
const empty = computed(() => !workflows.value.some((w) => w.source.origin === 'project'))
const tabs = [
  { key: 'main' as const, title: 'Workflows' },
  { key: 'children' as const, title: 'Child workflows' },
]
function sectionsFor(importing: boolean) {
  const list = importing ? catalog.value : workflows.value
  const state = importing ? importView.value : view.value
  return tabs.map((sec) => {
    const all = tabItems(list, sec.key, isNew, state, importing)
    const { page, items } = pageOf(all, state.pages[sec.key])
    const label = sec.title.toLowerCase()
    return { ...sec, total: all.length, page, items,
      empty: importing ? `No ${label} available to import.` : `No ${label} for this project.` }
  })
}
const sections = computed(() => sectionsFor(false))
const importSections = computed(() => sectionsFor(true))
// A new search starts both lists on their first page.
for (const state of [view, importView]) {
  watch(() => state.value.search, () => (state.value.pages = { main: 1, children: 1 }))
}

function imported(name: string) {
  toast(`Imported ${name}`, 'ok')
  void load()
}

const edit = (w: WorkflowInfo) => router.push({ path: '/workflows/edit', query: { project: project.value, name: w.name } })

// Delete reads the workflow first: the server refuses it if the folder
// changed since.
const deleting = ref<WorkflowDoc>()
const deleteOpen = ref(false)
async function askDelete(w: WorkflowInfo) {
  try {
    deleting.value = (await api.workflow(project.value, w.name)).data
    deleteOpen.value = true
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}
async function doDelete() {
  await api.deleteWorkflow(project.value, deleting.value!)
  await load()
}

async function load() {
  if (!project.value) return
  try {
    const [w, c] = await Promise.all([api.workflows(project.value), api.changes(project.value)])
    workflows.value = w.data
    changes.value = visibleChanges(c.data)
    setChangeCount(project.value, changes.value.length)
    error.value = undefined
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function acceptAll() {
  accepting.value = true
  try {
    for (const c of acceptable.value) await api.accept(project.value, c)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    accepting.value = false
    await load()
  }
}

watch(project, (p) => {
  setCurrentProject(p)
  void router.replace({ query: { ...route.query, project: p || undefined } })
  void load()
})
const onFocus = () => void load()
// A proposal applied from Ask Minimill may change the list.
watch(applied, () => void load())

onMounted(async () => {
  window.addEventListener('focus', onFocus)
  projects.value = (await api.projects()).data
  // The project the link names, else the one you're working on.
  const p = pickProject(project.value, currentProject.value, projects.value)
  projectsLoaded.value = true
  if (p !== project.value) project.value = p
  else void load()
})
onUnmounted(() => window.removeEventListener('focus', onFocus))
</script>

<template>
  <div class="page">
    <PageHeader title="Workflows" :project="project ? projectName(project) : undefined">
      <template #actions>
        <button @click="activeTab === 'import' ? refreshCatalog++ : load()">Refresh</button>
        <RouterLink v-if="project && !empty && activeTab !== 'import'" class="button positive" :to="{ path: '/workflows/new', query: { project } }">New workflow</RouterLink>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <template v-if="changes.length && activeTab !== 'import'">
      <h2 class="you-title">
        Changes waiting for you <span class="count">{{ changes.length }}</span>
      </h2>
      <div class="card you list">
        <ChangeItem v-for="c in changes" :key="`${c.kind}:${c.name}:${c.current}`" class="row" :project="project" :change="c" @accepted="load" />
      </div>
      <div class="all">
        <button class="positive" :disabled="accepting || !acceptable.length" @click="acceptAll">
          Accept all {{ acceptable.length }} without problems
        </button>
      </div>
    </template>

    <TabsRoot :model-value="activeTab" activation-mode="manual" class="tabs-root" @update:model-value="selectTab">
      <TabsList class="tabs" aria-label="Workflows">
        <TabsTrigger v-for="sec in sections" :key="sec.key" :value="sec.key" class="tab">
          {{ sec.title }} <span class="count">{{ sec.total }}</span>
        </TabsTrigger>
        <TabsTrigger :disabled="!project" value="import" class="tab">Import</TabsTrigger>
      </TabsList>
      <EmptyState v-if="empty && activeTab !== 'import'" class="card" :icon="Workflow" text="No workflows for this project.">
        <div v-if="project" class="actions">
          <button @click="selectTab('import')">Import</button>
          <RouterLink class="button positive" :to="{ path: '/workflows/new', query: { project } }">New workflow</RouterLink>
        </div>
      </EmptyState>

      <div v-if="!empty || activeTab === 'import'" class="filters">
        <div v-if="activeTab === 'import'" class="source">
          <span>Source</span>
          <SelectBox v-model="source" :options="sources" aria-label="Source" />
        </div>
        <label class="search">
          <Search :size="14" class="faint" aria-hidden="true" />
          <input v-model="listView.search" type="search" placeholder="Search by name" aria-label="Search workflows by name" />
        </label>
      </div>

      <TabsContent v-for="sec in sections" :key="sec.key" :value="sec.key">
        <WorkflowRows v-if="!empty" :page="sec.page" :total="sec.total" :items="sec.items" :empty="sec.empty" :filtered="filtered" :scope="project" editable
          @update:page="(p) => (view.pages[sec.key] = p)" @edit="edit">
          <template #default="{ workflow: w }">
            <RowActions
              :label="w.name"
              :items="[
                { label: 'Edit', icon: Pencil, onSelect: () => edit(w) },
                {
                  label: 'Delete',
                  icon: Trash2,
                  danger: true,
                  onSelect: () => askDelete(w),
                },
              ]"
            >
              <RouterLink
                v-if="w.startable && !isNew(w) && !errorsOf(w).length"
                class="button"
                :to="{ path: '/start', query: { project, workflow: w.name } }"
                :aria-label="`Start ${w.name}`"
              >
                <Play :size="14" aria-hidden="true" /> Start
              </RouterLink>
            </RowActions>
          </template>
        </WorkflowRows>
      </TabsContent>
      <TabsContent value="import">
        <p v-if="listing" role="status">Loading…</p>
        <p v-else-if="catalogError" class="banner bad" role="alert">{{ catalogError }}</p>
        <TabsRoot v-else v-model="importTab" activation-mode="manual">
          <TabsList class="tabs" aria-label="Workflows to import">
            <TabsTrigger v-for="sec in importSections" :key="sec.key" :value="sec.key" class="tab">
              {{ sec.title }} <span class="count">{{ sec.total }}</span>
            </TabsTrigger>
          </TabsList>
          <TabsContent v-for="sec in importSections" :key="sec.key" :value="sec.key">
            <WorkflowRows :page="sec.page" :total="sec.total" :items="sec.items" :empty="sec.empty" :filtered="filtered" :scope="`import/${source}`"
              @update:page="(p) => (importView.pages[sec.key] = p)">
              <template #default="{ workflow: w }">
                <ImportDialog :key="project" :project="project" kind="workflow" :workflow-name="w.name" :workflow-source="source" @imported="imported" />
              </template>
            </WorkflowRows>
          </TabsContent>
        </TabsRoot>
      </TabsContent>
    </TabsRoot>

    <ConfirmDialog
      v-model:open="deleteOpen"
      :title="`Delete workflow ${deleting?.name}?`"
      confirm-label="Delete"
      cancel-label="Keep it"
      danger
      :action="doDelete"
    >
      <p>Its folder goes: <span class="mono">{{ deleting?.source.path }}</span>. Past runs keep their own copy.</p>
      <p v-if="deleting?.used_by?.length">
        It can't be deleted while other workflows use it: {{ deleting.used_by.join(', ') }}.
      </p>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.actions {
  display: flex;
  gap: var(--space-2);
}
.tabs-root {
  margin-top: var(--space-4);
}
.tabs {
  margin-bottom: var(--space-4);
}
.filters {
  margin-bottom: var(--space-4);
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.source,
.search {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.search {
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  padding: 0 var(--space-2);
  background: var(--surface);
  flex: 0 1 280px;
}
.search input {
  border: none;
  box-shadow: none;
  padding: var(--space-2) 0;
  flex: 1;
  min-width: 0;
  outline: none;
}
.search:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-ring);
}
.you-title {
  color: var(--you-strong);
}
.all {
  margin-top: var(--space-3);
  display: flex;
  justify-content: flex-end;
}
</style>
