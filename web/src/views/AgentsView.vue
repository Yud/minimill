<script setup lang="ts">
// Agents: what's available to a project's workflows, where
// each comes from, which workflows use it, and whether its runtime can
// start. Built-in agents can't be edited: "Customize" saves a copy that
// overrides them.
import { currentProject, pickProject, setCurrentProject, projectName } from '../project'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { applied } from '../chief'
import { api, ApiError, type AgentInfo, type Project } from '../api'
import { Bot, Copy, Trash2 } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import ImportDialog from '../components/ImportDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'

const route = useRoute()
const router = useRouter()
const projects = ref<Project[]>([])
const project = ref(String(route.query.project ?? ''))
const agents = ref<AgentInfo[]>([])
const error = ref<string>()
const deleting = ref<AgentInfo>()
const deleteOpen = computed({ get: () => !!deleting.value, set: (v) => !v && (deleting.value = undefined) })

const origin = { builtin: 'built in', project: 'this project', shared: 'yours (~/.minimill)' } as const

async function load() {
  if (!project.value) return
  try {
    agents.value = (await api.agents(project.value)).data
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
    <PageHeader title="Agents" :project="project ? projectName(project) : undefined">
      <template #actions>
        <ImportDialog v-if="project" :key="project" :project="project" :projects="projects" kind="agent" @imported="load" />
        <RouterLink class="button positive" :to="{ path: '/agents/new', query: { project } }">New agent</RouterLink>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <div class="card list">
      <EmptyState v-if="!agents.length" :icon="Bot" text="No agents for this project">
        <RouterLink class="button positive" :to="{ path: '/agents/new', query: { project } }">New agent</RouterLink>
      </EmptyState>
      <div v-for="a in agents" :key="a.name" class="row agent row-link" @click="edit(a)">
        <div class="main">
          <div class="title">
            <span class="name">{{ a.name }}</span>
            <span class="origin">Source: {{ origin[a.source.origin] }}</span>
            <span v-if="a.overrides" class="faint">overrides the one {{ a.overrides.origin === 'builtin' ? 'built in' : `in ${origin[a.overrides.origin]}` }}</span>
          </div>
          <p v-if="a.description" class="desc">{{ a.description }}</p>
          <p class="meta">
            <span class="mono">{{ a.runs_on }}</span><span v-if="!a.runtime" class="faint"> (project default)</span><template v-if="a.model"> · <span class="mono">{{ a.model }}</span></template>
            <template v-if="a.max_running"> · at most {{ a.max_running }} at once</template>
            <span v-if="a.runtime_error" class="error"> · can't start: {{ a.runtime_error }}</span>
          </p>
          <CollapsibleRoot v-if="a.used_by.length" class="used-by faint" @click.stop>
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
        <RowActions
          :label="a.name"
          :items="[
            { label: 'Duplicate', icon: Copy, onSelect: () => duplicate(a) },
            {
              label: 'Delete',
              icon: Trash2,
              danger: true,
              disabled: a.source.origin === 'builtin',
              reason: 'Built in',
              onSelect: () => (deleting = a),
            },
          ]"
        >
          <button @click="edit(a)">{{ a.source.origin === 'builtin' ? 'Customize' : 'Edit' }}</button>
        </RowActions>
      </div>
    </div>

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
        <li v-if="deleting?.overrides">The one it overrides ({{ deleting.overrides.origin === 'builtin' ? 'built in' : origin[deleting.overrides.origin] }}) takes over for new runs.</li>
        <li v-else-if="deleting?.used_by.length">It's used by {{ deleting.used_by.join(', ') }}, so it can't be deleted until they stop using it.</li>
        <li>Past runs keep the copy they ran with, so their history stays readable.</li>
      </ul>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.agent {
  display: flex;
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
