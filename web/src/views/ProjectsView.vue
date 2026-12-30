<script setup lang="ts">
// Projects: the repos Minimill works on. Add one, see where each lives and
// what starts runs on it, open its pages, rename it, or remove it. The
// sidebar's switcher chooses the one you're working on.
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, type Project, type Trigger } from '../api'
import AddProjectDialog from '../components/AddProjectDialog.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import { FolderGit2, Pencil, Trash2 } from 'lucide-vue-next'
import { useKept } from '../kept'
import { currentProject, knownProjects as projects, pickProject, rememberProjects, setCurrentProject } from '../project'

const router = useRouter()
const activeProject = computed(() => pickProject('', currentProject.value, projects.value, true))
const triggers = useKept<Trigger[] | undefined>('triggers', undefined)
const loaded = ref(false)
const error = ref<string>()
const adding = ref(false)
const removing = ref<Project>()
// Renaming: the project's id and the name being typed. Its id stays, so
// its runs, triggers and settings stay with it.
const renaming = ref<{ id: string; name: string; error?: string; busy?: boolean }>()

async function load() {
  error.value = undefined
  try {
    await api.projects()
    triggers.value = (await api.triggers().catch(() => ({ data: { triggers: [] as Trigger[] } }))).data.triggers
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loaded.value = true
  }
}

const triggerCount = (p: Project) => (triggers.value ?? []).filter((t) => t.project === p.id).length
const q = (p: Project) => ({ project: p.id })

// A new project goes through setup: runtime, commits, tests, connectors.
async function added(p: Project) {
  setCurrentProject(p.id)
  await router.push({ path: '/setup', query: { project: p.id } })
}

async function doRemove() {
  const gone = removing.value!.id
  await api.removeProject(gone)
  await load()
  // Removing the one you work on moves you to one that's left.
  if (gone === currentProject.value) setCurrentProject(projects.value.find((p) => !p.broken)?.id ?? '')
}

async function saveRename() {
  const r = renaming.value!
  r.busy = true
  r.error = undefined
  try {
    const { data: renamed } = await api.renameProject(r.id, r.name.trim())
    rememberProjects(projects.value.map((p) => p.id === renamed.id ? renamed : p))
    renaming.value = undefined
  } catch (e) {
    r.error = e instanceof Error ? e.message : String(e)
  } finally {
    r.busy = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="Projects">
      <template #actions>
        <button class="positive" @click="adding = true">Add project</button>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <div class="card list">
      <EmptyState v-if="loaded && !projects.length" :icon="FolderGit2" text="No projects yet">
        <button class="positive" @click="adding = true">Add your first project</button>
      </EmptyState>
      <div v-for="p in projects" :key="p.id" class="row project">
        <div class="main">
          <form v-if="renaming?.id === p.id" class="rename" @submit.prevent="saveRename">
            <input v-model="renaming.name" :aria-label="`New name for ${p.name}`" required autofocus @keydown.esc="renaming = undefined" />
            <button class="positive" type="submit" :disabled="renaming.busy || !renaming.name.trim()">Save name</button>
            <button type="button" @click="renaming = undefined">Cancel</button>
          </form>
          <div v-else class="title">
            <span class="name">{{ p.name }}</span>
            <span v-if="p.id === activeProject" class="badge">Current</span>
          </div>
          <p v-if="renaming?.id === p.id && renaming.error" class="error small">{{ renaming.error }}</p>
          <p class="mono faint">{{ p.path }}</p>
          <p v-if="p.broken" class="error small">
            {{ p.broken }}. <RouterLink :to="{ path: '/settings', query: q(p) }">Fix it in Settings</RouterLink>
          </p>
          <nav v-else class="links">
            <RouterLink :to="{ path: '/workflows', query: q(p) }" @click="setCurrentProject(p.id)">Workflows</RouterLink>
            <RouterLink :to="{ path: '/runs', query: q(p) }">Runs</RouterLink>
            <RouterLink :to="{ path: '/settings', query: q(p) }" @click="setCurrentProject(p.id)">Settings</RouterLink>
            <RouterLink :to="{ path: '/connectors', query: q(p) }" @click="setCurrentProject(p.id)">{{ triggers ? `${triggerCount(p)} ${triggerCount(p) === 1 ? 'trigger' : 'triggers'}` : 'Triggers' }}</RouterLink>
          </nav>
        </div>
        <RowActions inline
          :label="p.name"
          :items="[
            { label: 'Rename', icon: Pencil, look: 'you', disabled: renaming?.id === p.id, onSelect: () => (renaming = { id: p.id, name: p.name }) },
            { label: 'Remove', icon: Trash2, danger: true, onSelect: () => (removing = p) },
          ]"
        />
      </div>
    </div>

    <AddProjectDialog v-model:open="adding" @added="added" />
    <ConfirmDialog
      :open="!!removing"
      :title="`Remove project ${removing?.name}?`"
      confirm-label="Remove"
      cancel-label="Keep it"
      danger
      :action="doRemove"
      @update:open="(open: boolean) => !open && (removing = undefined)"
    >
      <ul>
        <li>Minimill stops working on it. Its checkout isn't touched.</li>
        <li>Its settings file is kept, so adding the project again restores them.</li>
        <li>Past runs stay in the history.</li>
        <li v-if="removing && triggerCount(removing)">Its triggers start runs on it, so remove them first, on the Connectors page.</li>
      </ul>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.project {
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
  overflow-wrap: anywhere;
}
.rename {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}
.rename input {
  max-width: 260px;
}
.title {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}
.name {
  font-weight: 500;
}
.badge {
  font-size: var(--text-xs);
  font-weight: 500;
  padding: 0 var(--space-2);
  border-radius: 999px;
  background: var(--selected);
  color: var(--text-2);
}
.links {
  display: flex;
  gap: var(--space-4);
  margin-top: var(--space-2);
  font-size: var(--text-base);
}
</style>
