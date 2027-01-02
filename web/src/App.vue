<script setup lang="ts">
import { Check, Menu, Monitor, Moon, Sun, X } from 'lucide-vue-next'
import { DropdownMenuContent, DropdownMenuItemIndicator, DropdownMenuPortal, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuRoot, DropdownMenuTrigger } from 'reka-ui'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, unauthorized } from './api'
import { changeCounts, refreshChangeCounts } from './changes'
import { currentProject, isProjectPage, knownProjects, pickProject } from './project'
import ChiefDrawer from './components/ChiefDrawer.vue'
import ProjectSwitcher from './components/ProjectSwitcher.vue'
import Toaster from './components/Toaster.vue'
import { useLive } from './live'
import { setupSkipped, shouldShowSetup } from './setup'
import Tip from './components/Tip.vue'
import { setTheme, themeChoice, type ThemeChoice } from './theme'

const route = useRoute()
const router = useRouter()

// First-run setup: until Minimill can run something.
async function checkSetup() {
  try {
    await router.isReady()
    const s = (await api.setup()).data
    if (shouldShowSetup(s, route.path, setupSkipped())) await router.replace('/setup')
  } catch {
    // the pages show errors
  }
}

// The Notifications count in the sidebar, kept live; and how many files wait
// to be accepted in the chosen project, looked at again when you come back.
const needsYou = ref(0)
useLive(async () => {
  const r = await api.inbox({ status: 'open' })
  needsYou.value = r.data.length
  return r.lastEvent
})
// The project the switcher shows.
const shown = computed(() => {
  const fromPage = isProjectPage(route.path) ? String(route.query.project ?? '') : ''
  return pickProject(fromPage, currentProject.value, knownProjects.value, true)
})
const changes = computed(() => changeCounts.value[shown.value])
async function countChanges() {
  try {
    await refreshChangeCounts((await api.projects()).data)
  } catch {
    // the sidebar count is a hint; the page shows errors
  }
}
// The Ask Minimill drawer stays open across pages and reloads of this tab.
// Hidden for now (decided 2026-12-03): the chief moves into the workflow
// editor first, where it's a pane of its own.
const chiefInSidebar = false
// Below 1024 px the sidebar is a drawer, opened from the top bar's menu
// button and closed when you go to a page.
const navOpen = ref(false)
watch(() => route.fullPath, () => (navOpen.value = false))
const themes = [
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
  { value: 'system', label: 'System', icon: Monitor },
] as const
const chiefOpen = ref(chiefInSidebar && sessionStorage.getItem('minimill-chief-open') === '1')
function toggleChief(open = !chiefOpen.value) {
  chiefOpen.value = open
  sessionStorage.setItem('minimill-chief-open', open ? '1' : '0')
}

onMounted(() => {
  void checkSetup()
  void countChanges()
  window.addEventListener('focus', countChanges)
})
onUnmounted(() => window.removeEventListener('focus', countChanges))

// The sidebar's links name the project, so its pages open on it directly.
const projectLink = (path: string) => {
  const id = pickProject('', currentProject.value, knownProjects.value)
  return { path, query: id ? { project: id } : {} }
}

// A new address makes a new page, except where the page follows its own
// address: Home's tab and pages, and the Workflows tabs of one project.
const pageKey = computed(() => {
  if (route.path === '/runs') return JSON.stringify(['/runs', route.query.project, route.query.workflow, route.query.status])
  if (route.path === '/') return '/'
  return route.path === '/workflows' ? `/workflows/${route.query.project ?? ''}` : route.fullPath
})
</script>

<template>
  <div class="shell" :class="{ 'nav-open': navOpen }">
    <header class="mobile-bar">
      <button class="icon" :aria-label="navOpen ? 'Close the menu' : 'Open the menu'" :aria-expanded="navOpen" @click="navOpen = !navOpen">
        <X v-if="navOpen" :size="18" aria-hidden="true" />
        <Menu v-else :size="18" aria-hidden="true" />
      </button>
      <RouterLink to="/" class="brand"><strong>Minimill</strong></RouterLink>
    </header>
    <div v-if="navOpen" class="scrim" aria-hidden="true" @click="navOpen = false" />
    <aside class="side">
      <div class="top">
        <RouterLink to="/" class="brand"><strong>Minimill</strong></RouterLink>
        <DropdownMenuRoot>
          <Tip text="Theme">
            <DropdownMenuTrigger class="icon small" aria-label="Theme">
              <Monitor v-if="themeChoice === 'system'" :size="16" aria-hidden="true" />
              <Moon v-else-if="themeChoice === 'dark'" :size="16" aria-hidden="true" />
              <Sun v-else :size="16" aria-hidden="true" />
            </DropdownMenuTrigger>
          </Tip>
          <DropdownMenuPortal>
            <DropdownMenuContent class="menu" align="end" :side-offset="4">
              <DropdownMenuRadioGroup :model-value="themeChoice" @update:model-value="(v) => setTheme(v as ThemeChoice)">
                <DropdownMenuRadioItem v-for="t in themes" :key="t.value" :value="t.value" class="menu-item">
                  <component :is="t.icon" :size="14" aria-hidden="true" />
                  {{ t.label }}
                  <DropdownMenuItemIndicator class="menu-check"><Check :size="14" aria-hidden="true" /></DropdownMenuItemIndicator>
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenuPortal>
        </DropdownMenuRoot>
      </div>
      <!-- Every project's: not filtered by the switcher. -->
      <p class="group">All projects</p>
      <nav aria-label="All projects">
        <RouterLink to="/" class="nav">
          Home <span v-if="needsYou" class="pill">{{ needsYou }}</span>
        </RouterLink>
        <RouterLink to="/runs" class="nav">Runs</RouterLink>
        <RouterLink to="/projects" class="nav">Projects</RouterLink>
      </nav>
      <!-- The chosen project's: the switcher heads them, and they follow it. -->
      <section v-if="!unauthorized" class="scoped" aria-label="This project">
        <p class="group">This project</p>
        <ProjectSwitcher />
        <nav aria-label="This project">
          <RouterLink :to="projectLink('/workflows')" class="nav">
            Workflows <Tip v-if="changes?.workflows" text="Changes waiting for you in this project"><span class="pill">{{ changes.workflows }}</span></Tip>
          </RouterLink>
          <RouterLink :to="projectLink('/agents')" class="nav">
            Agents <Tip v-if="changes?.agents" text="Changes waiting for you in this project"><span class="pill">{{ changes.agents }}</span></Tip>
          </RouterLink>
          <RouterLink :to="projectLink('/connectors')" class="nav" :class="{ 'router-link-exact-active': route.path.startsWith('/connectors/') }">Connectors</RouterLink>
          <RouterLink :to="projectLink('/start')" class="nav">Start a run</RouterLink>
          <RouterLink :to="projectLink('/settings')" class="nav">Project settings</RouterLink>
        </nav>
      </section>
      <button v-if="chiefInSidebar && !unauthorized && route.path !== '/setup'" class="ask" :class="{ on: chiefOpen }" :aria-expanded="chiefOpen" @click="toggleChief()">
        Ask Minimill
      </button>
    </aside>
    <main class="content">
      <div v-if="unauthorized" class="banner bad locked">
        This page isn't logged in to Minimill. Open it with <code>minimill ui</code>, which passes the daemon's token.
      </div>
      <RouterView v-else :key="pageKey" />
    </main>
    <ChiefDrawer v-if="chiefOpen && !unauthorized && route.path !== '/setup'" class="chief" @close="toggleChief(false)" />
  </div>
  <Toaster />
</template>

<style scoped>
.shell {
  display: flex;
  min-height: 100vh;
}
.side {
  width: var(--sidebar-w);
  flex: none;
  position: sticky;
  top: 0;
  height: 100vh;
  align-self: flex-start;
  overflow-y: auto;
  background: var(--sidebar);
  border-right: 1px solid var(--border);
  padding: var(--space-5) var(--space-3);
  box-sizing: border-box;
}
.brand {
  display: flex;
  align-items: center;
  min-height: var(--control-sm);
  color: var(--text);
  text-decoration: none;
  padding: 0 var(--space-3);
}
.brand strong {
  font-size: var(--text-md);
}
nav {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.nav {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
  color: var(--text-2);
  text-decoration: none;
  font-weight: 500;
}
.nav:hover {
  background: var(--hover);
  color: var(--text);
}
.nav.router-link-exact-active {
  background: var(--selected);
  color: var(--text);
  box-shadow: inset 2px 0 0 var(--accent);
}
/* This project's pages: a divider and a label, not a box in a box. */
.scoped {
  margin-top: var(--space-4);
  padding-top: var(--space-4);
  border-top: 1px solid var(--border);
}
.group {
  margin: var(--space-5) var(--space-3) var(--space-2);
  font-size: var(--text-xs);
  font-weight: 600;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--muted);
}
.scoped .group {
  margin-top: 0;
}
.scoped :deep(.switcher) {
  margin-bottom: var(--space-2);
}
.pill {
  background: var(--you-strong);
  color: var(--on-you);
  border-radius: 999px;
  font-size: var(--text-xs);
  padding: 0 var(--space-2);
}
.content {
  flex: 1;
  min-width: 0;
}
.ask {
  width: 100%;
  margin-top: var(--space-5);
  text-align: left;
  padding: var(--space-2) var(--space-3);
}
.ask.on {
  background: var(--border);
}
.chief {
  width: 440px;
  flex: none;
  position: sticky;
  top: 0;
}
.mobile-bar,
.scrim {
  display: none;
}
/* Narrow windows: the sidebar is a drawer under a top bar. */
@media (max-width: 1023px) {
  .shell {
    flex-direction: column;
  }
  .mobile-bar {
    position: sticky;
    top: 0;
    z-index: 30;
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding: var(--space-2) var(--space-3);
    background: var(--sidebar);
    border-bottom: 1px solid var(--border);
  }
  .side {
    position: fixed;
    top: 0;
    left: 0;
    bottom: 0;
    z-index: 40;
    transform: translateX(-100%);
    transition: transform 0.15s ease-out;
    box-shadow: none;
  }
  .nav-open .side {
    transform: none;
    box-shadow: var(--shadow-md);
  }
  .scrim {
    display: block;
    position: fixed;
    inset: 0;
    z-index: 35;
    background: var(--overlay);
  }
  .chief {
    display: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .side {
    transition: none;
  }
}
.locked {
  margin: var(--space-10);
}
.top {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
</style>
