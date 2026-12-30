<script setup lang="ts">
// One connector: its login,
// with a form to set it up that writes the connectors part of the
// project's settings; its events, each with its fields, an example and its
// triggers; and the recent events with what each trigger did. It opens for
// a connector the project doesn't get yet too, with the form open. A new or
// changed custom connector shows its diff since the version you accepted,
// to approve; a project's own connector can be shared with all projects,
// and a custom one deleted.
import When from '../components/When.vue'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, SwitchRoot, SwitchThumb } from 'reka-ui'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useKept } from '../kept'
import { currentProject, includesProject, knownProjects, pickProject, projectName, setCurrentProject, startProject } from '../project'
import { api, ApiError, type ProjectConnector, type ConnectorDetail, type ConnectorEvent, type Decision, type EventInfo, type Problem, type ProjectSettings, type TestResult, type Trigger } from '../api'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import DiffView from '../components/DiffView.vue'
import { availabilityWords, deletable, deleteWords, typeWords, waitsForApproval } from '../connectorOrigin'
import ConnectorCard from '../components/ConnectorCard.vue'
import StatusBadge from '../components/StatusBadge.vue'
import CurrentDialog from '../components/CurrentDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import Pager from '../components/Pager.vue'
import { pageSize } from '../pages'
import RowActions from '../components/RowActions.vue'
import Tip from '../components/Tip.vue'
import { FlaskConical, Pencil, Plus, Trash2 } from 'lucide-vue-next'
import FieldTable from '../components/FieldTable.vue'
import { exampleFrom } from '../schema'
import TriggerDialog from '../components/TriggerDialog.vue'
import { connectorForms, connectorProblems, credentialWords, docWithConnectors, needsLogin, saveConnectors, type ConnectorForm } from '../settings'
import { toast } from '../toast'
import { checkLogin, forgetLogin, lastLogin } from '../loginCheck'
import { connectorLabel, eventNoun, eventSource, kindOf, loadKinds, useKinds } from '../kinds'
import { byLink, canTrigger, everyWords, filterWords, loginSource, newTrigger, relative, repeatQuestion, repeatWords, ticketWords } from '../triggers'

const props = defineProps<{ name: string }>()
const route = useRoute()
const router = useRouter()
/** The project you're working on: the page shows its login, triggers and events. */
const project = ref(startProject(route.query.project))
const about = () => `${project.value}/${props.name}`

const detail = useKept<ConnectorDetail | undefined>('connector', undefined, about)
/** A connector with no events has no triggers and no polling: the page shows what agents can do with it. */
const eventless = computed(() => !!detail.value && detail.value.events.length === 0)
const triggers = useKept<Trigger[]>('connector.triggers', [], about)
const allTriggers = useKept<Trigger[]>('triggers', [])
const version = ref('')
/** The project's settings: its own file, and what applies to it. */
const ps = useKept<ProjectSettings | undefined>('settings', undefined, () => project.value)
/** The credential the project's settings resolve to for this connector. */
const credential = computed(() => ps.value?.effective?.connectors?.[props.name]?.credential)
const events = useKept<(ConnectorEvent & { decisions: Decision[] })[]>('connector.events', [], about)
const error = ref<string>()
const notice = ref<string>()
const now = ref(Date.now())
const kinds = useKinds()
const eventPage = ref(1)
const eventTotal = useKept('connector.eventTotal', 0, about)
const eventsError = ref<string>()
let eventRequest = 0

async function loadEvents(page: number) {
  if (!project.value || eventless.value) return
  const request = ++eventRequest
  try {
    const { data } = await api.connectorEvents({ connector: props.name, project: project.value, limit: pageSize, page })
    if (request !== eventRequest) return
    events.value = data.events
    eventTotal.value = data.total ?? 0
    eventPage.value = data.page ?? page
    eventsError.value = undefined
  } catch (e) {
    if (request === eventRequest) eventsError.value = e instanceof Error ? e.message : String(e)
  }
}

async function load() {
  try {
    // Projects too, for their ids: the connector lists them by name.
    // The kinds too: the form is built from the connector's manifest.
    // A custom connector never accepted has no detail yet: only its approval.
    const [d, ts, prs] = await Promise.all([
      api.connector(props.name, project.value || currentProject.value || undefined).catch((e: unknown) => (e instanceof Error ? e : new Error(String(e)))),
      api.triggers(),
      api.projects(),
      loadKinds(),
    ])
    project.value = pickProject(project.value, currentProject.value, prs.data)
    setCurrentProject(project.value)
    if (project.value && route.query.project !== project.value) void router.replace({ query: { ...route.query, project: project.value } })
    await loadOrigin()
    if (d instanceof Error) {
      if (origin.value && !origin.value.accepted) {
        detail.value = undefined
        error.value = undefined
        return
      }
      throw d
    }
    detail.value = d.data.connector
    // While the form is open it keeps the file it started from, so saving
    // still refuses a file changed elsewhere.
    if (project.value && !setupOpen.value) {
      fillSettings((await api.projectSettings(project.value)).data)
      // Not on for this project: the form starts open.
      if (first && !scopes.value.length) openSetup()
    }
    first = false
    triggers.value = d.data.triggers
    allTriggers.value = ts.data.triggers
    version.value = ts.data.version
    await loadEvents(eventPage.value)
    error.value = undefined
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
  now.value = Date.now()
}
let first = true

// Where it comes from, and a change waiting for approval.
const origin = useKept<ProjectConnector | undefined>('connector.origin', undefined, about)
const patch = ref<string>()
const approveError = ref<string>()
const approving = ref(false)
/** You chose to keep the accepted version, for now. */
const keptOld = ref<string>()
const waiting = computed(() => waitsForApproval(origin.value) && keptOld.value !== origin.value?.current)
const approvalErrors = computed(() => (origin.value?.problems ?? []).filter((p) => !p.Warning))

async function loadOrigin() {
  if (!project.value) return
  try {
    const next = (await api.projectConnectors(project.value)).data.connectors.find((c) => c.name === props.name)
    const changed = next?.current !== origin.value?.current
    origin.value = next
    if (waitsForApproval(next) && (changed || patch.value === undefined)) {
      patch.value = (await api.changeDiff(project.value, { kind: 'connector', name: props.name })).data.patch
    }
  } catch {
    // the page shows the connector without where it comes from
  }
}

async function approve() {
  if (!origin.value) return
  approving.value = true
  approveError.value = undefined
  try {
    await api.accept(project.value, { kind: 'connector', name: props.name, current: origin.value.current })
    toast('Approved', 'ok')
    patch.value = undefined
    await load()
  } catch (e) {
    approveError.value = e instanceof Error ? e.message : String(e)
    if (e instanceof ApiError && e.status === 409) await loadOrigin()
  } finally {
    approving.value = false
  }
}

const sharing = ref(false)
async function share() {
  sharing.value = true
  try {
    origin.value = (await api.shareConnector(project.value, props.name)).data
    toast('Shared with all projects', 'ok')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    sharing.value = false
  }
}

// Deleting a custom connector: its folder and accepted version. A shared
// project connector's global copy then applies, so the page stays.
const removeOpen = ref(false)
async function removeConnector() {
  const was = origin.value
  await api.deleteConnector(project.value, props.name)
  toast('Deleted', 'ok')
  if (was?.origin === 'project' && was.also_global) {
    patch.value = undefined
    await load()
  } else void router.push({ path: '/connectors', query: { project: project.value } })
}

// The form that sets the connector up, in place under Login.
const kind = computed(() => kindOf(kinds.value, props.name))
const form = ref<ConnectorForm>()
const setupOpen = ref(false)
const saving = ref(false)
const saveError = ref<string>()
const saveProblems = ref<Problem[]>([])
const stale = ref(false)
const settings = computed(() => ps.value?.settings ?? {})
const forms = computed(() => (form.value ? { [props.name]: form.value } : {}))
const formKinds = computed(() => (kind.value ? [kind.value] : []))
const invalid = computed(() => connectorProblems(forms.value, formKinds.value))
const dirty = computed(
  () => !!form.value && (JSON.stringify(docWithConnectors(settings.value, forms.value, formKinds.value)) !== JSON.stringify(settings.value) || !!form.value.token.trim()),
)
/** Where the login comes from when this project's settings don't set it: a folder, '/' for your settings. */
const inherited = computed(() => (settings.value.connectors?.[props.name] ? undefined : ps.value?.effective?.connectors?.[props.name]?.scope))

function fillSettings(next: ProjectSettings) {
  ps.value = next
  if (kind.value) form.value = connectorForms(next.settings, [kind.value])[props.name]
}

function openSetup() {
  if (!ps.value || !kind.value) return
  fillSettings(ps.value)
  // Saving the form turns the connector on.
  if (form.value) form.value.enabled = true
  saveError.value = undefined
  saveProblems.value = []
  stale.value = false
  setupOpen.value = true
}

async function reloadSetup() {
  fillSettings((await api.projectSettings(project.value)).data)
  if (form.value) form.value.enabled = true
  stale.value = false
  saveError.value = undefined
}

function cancelSetup() {
  setupOpen.value = false
  if (ps.value) fillSettings(ps.value)
}

async function saveSetup() {
  if (!form.value || !kind.value) return
  saving.value = true
  saveError.value = undefined
  saveProblems.value = []
  stale.value = false
  try {
    fillSettings(await saveConnectors(project.value, settings.value, forms.value, formKinds.value, ps.value?.hash))
    setupOpen.value = false
    forgetLogin(project.value, props.name)
    health.value = undefined
    toast('Saved', 'ok')
    await load()
    void checkHealth()
  } catch (e) {
    saveError.value = e instanceof Error ? e.message : String(e)
    if (e instanceof ApiError) {
      saveProblems.value = e.problems
      stale.value = e.status === 409
    }
  } finally {
    saving.value = false
  }
}

// The login check, as on the Connectors page: the Connected badge.
const health = ref<TestResult>()
const checking = ref(false)
async function checkHealth() {
  health.value = undefined
  if (!project.value || !ps.value?.effective?.connectors?.[props.name]) return
  health.value = lastLogin(project.value, props.name)
  checking.value = true
  health.value = await checkLogin(project.value, props.name)
  checking.value = false
}

/** The project, for the trigger form: a new trigger runs on it. */
const projects = computed(() => (project.value ? [{ id: project.value, name: projectName(project.value, knownProjects.value) }] : []))
/** The login this project uses: one scope (its settings or a folder config). */
const scopes = computed(() => (detail.value?.scopes ?? []).filter((s) => includesProject(s.projects, project.value)))
/** The project's folder: a login whose scope it is comes from the project's own settings. */
const projectPath = computed(() => knownProjects.value.find((p) => p.id === project.value)?.path)
const others = (refs: string[]) => refs.filter((r) => !includesProject([r], project.value)).map((r) => projectName(r))
// An event's triggers on this project: on its own type, or on the
// interface event it implements (which any connector implementing it reports).
const triggersOn = (e: EventInfo) =>
  triggers.value.filter((t) => t.project === project.value && (t.on.event === e.type || (!!e.interface && t.on.event === e.interface)))
const byId = computed(() => new Map(allTriggers.value.map((t) => [t.id, t])))
const open = ref<Record<string, boolean>>({})

// Poll now, then look again once the poll has had time to finish.
const polling = ref(false)
async function pollNow() {
  polling.value = true
  try {
    await api.pollConnector(props.name)
    setTimeout(async () => {
      await load()
      polling.value = false
    }, 3000)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    polling.value = false
  }
}

// The form.
const editing = ref<{ event: EventInfo; trigger: Trigger; testing?: boolean }>()
const formOpen = computed({ get: () => !!editing.value, set: (v) => !v && (editing.value = undefined) })
// A new trigger names the interface's event when there is one, so it keeps
// working with another tracker or code host; the form can narrow it.
const add = (e: EventInfo) => (editing.value = { event: e, trigger: newTrigger(e.interface ?? e.type, e.resource, e.no_key) })
const edit = (e: EventInfo, t: Trigger, testing = false) => (editing.value = { event: e, trigger: t, testing })
async function saved(v: string, t: Trigger, created: boolean) {
  version.value = v
  notice.value = undefined
  await load()
  // A new trigger is on: offer the tickets that already match. One on
  // PRs has none to offer: it waits for the PR's next event.
  if (created && t.enabled && !byLink(t)) current.value = { trigger: t, mode: 'added' }
}

// Turning one on, or one just added: the tickets that match now, to tick.
const current = ref<{ trigger: Trigger; mode: 'enable' | 'added' }>()
const currentOpen = computed({ get: () => !!current.value, set: (v) => !v && (current.value = undefined) })
async function currentDone(v?: string) {
  if (v) version.value = v
  await load()
}

async function toggle(t: Trigger, enabled: boolean) {
  if (enabled && !byLink(t)) {
    current.value = { trigger: t, mode: 'enable' }
    return
  }
  try {
    const r = await api.enableTrigger(t.id, enabled, version.value)
    version.value = r.data.version
    await load()
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) {
      notice.value = 'The triggers changed somewhere else; they are loaded again.'
      await load()
    } else error.value = e instanceof Error ? e.message : String(e)
  }
}

const deleting = ref<Trigger>()
const deleteOpen = computed({ get: () => !!deleting.value, set: (v) => !v && (deleting.value = undefined) })
async function doDelete() {
  try {
    await api.deleteTrigger(deleting.value!.id, version.value)
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) {
      await load()
      throw new Error('The triggers changed somewhere else; they are loaded again. Try again.')
    }
    throw e
  }
  await load()
}

function triggerName(id: string): string {
  const t = byId.value.get(id)
  return t ? `${t.workflow} on ${t.project_name || t.project}` : id
}
/** Actions, then reads, for the Actions and reads section. */
const operations = computed(() => [
  ...(detail.value?.actions ?? []).map((o) => ({ ...o, kind: 'action' as const, key: `action:${o.name}` })),
  ...(detail.value?.reads ?? []).map((o) => ({ ...o, kind: 'read' as const, key: `read:${o.name}` })),
])
const exampleOf = (e: EventInfo) => (e.latest ? e.latest.payload : e.example)

let timer: ReturnType<typeof setInterval> | undefined
const onFocus = () => void load()
onMounted(async () => {
  await load()
  void checkHealth()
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
    <PageHeader
      :title="connectorLabel(kinds, name)"
      :project="project ? projectName(project) : undefined"
      :crumbs="[{ label: 'Connectors', to: { path: '/connectors', query: { project } } }, { label: connectorLabel(kinds, name) }]"
    >
      <template #actions>
        <Tip v-if="origin?.origin === 'project'" :text="waitsForApproval(origin) ? 'Approve its changes first' : undefined">
          <span>
            <button :disabled="sharing || waitsForApproval(origin)" @click="share">
              {{ sharing ? 'Sharing…' : 'Share this connector with other projects' }}
            </button>
          </span>
        </Tip>
        <button v-if="deletable(origin)" class="negative" @click="removeOpen = true">Delete</button>
        <Tip v-if="!eventless" :text="scopes.some((s) => s.poll) ? undefined : 'Nothing to poll: no trigger needs it'">
          <span>
            <button :disabled="polling || !scopes.some((s) => s.poll)" @click="pollNow">
              {{ polling ? 'Polling…' : 'Poll now' }}
            </button>
          </span>
        </Tip>
      </template>
      <template v-if="detail || origin" #meta>
        <template v-if="detail">Version {{ detail.version }}</template>
        <template v-if="origin">
          <template v-if="detail"> · </template>Type: {{ typeWords(origin) }} · Availability: {{ availabilityWords(origin) }}<template v-if="origin.origin === 'project' && origin.also_global">
            · A copy is shared with all projects</template>
        </template>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">{{ error }}</p>
    <p v-if="notice" class="banner you">{{ notice }}</p>

    <section v-if="origin && waiting" class="card approval">
      <div class="row approval-head">
        <StatusBadge status="waiting" label="Waiting for approval" />
        <span class="faint mono path">{{ origin.path }}</span>
      </div>
      <div class="row">
        <ul v-if="approvalErrors.length" class="problems">
          <li v-for="(p, i) in approvalErrors" :key="i" class="error">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
        </ul>
        <p v-if="approveError" class="error">{{ approveError }}</p>
        <h3>{{ origin.accepted ? 'Changes since the accepted version' : 'Files' }}</h3>
        <DiffView v-if="patch !== undefined" :patch="patch" />
        <p v-else class="faint">Loading the diff…</p>
        <div class="approval-actions">
          <Tip :text="approvalErrors.length ? 'Fix its problems first' : undefined">
            <span class="tip-wrap">
              <button class="positive" :disabled="approving || approvalErrors.length > 0" @click="approve">
                {{ approving ? 'Approving…' : 'Approve' }}
              </button>
            </span>
          </Tip>
          <button v-if="origin.accepted" :disabled="approving" @click="keptOld = origin.current">Keep old</button>
        </div>
      </div>
    </section>

    <template v-if="detail">
      <CollapsibleRoot v-model:open="setupOpen" class="card scopes">
        <dl v-for="(s, i) in scopes" :key="s.scope" class="row scope">
          <dt>Login</dt>
          <dd class="login">
            <div>
              {{ credentialWords(credential, kind) }}
              <span v-if="loginSource(s.scope, projectPath)" class="faint"> · {{ loginSource(s.scope, projectPath) }}</span>
              <span v-if="others(s.projects).length" class="faint"> · shared with {{ others(s.projects).join(', ') }}</span>
              <StatusBadge v-if="health?.ok" status="succeeded" :label="needsLogin(kind) ? 'Connected' : 'Working'" class="login-badge" />
              <Tip v-else-if="health" :text="health.error">
                <span class="login-badge"><StatusBadge status="failed" :label="needsLogin(kind) ? `Can't log in` : 'Test failed'" /></span>
              </Tip>
              <StatusBadge v-else-if="checking" status="checking" label="Checking…" class="login-badge" />
            </div>
            <Tip v-if="i === 0 && !setupOpen" text="Edit">
              <button class="you icon-only" aria-label="Edit login" :disabled="!form" @click="openSetup"><Pencil :size="16" aria-hidden="true" /></button>
            </Tip>
          </dd>
          <dt v-if="!eventless">Polling</dt>
          <dd v-if="!eventless">
            <template v-if="!s.poll">Not polled: no trigger needs it</template>
            <span v-else-if="s.poll.last_error" class="error">Poll failed: {{ s.poll.last_error }} · next {{ relative(s.poll.next_poll, now) }}</span>
            <template v-else-if="s.poll.last_poll">Polled {{ relative(s.poll.last_poll, now) }} · every {{ everyWords(s.poll.every_seconds) }}</template>
            <template v-else>First poll {{ relative(s.poll.next_poll, now) }}</template>
            <div v-for="r in s.poll?.rejected ?? []" :key="r" class="error small">Dropped, it breaks the connector's contract: {{ r }}</div>
          </dd>
        </dl>
        <dl v-if="!scopes.length" class="row scope">
          <dt>Login</dt>
          <dd class="login">
            <div>Not set up</div>
            <Tip v-if="!setupOpen" text="Edit">
              <button class="you icon-only" aria-label="Edit login" :disabled="!form" @click="openSetup"><Pencil :size="16" aria-hidden="true" /></button>
            </Tip>
          </dd>
        </dl>
        <CollapsibleContent v-if="form && kind" class="row setup">
          <div v-if="saveError || saveProblems.length" class="banner bad">
            <p v-if="saveError">{{ saveError }}</p>
            <ul v-if="saveProblems.length" class="problems">
              <li v-for="(p, j) in saveProblems" :key="j">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
            </ul>
            <p v-if="stale">The file changed since you opened it. <button class="link" @click="reloadSetup">Reload</button></p>
          </div>
          <ConnectorCard
            :key="`${project}/${name}`"
            :project="project"
            :kind="kind"
            :form="form"
            :saved="!!settings.connectors?.[name]"
            :inherited="inherited"
            :testable="!!ps?.effective?.connectors?.[name]"
            :untestable="ps?.effective?.connectors?.[name] && dirty ? 'Save first' : undefined"
            :problems="invalid"
          />
          <div class="setup-actions">
            <Tip :text="Object.keys(invalid).length ? 'Fix the fields marked in red first' : !dirty ? 'Nothing to save' : undefined">
              <span class="tip-wrap">
                <button class="positive" :disabled="!dirty || saving || Object.keys(invalid).length > 0" @click="saveSetup">
                  {{ saving ? 'Saving…' : 'Save' }}
                </button>
              </span>
            </Tip>
            <button :disabled="saving" @click="cancelSetup">Cancel</button>
          </div>
        </CollapsibleContent>
      </CollapsibleRoot>

      <h2 v-if="!eventless">Events</h2>
      <div v-if="!eventless" class="card">
        <CollapsibleRoot
          v-for="e in detail.events"
          :key="e.type"
          class="row event"
          :open="!!open[e.type]"
          @update:open="(v: boolean) => (open[e.type] = v)"
        >
          <div class="event-row">
            <CollapsibleTrigger class="event-head">
              <span class="chev" aria-hidden="true">▸</span>
              <span class="event-name">
                <span class="mono type">{{ e.type }}</span>
                <span v-if="e.description" class="faint small">{{ e.description }}</span>
              </span>
              <span class="faint trigger-count" :class="{ some: triggersOn(e).length }">{{ triggersOn(e).length ? `${triggersOn(e).length} ${triggersOn(e).length === 1 ? 'trigger' : 'triggers'}` : 'no triggers' }}</span>
            </CollapsibleTrigger>
            <Tip :text="canTrigger(e) ? 'Add trigger' : `Triggers can't use this event yet`">
              <span class="tip-wrap">
                <button class="tint tint-ok icon-only" :aria-label="`Add trigger: ${e.type}`" :disabled="!canTrigger(e) || !projects.length" @click="add(e)"><Plus :size="16" aria-hidden="true" /></button>
              </span>
            </Tip>
          </div>
          <CollapsibleContent class="event-body">
            <h3 v-if="triggersOn(e).length || !canTrigger(e)">Triggers</h3>
            <section v-if="triggersOn(e).length || !canTrigger(e)" class="sub">
              <p v-if="!canTrigger(e)" class="you">Triggers can't use this event yet: no query reports it.</p>
              <div v-for="t in triggersOn(e)" :key="t.id" class="trigger">
                <SwitchRoot
                  :model-value="t.enabled"
                  class="switch"
                  :aria-label="t.enabled ? 'On: turn it off' : 'Off: turn it on'"
                  :title="t.enabled ? 'On: turn it off' : 'Off: turn it on'"
                  @update:model-value="(v: boolean) => toggle(t, v)"
                >
                  <SwitchThumb class="thumb" />
                </SwitchRoot>
                <div class="what">
                  <div>
                    <RouterLink :to="{ path: '/workflows/edit', query: { project: t.project, name: t.workflow } }">{{ t.workflow }}</RouterLink>
                    <span class="faint"> on {{ t.project_name || t.project }}</span>
                    <span v-if="!e.resource && e.no_key && !t.work_item.key" class="faint"> · Every event starts a run</span>
                    <span v-else class="faint"> · {{ repeatQuestion(byLink(t) ? 'ticket' : eventNoun(kinds, t.on.event)) }}: {{ repeatWords(t.repeat) }}</span>
                    <span v-if="t.on.event !== e.type" class="faint small"> · from {{ eventSource(kinds, t.on.event) }}</span>
                    <span v-if="!t.enabled" class="off">Off</span>
                  </div>
                  <div v-if="t.on.if" class="faint small">if <span class="mono">{{ filterWords(t.on.if) }}</span></div>
                  <div v-for="(v, k) in t.on.with" :key="k" class="faint small">
                    {{ k }}: <span class="mono">{{ v }}</span>
                  </div>
                  <div v-if="t.broken" class="error small">{{ t.broken }}</div>
                </div>
                <RowActions
                  inline
                  :label="t.workflow"
                  :items="[
                    { label: 'Edit', icon: Pencil, look: 'you', onSelect: () => edit(e, t) },
                    { label: 'Test', icon: FlaskConical, look: 'tint tint-queued', onSelect: () => edit(e, t, true) },
                    { label: 'Delete', icon: Trash2, danger: true, onSelect: () => (deleting = t) },
                  ]"
                />
              </div>
            </section>
            <h3>Manifest</h3>
            <section class="sub">
              <h4>Payload</h4>
              <FieldTable :schema="e.payload_schema" empty="No fields." />
              <pre v-if="exampleOf(e)" class="example mono">{{ JSON.stringify(exampleOf(e), null, 2) }}</pre>
            </section>
          </CollapsibleContent>
        </CollapsibleRoot>
      </div>

      <h2>Actions and reads</h2>
      <div class="card">
        <p v-if="!operations.length" class="empty">{{ connectorLabel(kinds, name) }} offers no actions or reads.</p>
        <CollapsibleRoot
          v-for="op in operations"
          :key="op.key"
          class="row event"
          :open="!!open[op.key]"
          @update:open="(v: boolean) => (open[op.key] = v)"
        >
          <CollapsibleTrigger class="event-head">
            <span class="chev" aria-hidden="true">▸</span>
            <span class="mono type">{{ name }}.{{ op.name }}</span>
            <span v-if="op.kind === 'read'" class="kind">Read</span>
            <span v-else class="kind">Action</span>
          </CollapsibleTrigger>
          <CollapsibleContent class="event-body">
            <h3>Manifest</h3>
            <section class="sub">
              <p v-if="op.description">{{ op.description }}</p>
              <h4>Payload</h4>
              <FieldTable :schema="op.input_schema" show-required empty="No fields." />
              <pre v-if="op.input_schema" class="example mono">{{ JSON.stringify(exampleFrom(op.input_schema), null, 2) }}</pre>
              <h4>Response</h4>
              <FieldTable :schema="op.output_schema" empty="No fields." />
              <pre v-if="op.output_schema" class="example mono">{{ JSON.stringify(exampleFrom(op.output_schema), null, 2) }}</pre>
            </section>
          </CollapsibleContent>
        </CollapsibleRoot>
      </div>

      <h2 v-if="!eventless">Recent events</h2>
      <p v-if="!eventless && eventsError" class="error">{{ eventsError }}</p>
      <Pager v-if="!eventless" :page="eventPage" :total="eventTotal" @update:page="loadEvents">
        <div class="card">
          <p v-if="!eventsError && !events.length" class="empty">No events yet. Events are polled for while a trigger needs them.</p>
          <div v-for="ev in events" :key="`${ev.scope}|${ev.id}`" class="row ev">
            <span class="when faint"><When :at="ev.occurred_at || ev.received_at" /></span>
            <span class="mono type">{{ ev.type }}</span>
            <span class="ticket">{{ ticketWords(ev.payload) || ev.resource }}</span>
            <div class="decisions">
              <span v-if="!ev.decisions.length" class="faint">no trigger</span>
              <div v-for="d in ev.decisions" :key="d.trigger">
                <template v-if="d.outcome === 'started'">
                  → started <RouterLink :to="`/runs/${d.run}`" class="mono">{{ d.run }}</RouterLink>
                </template>
                <template v-else-if="d.outcome === 'delivered'">
                  → delivered to <RouterLink :to="`/runs/${d.run}`" class="mono">{{ d.run }}</RouterLink>, which waits for it
                </template>
                <span v-else class="faint">→ {{ d.outcome }}{{ d.reason ? `: ${d.reason}` : '' }}</span>
                <span v-if="d.outcome !== 'delivered'" class="faint small"> ({{ triggerName(d.trigger) }})</span>
              </div>
            </div>
          </div>
        </div>
      </Pager>
    </template>

    <TriggerDialog
      v-if="editing && detail"
      v-model:open="formOpen"
      :connector="name"
      :event="editing.event"
      :trigger="editing.trigger"
      :projects="projects"
      :version="version"
      :testing="editing.testing"
      @saved="saved"
      @conflict="load"
    />

    <CurrentDialog
      v-if="current"
      v-model:open="currentOpen"
      :trigger="current.trigger"
      :mode="current.mode"
      :noun="eventNoun(kinds, current.trigger.on.event)"
      :version="version"
      @done="currentDone"
    />

    <ConfirmDialog v-if="origin" v-model:open="removeOpen" :title="`Delete ${connectorLabel(kinds, name)}?`" confirm-label="Delete" cancel-label="Keep it" danger :action="removeConnector">
      <p>
        This deletes <span class="mono">{{ origin.path }}</span>. {{ deleteWords(origin) }}
      </p>
      <p>Settings that use it stay, and show that it isn't found. Saved tokens aren't deleted.</p>
    </ConfirmDialog>

    <ConfirmDialog v-model:open="deleteOpen" :title="`Delete this trigger?`" confirm-label="Delete" cancel-label="Keep it" danger :action="doDelete">
      <p>
        <span class="mono">{{ deleting?.on.event }}</span> stops starting <span class="mono">{{ deleting?.workflow }}</span> on {{ deleting?.project_name || deleting?.project }}. Runs it
        started are kept. To pause it instead, turn it off.
      </p>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.approval {
  margin-bottom: var(--space-8);
}
.approval-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
}
.approval .row:not(.approval-head) {
  padding: var(--space-3) var(--space-4);
}
.approval h3 {
  margin: 0 0 var(--space-2);
  font-size: var(--text-sm);
  font-weight: 600;
}
.approval-actions {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-4);
}
.path {
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
}
.scope {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-2) var(--space-4);
  margin: 0;
  padding: var(--space-3) var(--space-4);
}
.scope dt {
  color: var(--muted);
}
.scope dd {
  margin: 0;
}
/* The Login label lines up with its value, centred by the Edit button. */
.scope dt:first-child {
  align-self: center;
}
.login {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
.login-badge {
  margin-left: var(--space-3);
}
.setup {
  padding: 0 0 var(--space-4);
}
.setup .banner {
  margin: var(--space-3) var(--space-4) 0;
}
.setup .banner p {
  margin: 0;
}
.problems {
  margin: 0 0 var(--space-2);
  padding-left: var(--space-5);
}
.setup-actions {
  display: flex;
  gap: var(--space-2);
  padding: 0 var(--space-5);
}
h2 {
  margin-top: var(--space-6);
}
h3 {
  font-size: var(--text-base);
  margin: var(--space-4) 0 var(--space-2);
}
.event {
  padding: 0;
}
.event-row {
  display: flex;
  align-items: center;
  padding-right: var(--space-4);
  gap: var(--space-3);
}
.event-name {
  display: grid;
  flex: 1;
  min-width: 0;
  white-space: normal;
  overflow-wrap: anywhere;
}
.trigger-count {
  align-self: center;
  white-space: nowrap;
}
.trigger-count.some {
  color: var(--project);
}
.event-head {
  display: flex;
  gap: var(--space-3);
  align-items: baseline;
  width: 100%;
  text-align: left;
  border: none;
  border-radius: 0;
  background: none;
  padding: var(--space-3) var(--space-4);
}
/* The whole row lights up, the Add trigger button's side too. */
.event-row:hover {
  background: var(--hover);
}
.event-row .event-head:hover {
  background: none;
}
/* The highlight follows the card's round corners. */
.event:first-child > .event-row,
.event:first-child > .event-head {
  border-radius: calc(var(--radius-lg) - 1px) calc(var(--radius-lg) - 1px) 0 0;
}
.event:last-child[data-state='closed'] > .event-row,
.event:last-child[data-state='closed'] > .event-head {
  border-radius: 0 0 calc(var(--radius-lg) - 1px) calc(var(--radius-lg) - 1px);
}
.event-head[data-state='open'] .chev {
  transform: rotate(90deg);
}
.chev {
  display: inline-block;
  color: var(--muted);
}
.type {
  font-weight: 600;
}
.event-body {
  padding: 0 var(--space-4) var(--space-4) var(--space-8);
}
.event-body p {
  margin: 0 0 var(--space-2);
}
.sub {
  background: var(--surface-2);
  border-radius: var(--radius);
  padding: var(--space-3) var(--space-4) var(--space-3);
}
.sub > h4:first-child {
  margin-top: 0;
}
.sub > .trigger:first-of-type {
  border-top: 0;
  padding-top: 0;
}
h4 {
  font-size: var(--text-sm);
  margin: var(--space-3) 0 var(--space-2);
}
.you {
  color: var(--you);
}
.kind {
  margin-left: auto;
  font-size: var(--text-sm);
  color: var(--text-2);
  white-space: nowrap;
}
button.link {
  border-color: transparent;
  background: none;
  color: var(--link);
  padding-left: 0;
}
.example {
  background: var(--surface);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-sm);
  max-height: 260px;
  overflow: auto;
}
.trigger {
  display: flex;
  gap: var(--space-3);
  align-items: center;
  padding: var(--space-2) 0;
  border-top: 1px solid var(--border);
}
.sub > .trigger:last-of-type {
  padding-bottom: 0;
}
.what {
  flex: 1;
  min-width: 0;
}
.small {
  font-size: var(--text-sm);
}
.off {
  margin-left: var(--space-2);
  font-size: var(--text-xs);
  padding: 0 var(--space-2);
  border-radius: 999px;
  background: var(--hover);
  color: var(--muted);
}
.actions {
  display: flex;
  gap: var(--space-2);
}
.switch {
  flex: none;
  width: 34px;
  height: 20px;
  /* The global button rule sets a min-height that would stretch it. */
  min-height: 0;
  padding: 0;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  background: var(--border);
  position: relative;
}
.switch[data-state='checked'] {
  background: var(--accent);
  border-color: var(--accent);
}
.thumb {
  display: block;
  width: 14px;
  height: 14px;
  border-radius: 999px;
  background: var(--surface);
  transform: translateX(2px);
  transition: transform 0.12s;
}
.thumb[data-state='checked'] {
  transform: translateX(16px);
}
.ev {
  display: grid;
  grid-template-columns: 130px 190px 1fr 1.2fr;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-4);
  font-size: var(--text-base);
  align-items: baseline;
}
.ticket {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
