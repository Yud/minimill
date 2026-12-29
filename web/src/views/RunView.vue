<script setup lang="ts">
// The run view: the step rail, the run chat and the selected step's details, linked by step.
import CheckBox from '../components/CheckBox.vue'
import When from '../components/When.vue'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, runFileUrl, type RunDetail, type RunFile, type Step } from '../api'
import ChatStep from '../components/ChatStep.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import CutText from '../components/CutText.vue'
import ErrorText from '../components/ErrorText.vue'
import FileViewer from '../components/FileViewer.vue'
import ItemText from '../components/ItemText.vue'
import ResourcesCreated from '../components/ResourcesCreated.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SessionDialog from '../components/SessionDialog.vue'
import Tip from '../components/Tip.vue'
import { Copy, Download, ExternalLink } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { copyText } from '../toast'
import StatusBadge from '../components/StatusBadge.vue'
import StepDetails from '../components/StepDetails.vue'
import StepRail from '../components/StepRail.vue'
import { ended, fullDate, readable, runLabel, shortURL, shownStatus, took, usageRows, usageSummary } from '../format'
import { closedWords, itemWords } from '../home'
import { ticketSummary, useKinds } from '../kinds'
import { useLive } from '../live'
import { usePageContext } from '../chief'
import { railRows } from '../rail'
import { fileSize } from '../files'
import { createdBy } from '../resources'
import { continueTip, waitDetails, waitLinks } from '../waitWords'
import { inRepeat, runBase, runStrict, stepLabel, stepTree } from '../steps'

const props = defineProps<{ id: string }>()
// Ask Minimill knows which run is on screen.
usePageContext(() => ({ run: props.id }))
const router = useRouter()
const route = useRoute()

const detail = ref<RunDetail>()
const showSuperseded = ref(false)
// The left column's tab: the steps, or the resources or files the run
// created.
const railTab = ref('steps')
const fileList = ref<HTMLElement>()
async function showFiles() {
  railTab.value = 'files'
  await nextTick()
  fileList.value?.scrollIntoView({ block: 'start' })
}
// The file open in the viewer.
const viewing = ref<RunFile>()
const viewerOpen = computed({ get: () => !!viewing.value, set: (v) => !v && (viewing.value = undefined) })
const stepName = (id: number) => steps.value.find((s) => s.id === id)?.step_id
const openRounds = ref(new Set<string>())
const closedRounds = ref(new Set<string>())
const chosen = ref<number>()
// Wide windows show the details beside the chat; narrower ones open them
// as a drawer over it, when you choose a step.
const wide = () => typeof window === 'undefined' || !window.matchMedia || window.matchMedia('(min-width: 1100px)').matches
const detailsOpen = ref(wide())
const reading = ref<number>()
const cancelling = ref(false)
const restarting = ref(false)
const sessioning = ref(false)
const retrying = ref<Step>()
const retryOpen = computed({ get: () => !!retrying.value, set: (v) => !v && (retrying.value = undefined) })

const { error, reload } = useLive(
  async () => {
    const r = await api.run(props.id)
    detail.value = r.data
    // A failed run's item leaves Needs you once you've seen it.
    for (const it of r.data.inbox) {
      if (it.kind === 'failed' && it.status === 'open') void api.dismiss(it.id).catch(() => {})
    }
    return r.lastEvent
  },
  { run: props.id },
)

const run = computed(() => detail.value?.run)
const steps = computed(() => detail.value?.steps ?? [])
const isEnded = computed(() => !!run.value && ended(run.value.status))
const canRetry = computed(() => isEnded.value && run.value?.status !== 'succeeded')
const items = computed(() => detail.value?.inbox ?? [])
const linkedItem = computed(() => items.value.find((item) => route.hash === `#inbox-${item.id}`))
const linkedSteps = computed(() => {
  const path = new Set<number>()
  let step = steps.value.find((s) => s.id === linkedItem.value?.step)
  while (step && !path.has(step.id)) {
    path.add(step.id)
    const parent = step.parent
    step = steps.value.find((s) => s.id === parent)
  }
  return path
})
let highlightTimer: ReturnType<typeof setTimeout> | undefined
// The run's agent usage: its total in the header, every value on hover.
const usage = computed(() => usageRows(detail.value?.usage))
const usageTotal = computed(() => usage.value[0])
const usageSum = computed(() => usageSummary(detail.value?.usage))
// The event a trigger started the run on, if one did.
const startEvent = computed(() => detail.value?.started_by?.event)
// The connector is the event type's prefix; without the event, the
// trigger's, from the file.
const triggerEvent = ref('')
watch(
  () => detail.value?.started_by?.trigger,
  async (id) => {
    if (!id || startEvent.value) return
    try {
      triggerEvent.value = (await api.triggers()).data.triggers.find((t) => t.id === id)?.on.event ?? ''
    } catch {
      // the link goes to the list
    }
  },
)
const startedAt = computed(() => run.value?.started_at ?? run.value?.created_at)
const triggerWords = computed(() => startEvent.value?.type ?? (triggerEvent.value || detail.value?.started_by?.trigger))
// The trigger is edited on its connector's page; it opens in a new tab.
const triggerHref = computed(() => {
  const connector = (startEvent.value?.type ?? triggerEvent.value).split('.')[0] ?? ''
  const path = connector ? `/connectors/${encodeURIComponent(connector)}` : '/connectors'
  return router.resolve({ path, query: { project: run.value?.project } }).href
})

// The ticket's summary once a step has read it; until then, the inputs.
const kinds = useKinds()
const title = computed(() => ticketSummary(steps.value, kinds.value))
const isURL = (v: unknown): v is string => typeof v === 'string' && /^https?:\/\//.test(v)
const question = computed(() => items.value.find((i) => i.status === 'open' && i.kind !== 'failed' && i.kind !== 'notice'))
// What a route step waits for, while it waits.
const routeWait = computed(() => detail.value?.route_wait)
const routeStep = computed(() => steps.value.find((s) => s.id === routeWait.value?.step))
const markingDone = ref(false)
const base = computed(() => runBase(steps.value))
const strict = computed(() => runStrict(detail.value?.definition))
const failedStep = computed(() => steps.value.find((s) => s.id === run.value?.failed_step))
const tree = computed(() => stepTree(steps.value, showSuperseded.value))
const rows = computed(() =>
  railRows(steps.value, detail.value?.definition, { showSuperseded: showSuperseded.value, open: openRounds.value, closed: closedRounds.value }),
)
const hasSuperseded = computed(() => steps.value.some((s) => s.status === 'superseded'))

// The step in focus: the one you chose, else the one that needs you, is
// running, or failed, else the last.
const focus = computed<Step | undefined>(() => {
  const current = steps.value.filter((s) => s.status !== 'superseded')
  return (
    steps.value.find((s) => s.id === chosen.value) ??
    current.find((s) => s.status === 'waiting' && s.kind !== 'uses') ??
    [...current].reverse().find((s) => ['running', 'retrying', 'queued'].includes(s.status) && s.kind !== 'uses') ??
    failedStep.value ??
    current[current.length - 1]
  )
})

function toggleRound(key: string, collapsed: boolean) {
  const open = new Set(openRounds.value)
  const closed = new Set(closedRounds.value)
  if (collapsed) (open.delete(key), closed.add(key))
  else (closed.delete(key), open.add(key))
  openRounds.value = open
  closedRounds.value = closed
}

// The chat: follows new output while you're at the bottom; scrolling up
// stops that, and "Jump to live" brings it back.
const chat = ref<HTMLElement>()
const content = ref<HTMLElement>()
const atBottom = ref(true)
let resize: ResizeObserver | undefined

function onScroll() {
  const el = chat.value
  if (!el) return
  atBottom.value = el.scrollHeight - el.scrollTop - el.clientHeight < 80
  // The step you're reading: the innermost section at the top of the view.
  const top = el.getBoundingClientRect().top + 48
  let found: number | undefined
  for (const sec of el.querySelectorAll<HTMLElement>('[data-step]')) {
    const r = sec.getBoundingClientRect()
    if (r.top <= top && r.bottom > top) found = Number(sec.dataset.step)
  }
  reading.value = found
}
function toBottom() {
  chat.value?.scrollTo({ top: chat.value.scrollHeight })
  atBottom.value = true
}
function scrollTo(selector: string) {
  chat.value?.querySelector(selector)?.scrollIntoView({ block: 'start', behavior: 'smooth' })
}
function select(step: number) {
  chosen.value = step
  detailsOpen.value = true
  scrollTo(`#step-${step}`)
}

onMounted(() => {
  resize = new ResizeObserver(() => {
    if (atBottom.value && !isEnded.value) toBottom()
  })
})
watch(content, (el) => el && resize?.observe(el))
onUnmounted(() => {
  resize?.disconnect()
  clearTimeout(highlightTimer)
})

// On first load, a notification link takes priority over the failure or live output.
const opened = ref(false)
watch(detail, async () => {
  if (opened.value || !detail.value) return
  opened.value = true
  if (linkedItem.value) {
    showSuperseded.value = steps.value.some((s) => linkedSteps.value.has(s.id) && s.status === 'superseded')
    atBottom.value = false
  }
  await nextTick()
  const notification = linkedItem.value && chat.value?.querySelector(`#inbox-${linkedItem.value.id}`)
  if (notification) {
    notification.classList.add('inbox-highlight')
    notification.scrollIntoView({ block: 'center' })
    highlightTimer = setTimeout(() => notification.classList.remove('inbox-highlight'), 1800)
  } else if (failedStep.value) scrollTo(`#step-${failedStep.value.id}`)
  else if (!isEnded.value) toBottom()
})

function retry(step: number) {
  retrying.value = steps.value.find((x) => x.id === step)
}
const skipping = ref<Step>()
const skipOpen = computed({ get: () => !!skipping.value, set: (v) => !v && (skipping.value = undefined) })
function skip(step: number) {
  skipping.value = steps.value.find((x) => x.id === step)
}
async function doSkip() {
  await api.skipStep(props.id, skipping.value!.id)
  await reload()
}
async function doRetry() {
  await api.retry(props.id, retrying.value!.id)
  await reload()
}
// Start again: a new run with the same inputs, on the workflow and your
// settings as they are now (a retry keeps what the run started with).
async function doRestart() {
  const r = run.value!
  const { data } = await api.startRun({ project: r.project, workflow: r.workflow, inputs: r.inputs })
  await router.push(`/runs/${encodeURIComponent(data.id)}`)
}
async function doMarkDone() {
  if (!routeWait.value) return
  await api.markDone(props.id, routeWait.value)
  await reload()
}
async function doCancel() {
  await api.cancel(props.id)
  await reload()
}
</script>

<template>
  <div class="run-view">
    <p v-if="error" class="banner bad page-banner">Couldn't load the run: {{ error }}</p>
    <template v-if="run">
      <header class="top">
        <PageHeader
          class="run-header"
          :class="{ 'cut-title': !title }"
          :title="title || runLabel(run)"
          :crumbs="[
            { label: 'Runs', to: '/runs' },
            { label: run.project_name || run.project, to: { path: '/runs', query: { project: run.project } } },
            { label: run.workflow, to: { path: '/runs', query: { project: run.project, workflow: run.workflow } } },
            { label: runLabel(run) },
          ]"
        >
          <template #title><MarkdownText v-if="title" :text="title" inline /><CutText v-else :text="runLabel(run)" /></template>
          <template #after-title>
            <StatusBadge :status="shownStatus(run)" />
            <Tip :text="`Copy the run id ${run.id}`">
              <button class="icon small" aria-label="Copy the run id" @click="copyText(run.id, 'Run id copied')"><Copy :size="14" aria-hidden="true" /></button>
            </Tip>
          </template>
          <template #actions>
            <Tip text="Open Claude in the run's workspace, already knowing what the run did">
              <button @click="sessioning = true">Agent session</button>
            </Tip>
            <Tip text="The run's full history as JSON: events, steps, attempts, transcripts, logs and diffs">
              <a class="button" :href="`/api/runs/${encodeURIComponent(run.id)}/export`" download>Export</a>
            </Tip>
            <button v-if="isEnded" @click="restarting = true">Start again</button>
            <button v-if="!isEnded" class="negative" @click="cancelling = true">Cancel run</button>
          </template>
        </PageHeader>
        <p class="faint meta">
          <span v-for="(v, k) in run.inputs ?? {}" :key="k" class="part">
            <span class="emoji" aria-hidden="true">{{ k === 'ticket' ? '🎫' : '📥' }}</span><span class="label">{{ k }}</span>{{ ' ' }}
            <a v-if="isURL(v)" class="ext-link" :href="v" target="_blank" rel="noopener noreferrer"
              ><code>{{ shortURL(v) }}</code><ExternalLink :size="12" aria-hidden="true"
            /></a>
            <code v-else class="value"><CutText :text="String(v)" /></code>
          </span>
          <span v-if="base" class="part"><span class="emoji" aria-hidden="true">🌿</span><span class="label">base</span> <code>{{ base }}</code></span>
          <span v-if="detail" class="part"><span class="emoji" aria-hidden="true">{{ strict ? '🔒️' : '🔓️' }}</span><span class="label">strict mode</span> <strong>{{ strict ? 'on' : 'off' }}</strong></span>
          <span v-if="run.started_at" class="part"><span class="emoji" aria-hidden="true">⏱️</span><span class="label">{{ isEnded ? 'took' : run.route_wait ? 'open for' : 'running' }}</span> {{ took(run.started_at, run.ended_at) }}</span>
          <span v-if="run.outcome" class="part"><span class="emoji" aria-hidden="true">🏁</span><span class="label">outcome</span> <strong>{{ readable(run.outcome) }}</strong></span>
          <span v-if="usageSum" class="part" :title="usage.map((r) => `${r.label}: ${r.value}`).join('\n')">
            <span class="emoji" aria-hidden="true">🪙</span><span class="label">tokens</span> <strong>{{ usageSum.tokens }}</strong><template v-if="usageSum.cached"> · <span class="emoji" aria-hidden="true">♻️</span>read from cache {{ usageSum.cached }}</template>
          </span>
          <span v-else-if="usageTotal" class="part" :title="usage.map((r) => `${r.label}: ${r.value}`).join('\n')">
            <span class="emoji" aria-hidden="true">🪙</span><span class="label">{{ usageTotal.label.toLowerCase() }}</span> <strong>{{ usageTotal.value }}</strong>
          </span>
        </p>
        <p v-if="detail?.started_by" class="faint meta started">
          <span class="emoji" aria-hidden="true">⚡️</span>Started<template v-if="startedAt"> at {{ fullDate(startedAt) }}</template> by trigger
          <a :href="triggerHref" target="_blank" rel="noopener" class="ext-link"
            ><span class="mono">{{ triggerWords }}</span><ExternalLink :size="12" aria-hidden="true"
          /></a>
        </p>

        <ResourcesCreated :resources="run.resources" :files="run.files" :steps="steps" link-files @files="showFiles" />

        <div v-if="question" class="banner you banner-row">
          <span>
            <strong>{{ steps.find((s) => s.id === question!.step)?.step_id }} {{ question.kind === 'question' ? 'asks' : 'waits for you' }}:</strong>
            {{ itemWords(question).title }}
          </span>
          <button class="you" @click="scrollTo(`#inbox-${question.id}`)">Go to question</button>
        </div>
        <div v-else-if="routeWait && !isEnded" class="banner you banner-row route-wait">
          <div>
            <span>
              <strong v-if="routeWait.reason"><MarkdownText :text="routeWait.reason" inline /></strong>
              <strong v-else><code>{{ routeStep?.step_id }}</code> waits for events</strong>
              <template v-for="l in waitLinks(routeWait, kinds)" :key="l.href">
                · <a :href="l.href" target="_blank" rel="noopener noreferrer">{{ l.text }}</a>
              </template>
              <template v-if="routeWait.since">{{ ' · since ' }}<When :at="routeWait.since" /></template>
            </span>
            <CollapsibleRoot v-if="waitDetails(routeWait, kinds).length" class="wait-details">
              <CollapsibleTrigger class="more-trigger"><span class="chev" aria-hidden="true">▸</span> Details</CollapsibleTrigger>
              <CollapsibleContent>
                <p v-for="d in waitDetails(routeWait, kinds)" :key="d.event + (d.on ?? []).join()" class="wait-detail">
                  <template v-if="d.description">{{ d.description }} </template><code class="event">{{ d.event }}</code>
                  <template v-if="d.on?.length"> on <code v-for="o in d.on" :key="o">{{ o }}</code></template>
                  <template v-if="d.if"> if <code>{{ d.if }}</code></template>
                </p>
              </CollapsibleContent>
            </CollapsibleRoot>
          </div>
          <Tip v-if="routeWait.reason" :text="continueTip(routeWait)"><button class="positive" @click="doMarkDone">Continue anyway</button></Tip>
          <Tip v-else text="End the route step now, with the outcome marked_done"><button class="positive" @click="markingDone = true">Mark done</button></Tip>
        </div>
        <div v-else-if="run.status === 'failed'" class="banner bad banner-row">
          <span>
            <strong>Failed<template v-if="failedStep"> at {{ failedStep.step_id }}</template>:</strong>{{ ' ' }}
            <ErrorText v-if="run.error" :error="run.error" />
          </span>
          <button v-if="canRetry && failedStep && failedStep.kind !== 'prepare'" class="positive" @click="retry(failedStep.id)">Retry step</button>
        </div>
        <div v-else-if="isEnded && run.error" class="banner bad"><ErrorText :error="run.error" /></div>
      </header>

      <div class="columns" :class="{ 'with-details': detailsOpen && focus }">
        <TabsRoot v-model="railTab" class="col rail-col">
          <TabsList class="tabs rail-tabs" aria-label="Run">
            <TabsTrigger value="steps" class="tab">Steps</TabsTrigger>
            <TabsTrigger value="resources" class="tab">
              Resources<span v-if="run.resources?.length" class="count">{{ run.resources.length }}</span>
            </TabsTrigger>
            <TabsTrigger value="files" class="tab">
              Files<span v-if="run.files?.length" class="count">{{ run.files.length }}</span>
            </TabsTrigger>
          </TabsList>
          <TabsContent value="steps">
            <StepRail :rows="rows" :run="run" :selected="focus?.id" :reading="reading" @select="select" @toggle="toggleRound" />
            <CheckBox v-if="hasSuperseded" v-model="showSuperseded" class="faint superseded">Show steps replaced by a retry</CheckBox>
          </TabsContent>
          <TabsContent value="resources">
            <ul v-if="run.resources?.length" class="resources">
              <li v-for="x in run.resources" :key="x.ref || x.url">
                <a class="ext-link" :href="x.url" target="_blank" rel="noopener noreferrer">{{ x.title }}<ExternalLink :size="12" aria-hidden="true" /></a>
                <span class="faint">{{ createdBy(x, steps) }}</span>
              </li>
            </ul>
            <EmptyState v-else text="No resources created yet." />
          </TabsContent>
          <TabsContent value="files">
            <ul v-if="run.files?.length" ref="fileList" class="resources file-list">
              <li v-for="f in run.files" :key="f.id" class="file-row">
                <div class="file-info">
                  <Tip :text="f.title"><button class="quiet file-link" @click="viewing = f">{{ f.title }}</button></Tip>
                  <span class="faint">{{ stepName(f.step) ? `Created by step ${stepName(f.step)}` : 'Created by this run' }} · <span class="nowrap">{{ fileSize(f.size) }}</span></span>
                </div>
                <Tip :text="`Download ${f.name}`">
                  <a class="button icon small" :href="runFileUrl(run.id, f.id, true)" :download="f.name" :aria-label="`Download ${f.name}`"><Download :size="14" aria-hidden="true" /></a>
                </Tip>
              </li>
            </ul>
            <EmptyState v-else text="No files created yet." />
          </TabsContent>
        </TabsRoot>

        <div ref="chat" class="col chat-col" @scroll.passive="onScroll">
          <div ref="content" class="chat">
            <p v-if="!tree.length && run.waiting_for" class="faint">
              Queued: waiting for
              <RouterLink :to="`/runs/${encodeURIComponent(run.waiting_for.run)}`">{{ run.waiting_for.workflow }}</RouterLink>
              ({{ run.waiting_for.status }}) to finish. Runs on the same work item go one at a time.
            </p>
            <p v-else-if="!tree.length" class="faint">Queued: no steps have started yet.</p>
            <ChatStep v-for="n in tree" :key="n.step.id" :node="n" :run="run.id" :project="run.project" :items="items" :linked-item="linkedItem?.id" :linked-steps="linkedSteps" @answered="reload" />
            <div v-if="linkedItem && !linkedSteps.size" :id="`inbox-${linkedItem.id}`" class="card linked-notice">
              <ItemText :item="linkedItem" />
              <span class="faint">{{ closedWords(linkedItem) }}</span>
            </div>
            <p v-if="isEnded" class="end faint">
              Run {{ readable(run.status).toLowerCase() }}<template v-if="run.ended_at">{{ ' ' }}<When :at="run.ended_at" /></template>
            </p>
          </div>
          <button v-if="!atBottom && !isEnded" class="jump" @click="toBottom">Jump to live ↓</button>
        </div>

        <div v-if="detailsOpen && focus" class="col details-col">
          <StepDetails :key="focus.id" :run="run.id" :step="focus" :can-retry="canRetry" :definition="detail?.definition" :versions="detail?.versions" @close="detailsOpen = false" @retry="retry" @skip="skip" />
        </div>
      </div>

      <ConfirmDialog v-model:open="cancelling" title="Cancel this run?" confirm-label="Cancel run" cancel-label="Keep running" danger :action="doCancel">
        <ul>
          <li>The step running now is stopped, and nothing after it runs.</li>
          <li>The workspace stays as it is, so you can look at it or retry from a step later.</li>
        </ul>
      </ConfirmDialog>
      <ConfirmDialog v-model:open="markingDone" :title="`End ${routeStep?.step_id ?? 'the route step'} now?`" confirm-label="Mark done" cancel-label="Keep waiting" :action="doMarkDone">
        <ul>
          <li>It stops waiting for events and ends with the outcome <code>marked_done</code>.</li>
          <li>The run goes on with the steps after it, which can check that outcome.</li>
        </ul>
      </ConfirmDialog>
      <SessionDialog v-model:open="sessioning" :run="run.id" />
      <FileViewer v-model:open="viewerOpen" :run="run.id" :file="viewing" :step="viewing && stepName(viewing.step)" />
      <ConfirmDialog v-model:open="restarting" :title="`Start ${run.workflow} again?`" confirm-label="Start again" cancel-label="Don't" :action="doRestart">
        <ul>
          <li>A new run, with the same inputs, from the start.</li>
          <li>It uses the workflow and your settings as they are now, so it picks up fixes made since this run started; a retry from a step keeps what this run started with.</li>
          <li>Advanced settings you changed on the start form for this run aren't carried over.</li>
        </ul>
      </ConfirmDialog>
      <ConfirmDialog v-model:open="skipOpen" :title="`Skip ${skipping ? stepLabel(skipping) : 'this step'}?`" confirm-label="Skip step" cancel-label="Keep running" :action="doSkip">
        <ul>
          <li>The step is stopped, and the run goes on without its result. A later step that needs the result can fail.</li>
          <li>Files it changed so far are kept.</li>
          <li v-if="inRepeat(skipping, steps)">It's part of a repeat: the rest of the repeat is skipped too.</li>
        </ul>
      </ConfirmDialog>
      <ConfirmDialog v-model:open="retryOpen" :title="`Retry ${retrying?.step_id ?? 'this step'}?`" confirm-label="Retry" cancel-label="Don't retry" :action="doRetry">
        <ul>
          <li><code>{{ retrying?.step_id }}</code> and every step after it run again, in this same run.</li>
          <li>Earlier steps keep their results, and the workspace goes back to how it was when <code>{{ retrying?.step_id }}</code> started.</li>
          <li>The steps it replaces stay in the history, hidden unless you ask for them.</li>
        </ul>
      </ConfirmDialog>
    </template>
  </div>
</template>

<style scoped>
.run-view {
  height: calc(100vh - var(--mobile-bar-h));
  display: flex;
  flex-direction: column;
}
.page-banner {
  margin: var(--space-5);
}
.top {
  padding: var(--space-4) var(--space-8) var(--space-3);
  border-bottom: 1px solid var(--border);
  background: var(--surface);
}
.run-header {
  margin-bottom: 0;
}
/* A run's name stays on one line, beside the actions. */
.cut-title :deep(.title-line) {
  flex: 1 1 320px;
  flex-wrap: nowrap;
}
.cut-title :deep(h1) {
  min-width: 0;
}
.meta {
  margin: var(--space-1) 0 0;
}
/* An input can be any text: one line of it here. */
.value {
  display: inline-block;
  max-width: min(100%, 48ch);
  vertical-align: bottom;
}
.wait-details {
  margin-top: var(--space-1);
}
.more-trigger {
  background: none;
  border: 0;
  padding: 0;
  color: var(--text-2);
  font-size: var(--text-sm);
  cursor: pointer;
}
.wait-detail {
  margin: var(--space-1) 0 0;
  font-size: var(--text-sm);
}
.banner-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: var(--space-3);
  margin-bottom: 0;
}
.columns {
  position: relative;
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
}
.columns.with-details {
  grid-template-columns: 280px minmax(0, 1fr) minmax(320px, 400px);
}
.col {
  overflow-y: auto;
  min-height: 0;
}
.rail-col {
  border-right: 1px solid var(--border);
  background: var(--sidebar);
}
.meta .part + .part::before {
  content: '·';
  margin: 0 var(--space-1);
}
.meta .emoji {
  margin-right: var(--space-2);
}
/* The line starts with a capital, whichever part comes first. */
.meta .part:first-child .label {
  display: inline-block;
}
.meta .part:first-child .label::first-letter {
  text-transform: uppercase;
}
.ext-link {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.rail-tabs {
  position: sticky;
  top: 0;
  z-index: 1;
  padding: 0 var(--space-3);
  background: var(--sidebar);
}
.resources {
  list-style: none;
  margin: 0;
  padding: var(--space-4) var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.resources li {
  display: flex;
  flex-direction: column;
  font-size: var(--text-sm);
}
.resources li.file-row {
  flex-direction: row;
  align-items: center;
  gap: var(--space-2);
}
.file-list {
  scroll-margin-top: var(--control-lg);
}
.linked-notice {
  padding: var(--space-3) var(--space-4);
}
.chat :deep([id^='inbox-']) {
  scroll-margin-top: var(--space-3);
  outline: 2px solid transparent;
  outline-offset: 2px;
}
.chat :deep(.inbox-highlight) {
  outline-color: var(--accent);
}
@media (prefers-reduced-motion: no-preference) {
  .chat :deep([id^='inbox-']) {
    transition: outline-color 0.25s;
  }
}
.file-info {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-width: 0;
}
.file-link {
  display: block;
  max-width: 100%;
  height: auto;
  padding: 0;
  overflow: hidden;
  color: var(--link);
  font-size: inherit;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.file-row .button.icon {
  flex: none;
}
.nowrap {
  white-space: nowrap;
}
.superseded {
  display: flex;
  padding: 0 var(--space-5) var(--space-4);
}
.chat-col {
  position: relative;
}
.chat {
  max-width: 860px;
  padding: var(--space-2) var(--space-8) var(--space-10);
}
.end {
  text-align: center;
  margin-top: var(--space-6);
}
.jump {
  position: sticky;
  bottom: 16px;
  left: 50%;
  transform: translateX(-50%);
  box-shadow: var(--shadow-sm);
}
.details-col {
  border-left: 1px solid var(--border);
  background: var(--sidebar);
}
/* Below 1100 px the details are a drawer over the chat, so the chat keeps
   its room; on a phone the steps sit above the chat. */
@media (max-width: 1099px) {
  .columns,
  .columns.with-details {
    grid-template-columns: 240px minmax(0, 1fr);
  }
  .details-col {
    position: absolute;
    top: 0;
    right: 0;
    bottom: 0;
    width: min(400px, 92%);
    z-index: 10;
    box-shadow: var(--shadow-md);
  }
}
@media (max-width: 767px) {
  .run-view {
    height: auto;
  }
  .top {
    padding: var(--space-3) var(--space-4);
  }
  .columns,
  .columns.with-details {
    display: block;
  }
  .rail-col {
    max-height: 40vh;
    border-right: none;
    border-bottom: 1px solid var(--border);
  }
  .chat {
    padding: var(--space-2) var(--space-4) var(--space-8);
  }
  .details-col {
    position: fixed;
    inset: auto 0 0 0;
    width: auto;
    max-height: 70vh;
    z-index: 20;
    box-shadow: var(--shadow-lg);
  }
}
</style>
