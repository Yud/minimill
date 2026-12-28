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
import { setChangeCount } from '../changes'
import { api, type Change, type Project, type WorkflowDoc, type WorkflowInfo } from '../api'
import ChangeItem from '../components/ChangeItem.vue'
import CheckBox from '../components/CheckBox.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import ImportDialog from '../components/ImportDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import Pager from '../components/Pager.vue'
import RowActions from '../components/RowActions.vue'
import WarningList from '../components/WarningList.vue'
import { pageOf } from '../pages'
import { loadView, saveView, tabItems } from '../workflowList'

const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>([])
const project = ref(String(route.query.project ?? ''))
const workflows = ref<WorkflowInfo[]>([])
const changes = ref<Change[]>([])
const error = ref<string>()
const accepting = ref(false)

const acceptable = computed(() => changes.value.filter((c) => !(c.problems ?? []).some((p) => !p.Warning)))
const origin = { builtin: 'built in', project: 'this project', shared: 'yours (~/.minimill)' } as const
const errorsOf = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => !p.Warning)
const warningsOf = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => p.Warning)
// A workflow never accepted isn't loaded yet: it's only its change.
const isNew = (w: WorkflowInfo) => (w.changes ?? []).some((c) => c.kind === 'workflow' && c.name === w.name && c.state === 'new')
// Workflows you start, and child workflows, which only run as a step of
// another (they have no workspace of their own), each its own tab, so a
// long list of either doesn't bury the other. The tab, search and filters
// are remembered when you come back.
const view = ref(loadView())
watch(view, (v) => saveView(v), { deep: true })
const filtered = computed(() => view.value.search.trim() !== '' || !view.value.builtin || !view.value.project)
const sections = computed(() =>
  [
    { key: 'main' as const, title: 'Workflows', note: '', empty: 'No workflows for this project.' },
    {
      key: 'children' as const,
      title: 'Child workflows',
      note: '',
      empty: 'No child workflows for this project.',
    },
  ].map((sec) => {
    const all = tabItems(workflows.value, sec.key, isNew, view.value)
    const { page, items } = pageOf(all, view.value.pages[sec.key])
    return { ...sec, total: all.length, page, items }
  }),
)
// A new search or filter starts each tab from its first page.
watch(
  () => [view.value.search, view.value.builtin, view.value.project],
  () => (view.value.pages = { main: 1, children: 1 }),
)

const edit = (w: WorkflowInfo) => router.push({ path: '/workflows/edit', query: { project: project.value, name: w.name } })

const filters = [
  { key: 'builtin', label: 'Show built in' },
  { key: 'project', label: 'Show this project' },
] as const

// Delete reads the workflow first: the server refuses it if the folder
// changed since, and the dialog says what takes over.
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
    changes.value = c.data
    setChangeCount(project.value, c.data.length)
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
  void router.replace({ query: p ? { project: p } : {} })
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
  if (p !== project.value) project.value = p
  else void load()
})
onUnmounted(() => window.removeEventListener('focus', onFocus))
</script>

<template>
  <div class="page">
    <PageHeader title="Workflows" :project="project ? projectName(project) : undefined">
      <template #actions>
        <ImportDialog v-if="project" :key="project" :project="project" :projects="projects" kind="workflow" @imported="load" />
        <button @click="load">Refresh</button>
        <RouterLink v-if="project" class="button positive" :to="{ path: '/workflows/new', query: { project } }">New workflow</RouterLink>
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

    <div class="filters">
      <label class="search">
        <Search :size="14" class="faint" aria-hidden="true" />
        <input v-model="view.search" type="search" placeholder="Search by name" aria-label="Search workflows by name" />
      </label>
      <CheckBox v-for="f in filters" :key="f.key" v-model="view[f.key]" class="check">{{ f.label }}</CheckBox>
    </div>

    <TabsRoot v-model="view.tab" class="tabs-root">
      <TabsList class="tabs" aria-label="Workflows">
        <TabsTrigger v-for="sec in sections" :key="sec.key" :value="sec.key" class="tab">
          {{ sec.title }} <span class="count">{{ sec.total }}</span>
        </TabsTrigger>
      </TabsList>
      <TabsContent v-for="sec in sections" :key="sec.key" :value="sec.key">
        <Pager :page="sec.page" :total="sec.total" @update:page="(p) => (view.pages[sec.key] = p)">
          <div class="card list">
            <EmptyState v-if="!sec.total" :icon="filtered ? Search : Workflow" :text="filtered ? 'Nothing matches the search and filters' : sec.empty" />
            <div v-for="w in sec.items" :key="w.name" class="row wf row-link" @click="edit(w)">
              <div class="main">
                <div class="title">
                  <span class="name">{{ w.name }}</span>
                  <span class="origin">Source: {{ origin[w.source.origin] }}</span>
                  <span v-if="isNew(w)" class="changed">new: accept it to use it</span>
                  <span v-else-if="w.changes?.length" class="changed" title="files it uses that changed since you accepted them">
                    uses {{ w.changes.length }} changed file{{ w.changes.length > 1 ? 's' : '' }}
                  </span>
                </div>
                <p v-if="w.description" class="desc">{{ w.description }}</p>
                <ul v-if="errorsOf(w).length" class="problems">
                  <li v-for="(p, i) in errorsOf(w)" :key="i" class="error">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
                </ul>
                <WarningList :scope="`${project}/${w.name}`" :warnings="warningsOf(w)" />
                <p class="faint mono path">{{ w.source.path }}</p>
              </div>
              <RowActions
                :label="w.name"
                :items="[
                  { label: w.source.origin === 'builtin' ? 'Customize' : 'Edit', icon: Pencil, onSelect: () => edit(w) },
                  {
                    label: 'Delete',
                    icon: Trash2,
                    danger: true,
                    disabled: w.source.origin === 'builtin',
                    reason: 'Built in',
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
            </div>
          </div>
        </Pager>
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
      <p v-if="deleting?.overrides">The {{ deleting.overrides.origin === 'builtin' ? 'built-in' : 'shared' }} one takes over.</p>
      <p v-else-if="deleting?.used_by?.length">
        It can't be deleted while other workflows use it: {{ deleting.used_by.join(', ') }}.
      </p>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.tabs-root {
  margin-top: var(--space-4);
}
.tabs {
  margin-bottom: var(--space-4);
}
.filters {
  margin-top: var(--space-6);
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.search {
  display: flex;
  align-items: center;
  gap: var(--space-2);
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
.check {
  color: var(--text-2);
}
.you-title {
  color: var(--you-strong);
}
.all {
  margin-top: var(--space-3);
  display: flex;
  justify-content: flex-end;
}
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
.origin {
  font-size: var(--text-sm);
  padding: 0 var(--space-2);
  border-radius: 999px;
  background: var(--hover);
  color: var(--text-2);
}
.changed {
  font-size: var(--text-sm);
  color: var(--you);
}
.desc {
  margin: var(--space-1) 0 0;
}
.problems {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-4);
  font-size: var(--text-base);
}
.path {
  margin: var(--space-1) 0 0;
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
}
</style>
