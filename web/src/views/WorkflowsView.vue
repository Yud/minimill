<script setup lang="ts">
// Workflows: what a project can run, where each comes from,
// and the files that changed since you accepted them, to review and
// accept. Files change outside Minimill (your editor, git pull), so the
// page looks again when you come back to it.
import { currentProject, knownProjects, pickProject, setCurrentProject, projectName, startProject } from '../project'
import { useKept } from '../kept'
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { Copy, Pencil, Play, Search, Trash2, Workflow } from 'lucide-vue-next'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { applied } from '../chief'
import { setChangeCount, visibleChanges } from '../changes'
import { api, type Change, type Project, type WorkflowInfo } from '../api'
import ChangeItem from '../components/ChangeItem.vue'
import DeleteWorkflowDialog from '../components/DeleteWorkflowDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import ImportWorkflowsDialog from '../components/ImportWorkflowsDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import WorkflowRows from '../components/WorkflowRows.vue'
import RowActions from '../components/RowActions.vue'
import { toast } from '../toast'
import { pageOf } from '../pages'
import { errorsOf, isNew, loadView, saveView, tabItems, tabs, type Tab } from '../workflowList'

const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>(knownProjects.value)
const projectsLoaded = ref(projects.value.length > 0)
const project = ref(startProject(route.query.project))
const workflows = useKept<WorkflowInfo[]>('workflows', [], () => project.value)
const changes = useKept<Change[]>('changes', [], () => project.value)
/** The project's workflows are known: before that, the page doesn't say there are none. */
const loaded = useKept('workflows.loaded', false, () => project.value)
const error = ref<string>()
const accepting = ref(false)

const acceptable = computed(() => changes.value.filter((c) => !(c.problems ?? []).some((p) => !p.Warning)))
const view = ref(loadView())
const fallbackTab = view.value.tab
watch(view, (v) => saveView(v), { deep: true })
const activeTab = computed(() => {
  const tab = route.query.tab
  return tab === 'main' || tab === 'children' ? tab : fallbackTab
})
function selectTab(tab: string | number) {
  if (tab !== 'main' && tab !== 'children') return
  view.value.tab = tab
  void router.push({ query: { ...route.query, project: project.value, tab } })
}

const filtered = computed(() => view.value.search.trim() !== '')
const empty = computed(() => (loaded.value || (projectsLoaded.value && !project.value)) && !workflows.value.some((w) => w.source.origin === 'project'))
const sections = computed(() => tabs.map((sec) => {
  const all = tabItems(workflows.value, sec.key, isNew, view.value)
  return { ...sec, total: all.length, ...pageOf(all, view.value.pages[sec.key]), empty: `No ${sec.title.toLowerCase()} for this project.` }
}))
// A new search starts both lists on their first page.
watch(() => view.value.search, () => (view.value.pages = { main: 1, children: 1 }))

const importing = ref(false)
function imported(name: string, tab: Tab) {
  toast(`Imported ${name}`, 'ok')
  // Show it, whatever you searched for before.
  view.value.search = ''
  selectTab(tab)
  void load()
}

const edit = (w: WorkflowInfo) => router.push({ path: '/workflows/edit', query: { project: project.value, name: w.name } })

const duplicate = (w: WorkflowInfo) => router.push({ path: '/workflows/new', query: { project: project.value, from: w.name } })

const deleteDialog = ref<InstanceType<typeof DeleteWorkflowDialog>>()
async function askDelete(w: WorkflowInfo) {
  try {
    await deleteDialog.value!.ask(w.name)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function load() {
  const p = project.value
  if (!p) return
  try {
    const [w, c] = await Promise.all([api.workflows(p), api.changes(p)])
    if (p !== project.value) return
    workflows.value = w.data
    loaded.value = true
    changes.value = visibleChanges(c.data)
    setChangeCount(p, changes.value.length)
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

function opened(p: string) {
  setCurrentProject(p)
  if (route.query.project !== (p || undefined)) void router.replace({ query: { ...route.query, project: p || undefined } })
}
watch(project, (p) => {
  opened(p)
  void load()
})
const onFocus = () => void load()
// A proposal applied from Ask Minimill may change the list.
watch(applied, () => void load())

onMounted(async () => {
  window.addEventListener('focus', onFocus)
  if (project.value) void load()
  projects.value = (await api.projects()).data
  // The project the link names, else the one you're working on.
  const p = pickProject(project.value, currentProject.value, projects.value)
  projectsLoaded.value = true
  if (p !== project.value) project.value = p
  else opened(p)
})
onUnmounted(() => window.removeEventListener('focus', onFocus))
</script>

<template>
  <div class="page">
    <PageHeader title="Workflows" :project="project ? projectName(project) : undefined">
      <template #actions>
        <template v-if="project && !empty">
          <button class="positive" @click="importing = true">Import workflow</button>
          <RouterLink class="button positive" :to="{ path: '/workflows/new', query: { project } }">New workflow</RouterLink>
        </template>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <template v-if="changes.length">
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
          {{ sec.title }} <span v-if="loaded" class="count">{{ sec.total }}</span>
        </TabsTrigger>
      </TabsList>
      <EmptyState v-if="empty" class="card" :icon="Workflow" text="No workflows for this project.">
        <div v-if="project" class="actions">
          <button class="positive" @click="importing = true">Import workflow</button>
          <RouterLink class="button positive" :to="{ path: '/workflows/new', query: { project } }">New workflow</RouterLink>
        </div>
      </EmptyState>

      <div v-if="!empty" class="filters">
        <label class="search">
          <Search :size="14" class="faint" aria-hidden="true" />
          <input v-model="view.search" type="search" placeholder="Search by name" aria-label="Search workflows by name" />
        </label>
      </div>

      <TabsContent v-for="sec in sections" :key="sec.key" :value="sec.key">
        <p v-if="sec.key === 'children'" class="faint">Child workflows run only as a step of another workflow.</p>
        <WorkflowRows v-if="loaded && !empty" :page="sec.page" :total="sec.total" :items="sec.items" :empty="sec.empty" :filtered="filtered" :scope="project" :show-runs="sec.key === 'main'" :show-users="sec.key === 'children'"
          @update:page="(p) => (view.pages[sec.key] = p)">
          <template #default="{ workflow: w }">
            <RowActions inline
              :label="w.name"
              :items="[
                { label: 'Edit', icon: Pencil, look: 'you', onSelect: () => edit(w) },
                { label: 'Duplicate', icon: Copy, onSelect: () => duplicate(w) },
                ...(w.startable && !isNew(w) && !errorsOf(w).length
                  ? [{ label: 'Start', icon: Play, look: 'tint tint-ok', to: { path: '/start', query: { project, workflow: w.name } } }]
                  : []),
                {
                  label: 'Delete',
                  icon: Trash2,
                  danger: true,
                  onSelect: () => askDelete(w),
                },
              ]"
            />
          </template>
        </WorkflowRows>
      </TabsContent>
    </TabsRoot>

    <ImportWorkflowsDialog v-model:open="importing" :project="project" :projects="projects" :ready="projectsLoaded" @imported="imported" />
    <DeleteWorkflowDialog ref="deleteDialog" :project="project" @deleted="load" />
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
