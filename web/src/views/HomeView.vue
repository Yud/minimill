<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { api, type InboxItem, type Project, type RouteWait, type Run, type WorkflowNotice, type WorkItem } from '../api'
import { askAboutWorkflow, fixWorkflowMessage } from '../chief'
import { ArrowRight, ExternalLink, Inbox, SkipForward, X } from 'lucide-vue-next'
import CutText from '../components/CutText.vue'
import Created from '../components/ResourcesCreated.vue'
import EmptyState from '../components/EmptyState.vue'
import HomeHistory from '../components/HomeHistory.vue'
import ItemText from '../components/ItemText.vue'
import Tip from '../components/Tip.vue'
import When from '../components/When.vue'
import PageHeader from '../components/PageHeader.vue'
import Pager from '../components/Pager.vue'
import ProblemList from '../components/ProblemList.vue'
import StatusBadge from '../components/StatusBadge.vue'
import SelectBox from '../components/SelectBox.vue'
import { errorWords, fullDate, readable, runLabel, runReference, stamp, took } from '../format'
import MarkdownText from '../components/MarkdownText.vue'
import { continueTip, homeWaitText } from '../waitWords'
import { groupHome, kindLabel } from '../home'
import { pageFrom, pageOf } from '../pages'
import { projectID } from '../project'
import { uniqueResources } from '../resources'
import { useLive } from '../live'
import { toast } from '../toast'

const route = useRoute()
const router = useRouter()
// The tab is in the address, so Back from a run returns to it.
const tab = computed({
  get: () => (route.query.tab === 'history' ? 'history' : 'now'),
  set: (t: string) => void router.replace({ query: { ...route.query, tab: t === 'history' ? t : undefined, page: undefined } }),
})
const runs = ref<Run[]>([])
const open = ref<InboxItem[]>([])
const projects = ref<Project[]>([])
const project = computed({
  get: () => typeof route.query.project === 'string' ? route.query.project : '',
  set: (id: string) => void router.replace({ query: { ...route.query, project: id || undefined, page: undefined } }),
})
const projectQuery = computed(() => ({ project: project.value || undefined }))
const now = ref(new Date())

// Workflows that loaded before an update and don't now: one notice each,
// which goes when the workflow loads again.
const notices = ref<WorkflowNotice[]>([])
const shownNotices = computed(() => notices.value.filter((n) => !project.value || n.project === project.value || projects.value.find((p) => p.id === project.value)?.name === n.project))
function fixWorkflow(n: WorkflowNotice) {
  const id = projectID(n.project, projects.value) // the notice has its name
  askAboutWorkflow(id, n.name, fixWorkflowMessage(n))
  void router.push({ path: '/workflows/edit', query: { project: id, name: n.name } })
}

const loaded = ref(false)
const { error } = useLive(async () => {
  const [r, i, n] = await Promise.all([api.runs({ limit: 200 }), api.inbox({ status: 'open' }), api.workflowNotices()])
  runs.value = r.data
  open.value = i.data
  notices.value = n.data
  loaded.value = true
  return Math.min(r.lastEvent, i.lastEvent)
})

const groups = computed(() => groupHome(runs.value, open.value, now.value, project.value))
// The page of finished runs is in the address, so Back from a run returns
// to it. Another project starts from the first page.
const done = computed(() => pageOf(groups.value.done, pageFrom(route.query.page)))
const goToPage = (p: number) => router.replace({ query: { ...route.query, page: p > 1 ? String(p) : undefined } })
// Nothing in any section: one empty state for the page, not a box each.
const allEmpty = computed(() => {
  const g = groups.value
  return !shownNotices.value.length && !g.needsYou.length && !g.waiting.length && !g.running.length && !g.queued.length && !g.done.length && !shownItems.value.length
})

// Open work items no run owns, such as PRs people opened that a trigger
// ran on: they stay open until you close them.
const workItems = ref<(WorkItem & { project: string; projectName: string })[]>([])
async function loadWorkItems() {
  const all = await Promise.all(
    projects.value.map(async (p) => (await api.workItems(p.id)).data.map((w) => ({ ...w, project: p.id, projectName: p.name }))),
  )
  workItems.value = all.flat().filter((w) => !w.owner_run)
}
const shownItems = computed(() => workItems.value.filter((w) => !project.value || w.project === project.value))
const closeError = ref('')
async function closeItem(key: string) {
  closeError.value = ''
  try {
    await api.closeWorkItem(key)
    await loadWorkItems()
  } catch (e) {
    closeError.value = e instanceof Error ? e.message : String(e)
  }
}

const action: Record<InboxItem['kind'], string> = {
  question: 'Answer',
  decision: 'Decide',
  interrupted: 'Decide',
  failed: 'Open run',
  notice: 'Open run',
  cleanup: 'Open run',
}

// A notice needs no answer: it stays until you dismiss it, even after its
// run ends. Only its buttons act, not its row.
async function dismissItem(id: number) {
  try {
    await api.dismiss(id)
    open.value = open.value.filter((i) => i.id !== id)
  } catch (e) {
    toast(`Couldn't dismiss: ${e instanceof Error ? e.message : String(e)}`, 'bad')
  }
}

// A cleanup item asks whether to delete an old run's data, unpushed work included.
async function answerCleanup(id: number, choice: 'keep' | 'delete') {
  try {
    await api.answer(id, { choice })
    open.value = open.value.filter((i) => i.id !== id)
  } catch (e) {
    toast(`Couldn't answer: ${e instanceof Error ? e.message : String(e)}`, 'bad')
  }
}

// Retry runs a route step's failed child again; its notice closes.
async function retryNotice(id: number) {
  try {
    await api.retryChild(id)
    open.value = open.value.filter((i) => i.id !== id)
  } catch (e) {
    toast(`Couldn't retry: ${e instanceof Error ? e.message : String(e)}`, 'bad')
  }
}

async function continueAnyway(run: string, wait: RouteWait) {
  try {
    await api.markDone(run, wait)
  } catch (e) {
    toast(`Couldn't continue: ${e instanceof Error ? e.message : String(e)}`, 'bad')
  }
}

const goTo = (run: string) => router.push(`/runs/${encodeURIComponent(run)}`)
function openItem(item: InboxItem) {
  return router.push({ path: `/runs/${encodeURIComponent(item.run)}`, hash: `#inbox-${item.id}` })
}
let tick: ReturnType<typeof setInterval>
onMounted(async () => {
  tick = setInterval(() => (now.value = new Date()), 1000) // elapsed times count seconds
  projects.value = (await api.projects()).data
  await loadWorkItems()
})
onUnmounted(() => {
  clearInterval(tick)
})
</script>

<template>
  <div class="page">
    <PageHeader title="Home">
      <template #actions>
        <SelectBox v-model="project" aria-label="Project" :options="[{ value: '', label: 'All projects' }, ...projects.map((p) => ({ value: p.id, label: p.name }))]" />
        <RouterLink v-if="!(loaded && allEmpty && tab === 'now')" class="button positive" :to="{ path: '/start', query: projectQuery }">Start a run</RouterLink>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">Couldn't load: {{ error }}</p>

    <TabsRoot v-model="tab">
    <TabsList class="tabs" aria-label="Home">
      <TabsTrigger value="now" class="tab">Now</TabsTrigger>
      <TabsTrigger value="history" class="tab">History</TabsTrigger>
    </TabsList>
    <TabsContent value="history" class="tab-body">
      <HomeHistory :project="project" />
    </TabsContent>
    <TabsContent value="now" class="tab-body">
    <div v-if="loaded && allEmpty" class="card">
      <EmptyState :icon="Inbox" :text="runs.length ? 'Nothing needs you, and nothing ran today' : 'No runs yet'" big>
        <RouterLink class="button positive" :to="{ path: '/start', query: projectQuery }">Start a run</RouterLink>
        <RouterLink v-if="runs.length" class="button quiet" :to="{ path: '/runs', query: projectQuery }">All runs</RouterLink>
      </EmptyState>
    </div>

    <template v-else-if="loaded">
    <template v-if="shownNotices.length">
      <h2 class="you-title">Broken by the update <span class="count">{{ shownNotices.length }}</span></h2>
      <div class="card you">
        <div v-for="n in shownNotices" :key="n.project + n.id" class="row item">
          <StatusBadge status="failed" label="Workflow" />
          <div class="main">
            <div class="title">{{ n.name }} no longer loads</div>
            <ProblemList :problems="n.problem.split('\n')" />
            <div class="faint">{{ n.project }} · <When :at="n.created_at" :now="now" /></div>
          </div>
          <button class="you" @click="fixWorkflow(n)">Ask Minimill to fix it</button>
        </div>
      </div>
    </template>
    <h2 class="you-title">Needs you <span v-if="groups.needsYou.length" class="count">{{ groups.needsYou.length }}</span><span v-else class="none">Nothing</span></h2>
    <div v-if="groups.needsYou.length" class="card you">
      <div v-for="{ item, run } in groups.needsYou" :key="item.id" class="row item activity-row">
        <Tip :text="`Run ID: ${item.run}`">
          <StatusBadge tabindex="0" :status="item.kind === 'failed' ? 'failed' : 'waiting'" :label="kindLabel[item.kind]" />
        </Tip>
        <div class="main">
          <ItemText class="notification-text" :item="item" />
          <div v-if="run && runReference(run)" class="faint"><CutText :text="runReference(run)" /></div>
          <div class="faint">
            <template v-if="run">{{ run.workflow }} · {{ run.project_name || run.project }} · </template><When :at="item.created_at" :now="now" />
          </div>
          <div v-if="item.kind === 'notice' && item.body?.link" class="notice-link">
            <span class="faint">Link:</span>
            <a :href="item.body.link" target="_blank" rel="noopener noreferrer"><CutText :text="item.body.link.replace(/^https:\/\//, '')" /><ExternalLink :size="12" aria-hidden="true" /></a>
          </div>
          <Created :resources="run?.resources" :files="run?.files" />
        </div>
        <button v-if="item.kind === 'notice' && item.body?.retry" @click.stop="retryNotice(item.id)">Retry</button>
        <Tip v-if="item.kind === 'notice' || item.kind === 'failed'" text="Dismiss">
          <button class="negative icon-only" :aria-label="`Dismiss: ${item.title}`" @click="dismissItem(item.id)"><X :size="16" aria-hidden="true" /></button>
        </Tip>
        <template v-if="item.kind === 'cleanup'">
          <button @click.stop="answerCleanup(item.id, 'keep')">Keep</button>
          <button class="negative" @click.stop="answerCleanup(item.id, 'delete')">Delete</button>
        </template>
        <Tip v-if="item.kind !== 'cleanup'" :text="action[item.kind]">
          <button class="you icon-only" :aria-label="`${action[item.kind]}: ${item.title}`" @click="openItem(item)"><ArrowRight :size="16" aria-hidden="true" /></button>
        </Tip>
      </div>
    </div>

    <template v-if="groups.waiting.length">
      <h2 class="waiting-title">Waiting for events <span class="count">{{ groups.waiting.length }}</span></h2>
      <div class="card waiting">
        <div v-for="r in groups.waiting" :key="r.id" class="row item activity-row">
          <StatusBadge status="waiting_for_events" label="Waiting" />
          <div class="main">
            <div class="title"><CutText :text="runLabel(r)" /></div>
            <div>
              <MarkdownText v-if="homeWaitText(r.route_wait).markdown" :text="homeWaitText(r.route_wait).text" inline />
              <template v-else>{{ homeWaitText(r.route_wait).text }}</template>
            </div>
            <div class="faint">
              {{ r.workflow }} · {{ r.project_name || r.project }}<template v-if="r.current_step"> · step {{ r.current_step }}</template> ·
              <Tip :text="fullDate(r.route_wait?.since)"><span class="tnum">waiting since {{ stamp(r.route_wait?.since, now) }}</span></Tip>
            </div>
            <Created :resources="r.resources" :files="r.files" />
          </div>
          <Tip v-if="r.route_wait?.reason" :text="continueTip(r.route_wait)">
            <button class="waiting-action icon-only" :aria-label="`Continue anyway: ${runLabel(r)}`" @click="continueAnyway(r.id, r.route_wait!)"><SkipForward :size="16" aria-hidden="true" /></button>
          </Tip>
          <Tip text="Open run">
            <RouterLink class="button waiting-action icon-only" :aria-label="`Open run: ${runLabel(r)}`" :to="`/runs/${encodeURIComponent(r.id)}`"><ArrowRight :size="16" aria-hidden="true" /></RouterLink>
          </Tip>
        </div>
      </div>
    </template>

    <h2 class="live-title">Running <span v-if="groups.running.length" class="count">{{ groups.running.length }}</span><span v-else class="none">Nothing</span></h2>
    <div v-if="groups.running.length" class="card live">
      <div v-for="r in groups.running" :key="r.id" class="row item activity-row">
        <StatusBadge status="running" />
        <div class="main">
          <div class="title"><CutText :text="runLabel(r)" /></div>
          <Transition name="step" mode="out-in">
            <div v-if="r.current_step" :key="r.current_step" class="step">{{ readable(r.current_step) }}</div>
          </Transition>
          <div class="faint">
            {{ r.workflow }} · {{ r.project_name || r.project }}
            <template v-if="r.started_at">
              · <Tip :text="fullDate(r.started_at)"><span class="tnum">{{ took(r.started_at, undefined, now) }} elapsed</span></Tip>
            </template>
          </div>
          <Created :resources="r.resources" :files="r.files" />
        </div>
        <Tip text="Open run">
          <RouterLink class="button live-action icon-only" :aria-label="`Open run: ${runLabel(r)}`" :to="`/runs/${encodeURIComponent(r.id)}`"><ArrowRight :size="16" aria-hidden="true" /></RouterLink>
        </Tip>
      </div>
    </div>

    <template v-if="groups.queued.length">
      <h2 class="queued-title">Queued <span class="count">{{ groups.queued.length }}</span></h2>
      <div class="card queued">
        <div v-for="r in groups.queued" :key="r.id" class="row item activity-row">
          <StatusBadge status="queued" />
          <div class="main">
            <div class="title"><CutText :text="runLabel(r)" /></div>
            <div v-if="r.waiting_for">Waits for {{ r.waiting_for.workflow }} ({{ readable(r.waiting_for.status).toLowerCase() }}) on the same work item</div>
            <div class="faint">{{ r.workflow }} · {{ r.project_name || r.project }} · queued <When :at="r.created_at" :now="now" /></div>
          </div>
          <Tip text="Open run">
            <RouterLink class="button queued-action icon-only" :aria-label="`Open run: ${runLabel(r)}`" :to="`/runs/${encodeURIComponent(r.id)}`"><ArrowRight :size="16" aria-hidden="true" /></RouterLink>
          </Tip>
        </div>
      </div>
    </template>

    <template v-if="shownItems.length">
      <h2>Open work items <span class="count">{{ shownItems.length }}</span></h2>
      <p v-if="closeError" class="banner bad">{{ closeError }}</p>
      <div class="card">
        <div v-for="w in shownItems" :key="w.key" class="row work-item">
          <div class="main">
            <div class="title">
              <a v-if="w.links?.[0]" :href="w.links[0]" target="_blank" rel="noopener noreferrer" class="mono">{{ w.key }}</a>
              <span v-else class="mono">{{ w.key }}</span>
            </div>
            <div class="faint">
              Project {{ w.projectName }}<template v-if="w.branch"> · branch <code>{{ w.branch }}</code></template
              ><template v-if="w.created_at"> · opened <When :at="w.created_at" :now="now" /></template>
            </div>
            <Created :resources="uniqueResources(w.resources)" />
          </div>
          <Tip text="Triggers stop running on it">
            <button @click="closeItem(w.key)">Close</button>
          </Tip>
        </div>
      </div>
    </template>

    <h2 class="done-title">
      <span>Done in the last 24 hours <span v-if="groups.done.length" class="count">{{ groups.done.length }}</span><span v-else class="none">Nothing</span></span>
      <RouterLink :to="{ path: '/runs', query: projectQuery }" class="all-runs">All runs</RouterLink>
    </h2>
    <Pager v-if="groups.done.length" :page="done.page" :total="groups.done.length" @update:page="goToPage">
      <div class="card table-scroll">
        <table class="done">
          <thead>
            <tr><th>Work</th><th>Status</th><th>Result</th><th>Started</th><th class="num">Duration</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in done.items" :key="r.id" @click="goTo(r.id)">
              <td class="work">
                <RouterLink class="run-title-link" :to="`/runs/${encodeURIComponent(r.id)}`" @click.stop><CutText :text="runLabel(r)" /></RouterLink>
                <div class="faint">{{ r.workflow }} · {{ r.project_name || r.project }}</div>
              </td>
              <td><StatusBadge :status="r.status" /></td>
              <td>
                {{ r.outcome ? readable(r.outcome) : r.error ? errorWords(r.error) : '' }}
                <Created :resources="r.resources" :files="r.files" />
              </td>
              <td><When :at="r.started_at ?? r.created_at" :now="now" /></td>
              <td class="num tnum">{{ took(r.started_at ?? r.created_at, r.ended_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </Pager>
    </template>
    </TabsContent>
    </TabsRoot>
  </div>
</template>

<style scoped>
.tab-body {
  margin-top: var(--space-4);
}
.done-title {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
}
.all-runs {
  font-size: var(--text-base);
  text-transform: none;
  letter-spacing: 0;
  font-weight: 400;
}
.you-title {
  color: var(--you-strong);
}
.live-title {
  color: var(--live);
}
.queued-title {
  color: var(--queued);
}
.waiting-title {
  color: var(--waiting);
}
.item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
}
/* An opened notification is tall: its badge and buttons stay by its title. */
.item:has(.item-details[data-state='open']) {
  align-items: flex-start;
}
.item > :first-child {
  flex: 0 0 auto;
  min-width: 92px;
  text-align: center;
}
.work-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-5);
}
.main {
  flex: 1;
  min-width: 0;
}
.title {
  font-weight: 600;
}
.notice-link,
.notice-link a {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  min-width: 0;
  font-size: var(--text-sm);
}
.notice-link svg {
  flex: none;
}
.icon-only {
  justify-content: center;
  width: var(--control);
  padding: 0;
}
.live-action {
  color: var(--live);
  background: var(--live-bg);
  border-color: color-mix(in srgb, var(--live) 45%, var(--live-bg));
}
.live-action:hover {
  color: var(--live);
  background: color-mix(in srgb, var(--live) 15%, var(--live-bg));
}
.queued-action {
  color: var(--queued);
  background: var(--queued-bg);
  border-color: color-mix(in srgb, var(--queued) 45%, var(--queued-bg));
}
.queued-action:hover {
  color: var(--queued);
  background: color-mix(in srgb, var(--queued) 15%, var(--queued-bg));
}
.waiting-action {
  color: var(--waiting);
  background: var(--waiting-bg);
  border-color: color-mix(in srgb, var(--waiting) 45%, var(--waiting-bg));
}
.waiting-action:hover {
  color: var(--waiting);
  background: color-mix(in srgb, var(--waiting) 15%, var(--waiting-bg));
}
.activity-row:hover,
.activity-row:focus-within {
  background: var(--hover);
}
.activity-row .title,
.notification-text {
  margin-bottom: var(--space-2);
}
.notification-text :deep(.chev) {
  order: 1;
}
.notification-text :deep(.item-trigger) {
  font-weight: 600;
}
/* A new step slides in, in the running colour, and settles to plain text. */
.step {
  width: fit-content;
  margin: 0 -2px;
  padding: 0 2px;
  border-radius: var(--radius-sm);
}
.step-enter-active {
  animation: step-in 1.6s ease-out;
}
.step-leave-active {
  transition:
    opacity 0.15s ease-in,
    transform 0.15s ease-in;
}
.step-leave-to {
  opacity: 0;
  transform: translateY(-6px);
}
@keyframes step-in {
  0% {
    opacity: 0;
    transform: translateY(6px);
    color: var(--live);
    background: var(--live-bg);
  }
  15%,
  60% {
    opacity: 1;
    transform: none;
    color: var(--live);
    background: var(--live-bg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .step-enter-active {
    animation: none;
  }
  .step-leave-active {
    transition: none;
  }
}
.done {
  width: 100%;
  border-collapse: collapse;
}
.done th {
  text-align: left;
  font-weight: 500;
  color: var(--text-2);
  padding: var(--space-3) var(--space-5);
  border-bottom: 1px solid var(--border);
}
.done td {
  padding: var(--space-3) var(--space-5);
  border-top: 1px solid var(--border);
}
.done .work {
  max-width: 360px;
}
.done tbody tr:hover td,
.done tbody tr:focus-within td {
  background: var(--hover);
  cursor: pointer;
}
.none {
  margin-left: var(--space-2);
  font-weight: 400;
  color: var(--muted);
}
.num {
  text-align: right;
}
</style>
