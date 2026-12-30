<script setup lang="ts">
// Connectors: two tabs. Enabled:
// each connector the project you're working on gets, from its settings or a
// folder config; whether its login works, how polling goes, and its
// triggers and events. Available: the others Minimill has. Each row says
// its type (built-in or custom) and which projects can use it, and a new or
// changed custom connector waits for approval. A connector's page sets it up.
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import StatusBadge from '../components/StatusBadge.vue'
import Tip from '../components/Tip.vue'
import { api, type ConnectorSummary, type Credential, type Project, type ProjectConnector, type TestResult } from '../api'
import { availabilityWords, availableConnectors, byName, notFound, typeWords, waitsForApproval } from '../connectorOrigin'
import { abilityWords, connectorLabel, hasEvents, kindOf, useKinds } from '../kinds'
import { checkLogin, lastLogin } from '../loginCheck'
import { useKept } from '../kept'
import { currentProject, includesProject, knownProjects, pickProject, projectName, setCurrentProject, startProject } from '../project'
import { credentialWords, needsLogin } from '../settings'
import { loginSource, relative } from '../triggers'

const route = useRoute()
const router = useRouter()
const kinds = useKinds()
/** A connector known to report no events: no triggers, no polling. */
const eventless = (name: string) => {
  const k = kindOf(kinds.value, name)
  return !!k && !hasEvents(k)
}
const projects = ref<Project[]>(knownProjects.value)
const project = ref(startProject(route.query.project))
const all = useKept<ConnectorSummary[]>('connectors', [])
/** The credentials the project's settings resolve to, by connector. */
const credentials = useKept<Record<string, Credential | undefined>>('connectors.credentials', {}, () => project.value)
/** The project's connectors; a login shared through a folder config also names the other projects. */
const list = computed(() => all.value.filter((c) => includesProject(c.projects, project.value, projects.value)))
/** The project's folder: a login whose scope it is comes from the project's own settings. */
const projectPath = computed(() => projects.value.find((p) => p.id === project.value)?.path)
/** Where each connector the project can use comes from, by name. */
const origins = useKept<Record<string, ProjectConnector>>('connectors.origins', {}, () => project.value)
/** The connectors Minimill has that the project doesn't get. */
const available = computed(() =>
  availableConnectors(kinds.value?.connectors ?? [], Object.values(origins.value), list.value.map((c) => c.name)),
)
const others = (c: ConnectorSummary) => c.projects.filter((r) => !includesProject([r], project.value, projects.value))
/** Each connector's login check: the last one that worked, until this visit's answers. */
const health = ref<Record<string, TestResult | undefined>>({})
const error = ref<string>()
const loaded = useKept('connectors.loaded', false, () => project.value)
// A project with no connectors yet starts on the ones it can turn on.
const tab = ref<'enabled' | 'available'>(loaded.value && project.value && !list.value.length ? 'available' : 'enabled')
const now = ref(Date.now())

const key = (c: ConnectorSummary) => `${c.scope}|${c.name}`
const to = (c: { name: string }) => ({ path: `/connectors/${encodeURIComponent(c.name)}`, query: { project: project.value } })
const open = (c: { name: string }) => router.push(to(c))

async function load() {
  const p = project.value
  // Where they come from, asked for at the same time. Without it, the rows leave out the type and availability.
  const from = p ? api.projectConnectors(p).then((r) => byName(r.data.connectors)).catch(() => undefined) : undefined
  try {
    const { data } = await api.connectors()
    // Both at once, so a row doesn't grow a line after it shows.
    const own = await from
    if (own && p === project.value) origins.value = own
    all.value = data.connectors
    checkHealth()
    error.value = undefined
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
  loaded.value = true
  now.value = Date.now()
}

// The login check Settings has, once per connector, for this project. For
// a connector that needs no login, it's its Test. Each reload calls this,
// so a connector added since gets its check too.
const checked = new Set<string>()
function checkHealth() {
  const p = project.value
  if (!p) return
  for (const c of list.value) {
    const k = key(c)
    if (checked.has(k)) continue
    checked.add(k)
    health.value[k] = lastLogin(p, c.name)
    void checkLogin(p, c.name).then((r) => (health.value[k] = r))
  }
}

async function loadCredentials() {
  if (!project.value) return
  try {
    const eff = (await api.projectSettings(project.value)).data.effective?.connectors ?? {}
    credentials.value = Object.fromEntries(Object.entries(eff).map(([n, c]) => [n, c.credential]))
  } catch {
    // the row says No login set; Settings shows the error
  }
}

let timer: ReturnType<typeof setInterval> | undefined
const onFocus = () => void load()
onMounted(async () => {
  try {
    projects.value = (await api.projects()).data
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
  // The project the link names, else the one you're working on.
  project.value = pickProject(project.value, currentProject.value, projects.value)
  setCurrentProject(project.value)
  if (project.value && route.query.project !== project.value) void router.replace({ query: { project: project.value } })
  void loadCredentials()
  await load()
  // A project with no connectors yet starts on the ones it can turn on.
  if (project.value && !list.value.length) tab.value = 'available'
  window.addEventListener('focus', onFocus)
  timer = setInterval(load, 30_000)
})
onUnmounted(() => {
  window.removeEventListener('focus', onFocus)
  clearInterval(timer)
})
</script>

<template>
  <div class="page">
    <PageHeader title="Connectors" :project="project ? projectName(project, projects) : undefined">
      <template v-if="project" #actions>
        <RouterLink class="button positive" :to="{ path: '/start', query: { project, workflow: 'build-connector' } }">New connector</RouterLink>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>

    <div v-if="loaded && !projects.length" class="card list">
      <p class="empty">
        No projects yet. <RouterLink class="button positive" to="/projects">Add your first project</RouterLink>
      </p>
    </div>

    <TabsRoot v-else v-model="tab" class="tabs-root">
      <TabsList class="tabs" aria-label="Connectors">
        <TabsTrigger value="enabled" class="tab">Enabled <span class="count">{{ list.length }}</span></TabsTrigger>
        <TabsTrigger value="available" class="tab">Available <span class="count">{{ available.length }}</span></TabsTrigger>
      </TabsList>
      <TabsContent value="enabled">
        <div class="card list">
          <p v-if="loaded && !list.length" class="empty">This project has no connectors yet.</p>
          <div v-if="list.length" class="row conn header">
            <span>Connector</span>
            <span class="type">Type</span>
          </div>
          <div v-for="c in list" :key="key(c)" class="row conn row-link" @click="open(c)">
            <div class="main">
              <div class="title">
                <RouterLink class="name" :to="to(c)" @click.stop>{{ connectorLabel(kinds, c.name) }}</RouterLink>
                <StatusBadge v-if="waitsForApproval(origins[c.name])" status="waiting" label="Waiting for approval" />
                <Tip v-if="notFound(origins, c.name)" :text="`Connector ${c.name} isn't found. Its settings stay until you remove them.`">
                  <span><StatusBadge status="failed" label="Not found" /></span>
                </Tip>
                <StatusBadge v-else-if="health[key(c)]?.ok" status="succeeded" :label="needsLogin(kindOf(kinds, c.name)) ? 'Connected' : 'Working'" />
                <Tip v-else-if="health[key(c)]" :text="health[key(c)]?.error">
                  <span><StatusBadge status="failed" :label="needsLogin(kindOf(kinds, c.name)) ? `Can't log in` : 'Test failed'" /></span>
                </Tip>
                <StatusBadge v-else status="checking" label="Checking…" />
                <template v-if="!eventless(c.name)">
                  <StatusBadge v-if="!c.poll" status="cancelled" label="Not polled" />
                  <Tip v-else-if="c.poll.last_error" :text="c.poll.last_error">
                    <span><StatusBadge status="failed" :label="`Poll failed ${c.poll.failures ?? 1}×`" /></span>
                  </Tip>
                </template>
              </div>
              <p v-if="origins[c.name]" class="faint">
                Availability: {{ availabilityWords(origins[c.name]!) }}
              </p>
              <p class="faint">
                Login: {{ credentialWords(credentials[c.name], kindOf(kinds, c.name)) }}<template v-if="loginSource(c.scope, projectPath)">
                  · {{ loginSource(c.scope, projectPath) }}</template><template v-if="others(c).length">
                  · shared with {{ others(c).map((r) => projectName(r, projects)).join(', ') }}</template>
              </p>
              <p v-if="eventless(c.name)" class="faint stats">
                <span>Agents can: {{ abilityWords(kindOf(kinds, c.name)) }}</span>
              </p>
              <p v-else class="faint stats">
                <RouterLink :to="to(c)" @click.stop>{{ c.triggers }} {{ c.triggers === 1 ? 'trigger' : 'triggers' }}</RouterLink>
                <span>Events today: <span class="tnum">{{ c.events_last_day }}</span></span>
                <span v-if="!c.poll">Polling: no trigger needs it</span>
                <span v-else-if="c.poll.last_error">Next poll {{ relative(c.poll.next_poll, now) }}</span>
                <span v-else-if="c.poll.last_poll">Polled {{ relative(c.poll.last_poll, now) }}</span>
                <span v-else>First poll {{ relative(c.poll.next_poll, now) }}</span>
              </p>
            </div>
            <span class="type">{{ origins[c.name] ? typeWords(origins[c.name]!) : '–' }}</span>
          </div>
        </div>
      </TabsContent>
      <TabsContent value="available">
        <div class="card list">
          <p v-if="kinds && !available.length" class="empty">This project gets every connector.</p>
          <div v-if="available.length" class="row conn header">
            <span>Connector</span>
            <span class="type">Type</span>
          </div>
          <div v-for="k in available" :key="k.name" class="row conn row-link" @click="open(k)">
            <div class="main">
              <div class="title">
                <RouterLink class="name" :to="to(k)" @click.stop>{{ k.label }}</RouterLink>
                <StatusBadge v-if="waitsForApproval(origins[k.name])" status="waiting" label="Waiting for approval" />
              </div>
              <p v-if="origins[k.name]" class="faint">
                Availability: {{ availabilityWords(origins[k.name]!) }}
              </p>
              <p class="faint">Login: Not set up</p>
            </div>
            <span class="type">{{ origins[k.name] ? typeWords(origins[k.name]!) : '–' }}</span>
          </div>
        </div>
      </TabsContent>
    </TabsRoot>
  </div>
</template>

<style scoped>
.tabs-root {
  margin-top: var(--space-4);
}
.tabs {
  margin-bottom: var(--space-4);
}
.conn {
  display: grid;
  grid-template-columns: minmax(0, 1fr) calc(4 * var(--control));
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
}
.header {
  padding-block: var(--space-2);
  background: var(--surface-2);
  color: var(--muted);
  font-size: var(--text-xs);
}
.type {
  text-align: center;
}
.main {
  min-width: 0;
}
.main p {
  margin: var(--space-1) 0 0;
}
.title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.name {
  font-weight: 500;
  color: var(--text);
  text-decoration: none;
}
.small {
  font-size: var(--text-sm);
}
.stats {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-4);
}
</style>
