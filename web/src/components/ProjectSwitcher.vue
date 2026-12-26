<script setup lang="ts">
// The sidebar's project switcher: the project you're working on, the
// others to switch to, and "Add project…" and "Manage projects". Choosing
// one on a page about one project reloads that page on it.
import { Check, ChevronsUpDown, FolderGit2, Plus, Settings2 } from 'lucide-vue-next'
import {
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuItemIndicator,
  DropdownMenuPortal,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuRoot,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from 'reka-ui'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type Project } from '../api'
import { changeCounts, hasChanges, refreshChangeCounts } from '../changes'
import { currentProject, isProjectPage, pickProject, setCurrentProject } from '../project'
import AddProjectDialog from './AddProjectDialog.vue'

const route = useRoute()
const router = useRouter()
const projects = ref<Project[]>([])
const adding = ref(false)

// What the switcher shows: the page's project where the page is about one,
// else the one you last chose.
const shown = computed(() => {
  const fromPage = isProjectPage(route.path) ? String(route.query.project ?? '') : ''
  return pickProject(fromPage, currentProject.value, projects.value, true)
})
const shownProject = computed(() => projects.value.find((p) => p.id === shown.value))

async function load() {
  try {
    projects.value = (await api.projects()).data
    await refreshChangeCounts(projects.value)
  } catch {
    // the pages show errors
  }
}

// The page may refuse to go (unsaved changes you keep): then the project
// stays as it was.
async function choose(id: string) {
  if (isProjectPage(route.path) && route.query.project !== id) {
    const failed = await router.replace({ query: { ...route.query, project: id } })
    if (failed) return
  }
  setCurrentProject(id)
}

// A new project goes through setup: runtime, commits, tests, connectors.
async function added(p: Project) {
  await load()
  setCurrentProject(p.id)
  void router.push({ path: '/setup', query: { project: p.id } })
}

// Projects are added and removed on other pages too: look again when you
// come back to the tab, and each time the menu opens.
onMounted(() => {
  void load()
  window.addEventListener('focus', load)
})
onUnmounted(() => window.removeEventListener('focus', load))
</script>

<template>
  <DropdownMenuRoot @update:open="(open: boolean) => open && load()">
    <DropdownMenuTrigger class="switcher" aria-label="Switch project">
      <FolderGit2 :size="15" class="icon" aria-hidden="true" />
      <span class="name">
        <template v-if="shownProject">
          {{ shownProject.name }}<span v-if="shownProject.broken" class="faint"> (moved?)</span>
        </template>
        <span v-else class="faint">No project yet</span>
      </span>
      <ChevronsUpDown :size="14" class="chevron" aria-hidden="true" />
    </DropdownMenuTrigger>
    <DropdownMenuPortal>
      <DropdownMenuContent class="select-content switcher-menu" align="start" :side-offset="4">
        <div class="select-viewport">
          <DropdownMenuRadioGroup :model-value="shown" @update:model-value="(v) => choose(String(v))">
            <DropdownMenuRadioItem v-for="p in projects" :key="p.id" :value="p.id" class="select-item" :title="p.broken ? `${p.path}: ${p.broken}` : p.path">
              <DropdownMenuItemIndicator class="select-check"><Check :size="14" aria-hidden="true" /></DropdownMenuItemIndicator>
              {{ p.name }}<span v-if="p.broken" class="faint">&nbsp;(moved?)</span>
              <span v-if="p.id !== shown && hasChanges(changeCounts, p.id)" class="waiting">changes waiting</span>
            </DropdownMenuRadioItem>
          </DropdownMenuRadioGroup>
          <DropdownMenuSeparator v-if="projects.length" class="sep" />
          <DropdownMenuItem class="select-item" @select="adding = true">
            <Plus :size="14" class="select-check" aria-hidden="true" />
            Add project…
          </DropdownMenuItem>
          <DropdownMenuItem class="select-item" @select="router.push('/projects')">
            <Settings2 :size="14" class="select-check" aria-hidden="true" />
            Manage projects
          </DropdownMenuItem>
        </div>
      </DropdownMenuContent>
    </DropdownMenuPortal>
  </DropdownMenuRoot>
  <AddProjectDialog v-model:open="adding" @added="added" />
</template>

<style scoped>
.switcher {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2) var(--space-3);
  margin-bottom: var(--space-4);
  font-weight: 500;
  text-align: left;
}
.icon,
.chevron {
  flex: none;
  color: var(--muted);
}
.name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>

<style>
/* Not scoped: the menu is portalled to <body>. */
.switcher-menu {
  min-width: 200px;
}
.switcher-menu .waiting {
  margin-left: auto;
  padding-left: var(--space-3);
  font-size: var(--text-xs);
  color: var(--you);
}
.switcher-menu .sep {
  height: 1px;
  margin: var(--space-1) 0;
  background: var(--border);
}
</style>
