<script setup lang="ts">
// Agents in this project, the workflows that use them, and whether their runtimes can start.
import { currentProject, knownProjects, pickProject, setCurrentProject, projectName, startProject } from '../project'
import { useKept } from '../kept'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { applied } from '../chief'
import { api, ApiError, type AgentInfo, type Project } from '../api'
import { Bot, Copy, Pencil, Trash2 } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import ImportConfirmation from '../components/ImportConfirmation.vue'
import ImportSource from '../components/ImportSource.vue'
import ProblemList from '../components/ProblemList.vue'
import { useImportCatalog } from '../importCatalog'
import { toast } from '../toast'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import Tip from '../components/Tip.vue'

const route = useRoute()
const router = useRouter()
const projects = ref<Project[]>(knownProjects.value)
const projectsLoaded = ref(projects.value.length > 0)
const project = ref(startProject(route.query.project))
const agents = useKept<AgentInfo[]>('agents', [], () => project.value)
/** The project's agents are known: before that, the page doesn't say there are none. */
const loaded = useKept('agents.loaded', false, () => project.value)
const error = ref<string>()
const deleting = ref<AgentInfo>()
const deleteOpen = computed({ get: () => !!deleting.value, set: (v) => !v && (deleting.value = undefined) })

const activeTab = computed(() => route.query.tab === 'import' ? 'import' : 'agents')
const { sources, source, navigateTab, catalog, catalogError, listing } =
  useImportCatalog('agent', project, projects, projectsLoaded, activeTab)

function imported(name: string) {
  toast(`Imported ${name}`, 'ok')
  void load()
}

async function load() {
  const p = project.value
  if (!p) return
  try {
    const { data } = await api.agents(p)
    if (p !== project.value) return
    agents.value = data.filter((a) => a.source.origin === 'project')
    loaded.value = true
    error.value = undefined
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function doDelete() {
  try {
    await api.deleteAgent(project.value, deleting.value!)
  } catch (e) {
    if (e instanceof ApiError && e.workflows.length) {
      throw new Error(`Still used by ${e.workflows.join(', ')}: change those workflows first.`)
    }
    throw e
  }
  await load()
}

const edit = (a: AgentInfo) => router.push({ path: '/agents/edit', query: { project: project.value, name: a.name } })
const duplicate = (a: AgentInfo) => router.push({ path: '/agents/new', query: { project: project.value, from: a.name } })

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
    <PageHeader title="Agents" :project="project ? projectName(project) : undefined">
      <template #actions>
        <RouterLink v-if="project && agents.length && activeTab === 'agents'" class="button positive" :to="{ path: '/agents/new', query: { project } }">New agent</RouterLink>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <TabsRoot :model-value="activeTab" activation-mode="manual" class="tabs-root" @update:model-value="navigateTab">
      <TabsList class="tabs" aria-label="Agents">
        <TabsTrigger value="agents" class="tab">Agents</TabsTrigger>
        <TabsTrigger :disabled="!project" value="import" class="tab">Import</TabsTrigger>
      </TabsList>
      <TabsContent value="agents">
        <div v-if="loaded || (projectsLoaded && !project)" class="card list">
          <EmptyState v-if="!agents.length" :icon="Bot" text="No agents for this project">
            <div v-if="project" class="actions">
              <button class="positive" @click="navigateTab('import')">Import agent</button>
              <RouterLink class="button positive" :to="{ path: '/agents/new', query: { project } }">New agent</RouterLink>
            </div>
          </EmptyState>
          <div v-if="agents.length" class="row agent with-runs-on header">
            <span>Agent</span>
            <span class="runs-on">Runs on</span>
          </div>
          <div v-for="a in agents" :key="a.name" class="row agent with-runs-on">
            <div class="main">
              <div class="title">
                <span class="name">{{ a.name }}</span>
              </div>
              <p v-if="a.description" class="desc">{{ a.description }}</p>
              <p v-if="a.max_running" class="meta">At most {{ a.max_running }} at once</p>
              <p v-if="a.runtime_error" class="meta error">Can't start: {{ a.runtime_error }}</p>
              <CollapsibleRoot v-if="a.used_by.length" class="used-by faint">
                <CollapsibleTrigger class="trigger">
                  <span class="chev" aria-hidden="true">▸</span>
                  Used by {{ a.used_by.length }} workflow{{ a.used_by.length > 1 ? 's' : '' }}
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <ul class="workflows">
                    <li v-for="w in a.used_by" :key="w">
                      <RouterLink :to="{ path: '/workflows', query: { project } }">{{ w }}</RouterLink>
                    </li>
                  </ul>
                </CollapsibleContent>
              </CollapsibleRoot>
              <p v-else class="faint">Not used by any workflow</p>
              <ul v-if="a.problems?.length" class="problems">
                <li v-for="(p, i) in a.problems" :key="i" :class="p.Warning ? 'faint' : 'error'">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
              </ul>
            </div>
            <div class="runs-on">
              <Tip :text="a.runtime ? 'Set on this agent' : 'The project\'s default runtime'"><span class="mono">{{ a.runs_on }}</span></Tip>
              <div class="faint">Model: <span v-if="a.model" class="mono">{{ a.model }}</span><template v-else>default</template></div>
            </div>
            <RowActions inline
              :label="a.name"
              :items="[
                { label: 'Edit', icon: Pencil, look: 'you', onSelect: () => edit(a) },
                { label: 'Duplicate', icon: Copy, onSelect: () => duplicate(a) },
                {
                  label: 'Delete',
                  icon: Trash2,
                  danger: true,
                  onSelect: () => (deleting = a),
                },
              ]"
            />
          </div>
        </div>
      </TabsContent>
      <TabsContent value="import">
        <ImportSource v-model="source" :options="sources" />
        <p v-if="listing" role="status">Loading…</p>
        <p v-else-if="catalogError" class="banner bad" role="alert">{{ catalogError }}</p>
        <p v-else-if="!catalog?.agents?.length">No agents available to import.</p>
        <div v-else :key="`${project}/${source}`" class="card list import-list">
          <div v-for="a in catalog.agents" :key="a.name" class="row agent">
            <div class="main">
              <span class="name">{{ a.name }}</span>
              <p v-if="a.description" class="desc">{{ a.description }}</p>
              <p v-if="a.model" class="meta">Model: <span class="mono">{{ a.model }}</span></p>
              <ProblemList :problems="(a.problems ?? []).map((p) => p.Field ? `${p.Field}: ${p.Message}` : p.Message)" />
            </div>
            <div>
              <ImportConfirmation :project="project" kind="agent" :name="a.name" :source="source" @imported="imported" />
            </div>
          </div>
        </div>
      </TabsContent>
    </TabsRoot>

    <ConfirmDialog
      v-model:open="deleteOpen"
      :title="`Delete agent ${deleting?.name}?`"
      confirm-label="Delete"
      cancel-label="Keep it"
      danger
      :action="doDelete"
    >
      <ul>
        <li>Its file is deleted: <code>{{ deleting?.source.path }}</code>.</li>
        <li v-if="deleting?.used_by.length">It's used by {{ deleting.used_by.join(', ') }}, so it can't be deleted until they stop using it.</li>
        <li>Past runs keep the copy they ran with, so their history stays readable.</li>
      </ul>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.tabs-root,
.import-list {
  margin-top: var(--space-4);
}
.tabs {
  margin-bottom: var(--space-4);
}
.actions {
  display: flex;
  gap: var(--space-2);
}
.agent {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
}
.with-runs-on {
  display: grid;
  grid-template-columns: minmax(0, 1fr) calc(6 * var(--control)) calc(3 * var(--control) + 2 * var(--space-2));
}
.header {
  padding-block: var(--space-2);
  background: var(--surface-2);
  color: var(--muted);
  font-size: var(--text-xs);
}
.runs-on {
  text-align: center;
  overflow-wrap: anywhere;
}
.main {
  flex: 1;
  min-width: 0;
}
.main p {
  margin: var(--space-1) 0 0;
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
.used-by {
  margin-top: var(--space-1);
}
.trigger {
  all: unset;
  display: inline-flex;
  align-items: baseline;
  gap: var(--space-2);
  cursor: pointer;
}
.chev {
  font-size: var(--text-xs);
  transition: transform 0.1s;
}
.trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.workflows {
  margin: var(--space-1) 0 0;
  padding-left: var(--space-4);
}
.problems {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-4);
  font-size: var(--text-base);
}
</style>
