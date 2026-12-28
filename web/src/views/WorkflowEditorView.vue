<script setup lang="ts">
// Edit, create, duplicate or customize a workflow. The chat with the chief of staff comes first: you say what you
// want, it proposes a change, which shows on the diagram, and you apply it
// (and can undo it). The YAML tab has the folder's YAML files in a code
// editor, checked as you type without saving; the last tab lists the errors
// and warnings the check finds.
// Editing saves over the version you opened; if the folder changed on disk
// since (your editor, git pull), it isn't overwritten. A built-in can't be
// edited: customizing it saves a copy, in the project or yours, that
// overrides it.
import { TabsContent, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { api, ApiError, type Trigger, type Conversation, type Proposal, type Problem, type WorkflowCheck, type WorkflowDef, type WorkflowDoc, type WorkflowFile } from '../api'
import ChiefChat from '../components/ChiefChat.vue'
import CodeEditor, { type Mark } from '../components/CodeEditor.vue'
import WorkflowDiagram from '../components/WorkflowDiagram.vue'
import WorkflowTriggers from '../components/WorkflowTriggers.vue'
import WorkflowChildren from '../components/WorkflowChildren.vue'
import WorkflowAgents from '../components/WorkflowAgents.vue'
import WorkflowStrict from '../components/WorkflowStrict.vue'
import { workflowAgents } from '../workflowAgents'
import { childWorkflows } from '../childWorkflows'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import Field from '../components/Field.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import Tip from '../components/Tip.vue'
import { Copy, Pencil, Trash2 } from 'lucide-vue-next'
import { toast } from '../toast'
import SelectBox from '../components/SelectBox.vue'
import { applied, forgetNewChat, latestOpenWorkflow, newChatTopic, takeAsk, takeDraft, usePageContext } from '../chief'
import { changed, fileLabel, isYAML, justCreated, languageOf, newWorkflowYAML, placeProblems, renamed, shortWhere } from '../workflowEditor'
import { stepChanges } from '../workflowGraph'
import { eventNoun, useKinds } from '../kinds'
import { triggersOf } from '../triggers'
import { projectName } from '../project'
import CurrentDialog from '../components/CurrentDialog.vue'

const route = useRoute()
const router = useRouter()
const kinds = useKinds()
const project = String(route.query.project ?? '')
const editing = ref(typeof route.query.name === 'string' ? route.query.name : '')
const from = typeof route.query.from === 'string' ? route.query.from : ''

const name = ref('')
const origin = ref<'project' | 'shared'>('project')
const doc = ref<WorkflowDoc>()
// The triggers that start it ("Started by"), linking to their connector.
const startedBy = ref<Trigger[]>([])
async function loadTriggers(d: WorkflowDoc) {
  try {
    startedBy.value = triggersOf((await api.triggers()).data.triggers, project, d.name, d.id)
  } catch {
    startedBy.value = [] // a hint; the Connectors page shows errors
  }
}
const files = ref<WorkflowFile[]>([])
const opened = ref<WorkflowFile[]>([])
const active = ref('workflow.yaml')
const check = ref<WorkflowCheck>()
const checking = ref(false)
const busy = ref(false)
const error = ref<string>()
const saveProblems = ref<Problem[]>([])
const staleSave = ref(false)
const saved = ref(false)
const deleteOpen = ref(false)
const editor = ref<InstanceType<typeof CodeEditor>>()
// What's open is the chief of staff's proposal, not yet saved.
const fromChief = ref(false)

const mode = computed(() => (editing.value ? (doc.value?.source.origin === 'builtin' ? 'customize' : 'edit') : 'new'))
const title = computed(() =>
  mode.value === 'edit'
    ? `Edit ${editing.value}`
    : mode.value === 'customize'
      ? `Customize ${editing.value}`
      : from
        ? `Duplicate ${from}`
        : 'New workflow',
)
// As the workflow format allows: lowercase letters and digits, with
// single dashes between.
const validName = computed(() => /^[a-z0-9]+(-[a-z0-9]+)*$/.test(name.value))
const dirty = computed(() => changed(files.value, opened.value) || mode.value !== 'edit')
const current = computed(() => files.value.find((f) => f.path === active.value))
const placed = computed(() => placeProblems(check.value?.problems ?? [], name.value, files.value))
const errors = computed(() => (check.value?.problems ?? []).filter((p) => !p.Warning))
// The problems tab is named after what it lists: a warning is not an error.
const problemsLabel = computed(() => {
  const warns = placed.value.some((p) => p.problem.Warning)
  if (!errors.value.length) return 'Warnings'
  return warns ? 'Errors and warnings' : 'Errors'
})
const marks = computed<Mark[]>(() =>
  placed.value.filter((p) => p.path === active.value && p.line).map((p) => ({ line: p.line!, message: p.problem.Message, warning: p.problem.Warning })),
)
const problemCount = (path: string) => placed.value.filter((p) => p.path === path && !p.problem.Warning).length
// The YAML tab's files, labelled with their full path once saved.
const yamlFiles = computed(() => files.value.filter((f) => isYAML(f.path)))
const label = (path: string) => fileLabel(mode.value === 'edit' ? (doc.value?.source.path ?? '') : '', path)
// The diagram shows the last version that parsed while the text doesn't.
const shown = ref<Record<string, WorkflowDef>>({})
const shownName = ref('')
watch(check, (c) => {
  if (c?.workflows[name.value]) {
    shown.value = c.workflows
    shownName.value = name.value
  }
})
const stale = computed(() => !!shownName.value && !check.value?.workflows[name.value])
const errorLines = computed(() => placed.value.filter((p) => p.path === 'workflow.yaml' && p.line && !p.problem.Warning).map((p) => p.line!))

function fail(e: unknown) {
  error.value = e instanceof Error ? e.message : String(e)
  saveProblems.value = e instanceof ApiError ? e.problems : []
}

async function load() {
  error.value = undefined
  staleSave.value = false
  saved.value = false
  const start = editing.value || from
  if (!start) {
    const draft = takeDraft('workflow', project)
    name.value = draft?.name ?? 'my-workflow'
    files.value = draft ? draft.files.map((f) => ({ ...f })) : [{ path: 'workflow.yaml', content: newWorkflowYAML(name.value) }]
    if (draft) origin.value = draft.origin
    fromChief.value = !!draft
    // The template isn't an edit of yours; a proposal opened here is.
    opened.value = draft ? [] : files.value.map((f) => ({ ...f }))
    return
  }
  const d = (await api.workflow(project, start)).data
  // Its conversation from before it had an id moves to the id.
  if (d.id && editing.value) await api.chiefMove(project, `workflow:${d.name}`, `workflow:${d.id}`).catch(() => undefined)
  doc.value = d
  void loadTriggers(d)
  check.value = d
  editor.value?.forget()
  files.value = d.files.map((f) => ({ ...f }))
  opened.value = d.files.map((f) => ({ ...f }))
  active.value = 'workflow.yaml'
  if (mode.value === 'edit') {
    name.value = d.name
    origin.value = d.source.origin as 'project' | 'shared'
  } else if (mode.value === 'customize') {
    name.value = d.name
  } else {
    name.value = `${d.name}-copy`
    renameYAML()
  }
  // A proposal from the chief of staff, opened here unsaved.
  const draft = editing.value ? takeDraft('workflow', project, editing.value) : undefined
  if (draft) {
    files.value = draft.files.map((f) => ({ ...f }))
    if (mode.value !== 'edit') origin.value = draft.origin
  }
  fromChief.value = !!draft
}

// A new workflow's or a copy's workflow.yaml follows its name.
function renameYAML() {
  const y = files.value.find((f) => f.path === 'workflow.yaml')
  // A copy is a workflow of its own: Minimill gives it its own id.
  if (y && mode.value === 'new') y.content = y.content.replace(/^id:.*\n/m, '')
  if (y && validName.value) y.content = renamed(y.content, name.value)
}
watch(name, () => {
  if (mode.value === 'new') renameYAML()
})

// Checking as you type: the newest answer wins.
let timer: ReturnType<typeof setTimeout> | undefined
let seq = 0
function scheduleCheck() {
  clearTimeout(timer)
  timer = setTimeout(runCheck, 350)
}
async function runCheck() {
  if (!validName.value) return
  const mine = ++seq
  checking.value = true
  try {
    const res = await api.checkWorkflow(project, name.value, { origin: mode.value === 'edit' ? undefined : origin.value, files: files.value })
    if (mine === seq) check.value = res.data
  } catch (e) {
    if (mine === seq) fail(e)
  } finally {
    if (mine === seq) checking.value = false
  }
}
watch([files, origin], scheduleCheck, { deep: true })

async function save() {
  if (busy.value) return
  busy.value = true
  error.value = undefined
  saveProblems.value = []
  saved.value = false
  try {
    const d = (
      await api.saveWorkflow(project, name.value, {
        origin: origin.value,
        files: files.value,
        hash: mode.value === 'edit' ? doc.value?.hash : undefined,
      })
    ).data
    if (mode.value !== 'edit') {
      // The edit page takes over, and says it's saved.
      opened.value = files.value
      justCreated.name = d.name
      await router.replace({ path: '/workflows/edit', query: { project, name: d.name } })
      return
    }
    // Its first save gave it an id: its conversation goes there.
    if (!doc.value?.id && d.id) await api.chiefMove(project, `workflow:${d.name}`, `workflow:${d.id}`).catch(() => undefined)
    doc.value = d
    check.value = d
    files.value = d.files.map((f) => ({ ...f }))
    opened.value = d.files.map((f) => ({ ...f }))
    if (!files.value.some((f) => f.path === active.value)) active.value = 'workflow.yaml'
    saved.value = true
    toast('Saved', 'ok')
  } catch (e) {
    fail(e)
    staleSave.value = e instanceof ApiError && e.status === 409 && mode.value === 'edit'
  } finally {
    busy.value = false
  }
}

function goto(path: string, line?: number) {
  view.value = 'yaml'
  active.value = path
  if (line) setTimeout(() => editor.value?.goto(line))
}

async function doDelete() {
  await api.deleteWorkflow(project, doc.value!)
  opened.value = files.value
  await router.push({ path: '/workflows', query: { project } })
}

function onKey(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key === 's') {
    e.preventDefault()
    if (dirty.value && validName.value) void save()
  }
}

// The chat: a workflow's own conversation, or, while creating one, a
// conversation of its own until the workflow exists.
// A workflow's conversation is keyed by its id, which a rename doesn't
// change (by its name until Minimill first saves it and gives it one).
const topic = computed(() => (mode.value === 'new' ? newChatTopic(project, from) : doc.value ? `workflow:${doc.value.id || doc.value.name}` : ''))
// What goes with each message: the workflow, and your unsaved draft if
// there is one, which the agent starts from.
const chatContext = computed(() => {
  if (!validName.value) return {}
  // While creating, typing a name renames the template: that's not an edit.
  const base = mode.value === 'new' ? opened.value.map((f) => (f.path === 'workflow.yaml' ? { ...f, content: renamed(f.content, name.value) } : f)) : opened.value
  const draft = changed(files.value, base) ? files.value.map((f) => ({ ...f })) : undefined
  if (mode.value === 'new' && !draft) return nameChosen.value ? { name: name.value } : {}
  return { workflow: name.value, draft }
})
usePageContext(() => chatContext.value)

// While creating: a name you typed (not the placeholder) is the one the
// agent uses.
const nameChosen = computed(() => mode.value === 'new' && validName.value && (!!from || name.value !== 'my-workflow'))

// Renaming: the folder under its new name and the old one gone, in one
// change set; the conversation follows.
const renameOpen = ref(false)
const newName = ref('')
function openRename() {
  newName.value = editing.value
  renameOpen.value = true
}
async function doRename() {
  const to = newName.value.trim()
  if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(to)) throw new Error('Use lowercase letters, digits and -, such as fix-tests.')
  if (to === editing.value) throw new Error("That's its name now.")
  const before = doc.value!
  const d = (await api.renameWorkflow(project, editing.value, to, before.hash)).data
  // One that had no id kept its conversation under its old name: it goes
  // to the id it has now.
  if (!before.id && d.id) await api.chiefMove(project, `workflow:${before.name}`, `workflow:${d.id}`).catch(() => undefined)
  opened.value = files.value
  justCreated.name = d.name
  await router.replace({ path: '/workflows/edit', query: { project, name: d.name } })
}

// The right side: the diagram first, the files a tab away.
const view = ref<'diagram' | 'yaml' | 'problems' | 'triggers' | 'children' | 'agents'>('diagram')
const childCount = computed(() => childWorkflows(shown.value[shownName.value]).length)
const agentCount = computed(() => workflowAgents(shown.value[shownName.value]).length)
// The errors and warnings tab is there only while there are some.
watch(placed, (p) => {
  if (!p.length && view.value === 'problems') view.value = 'yaml'
})
const conv = ref<Conversation>()
const chat = ref<InstanceType<typeof ChiefChat>>()
const notice = ref('')

// The proposal on the diagram: the newest open one as it arrives, or the
// one you chose.
const previewId = ref('')
let seen = ''
function onConversation(c: Conversation) {
  conv.value = c
  const latest = latestOpenWorkflow(c.messages)
  if (latest && latest.id !== seen) {
    seen = latest.id
    previewId.value = latest.id
    view.value = 'diagram'
  }
}
const preview = computed(() => {
  const m = conv.value?.messages.find((x) => x.id === previewId.value)
  return m?.proposal?.kind === 'workflow' && m.proposal.status === 'open' ? m.proposal : undefined
})
const previewWorkflows = ref<Record<string, WorkflowDef>>()
const previewError = ref('')
watch(preview, async (p, old) => {
  if (p === old || (p && old && p.diff === old.diff && p.name === old.name)) return
  previewWorkflows.value = undefined
  previewError.value = ''
  if (!p) return
  try {
    const res = p.changes?.length ? await api.checkWorkflowChanges(project, p.name, p.changes) : await api.checkWorkflow(project, p.name, p.workflow!)
    if (preview.value !== p) return
    if (res.data.workflows[p.name]) previewWorkflows.value = res.data.workflows
    else previewError.value = "It doesn't parse any more: the workflows it uses changed."
  } catch (e) {
    previewError.value = e instanceof Error ? e.message : String(e)
  }
})
const previewChanges = computed(() => {
  const p = preview.value
  if (!p || !previewWorkflows.value) return undefined
  const deleted = (p.changes ?? []).filter((c) => c.delete).map((c) => c.name)
  return stepChanges(p.name, mode.value === 'new' ? {} : shown.value, previewWorkflows.value, deleted)
})
const previewing = ref(false)

async function applyPreview() {
  const p = previewId.value
  if (!p) return
  previewing.value = true
  try {
    await onApplied((await api.chiefApply(project, p, topic.value)).data, p)
  } catch {
    // The proposal says why, in the chat.
    notice.value = ''
  } finally {
    previewing.value = false
  }
}
async function discardPreview() {
  try {
    await api.chiefDiscard(project, previewId.value, topic.value)
  } finally {
    previewId.value = ''
  }
}

// A trigger the chief's proposal turned on: the tickets that match now,
// to tick and run.
const matchNow = ref<{ trigger: Trigger; version: string }>()
const matchNowOpen = computed({ get: () => !!matchNow.value, set: (v) => !v && (matchNow.value = undefined) })

// A trigger proposal changes the triggers, not the workflow: what's open
// stays as it is, unsaved edits too.
async function triggerApplied(p: Proposal, undone: boolean) {
  if (doc.value) await loadTriggers(doc.value)
  notice.value = undone ? 'Undone.' : 'Applied and saved. Undo it in the chat.'
  const t = p.trigger_saved
  // One on PRs has no tickets to offer: it waits for the PR's next event.
  if (undone || !t?.enabled || p.trigger_before?.enabled || t.work_item.match === 'links') return
  try {
    matchNow.value = { trigger: t, version: (await api.triggers()).data.version }
  } catch {
    // The list is an offer; the Connectors page has it too.
  }
}

// After a proposal is applied: a new workflow's page becomes its edit
// page, with the conversation; an open one shows what's saved now.
async function onApplied(c: Conversation, id: string) {
  previewId.value = ''
  // The conversation moved to the new workflow's (by its id): the page
  // goes to it, by its name.
  const p = c.messages.find((m) => m.id === id)?.proposal
  if (p?.kind === 'trigger') return triggerApplied(p, false)
  if (p?.kind === 'import') {
    notice.value = 'Imported.'
    return
  }
  const made = c.topic?.startsWith('workflow:') && p?.kind === 'workflow' ? p.name : ''
  if (mode.value === 'new' && made) {
    forgetNewChat(project, from)
    opened.value = files.value
    justCreated.name = made
    await router.replace({ path: '/workflows/edit', query: { project, name: made } })
    return
  }
  await load()
  scheduleCheck()
  notice.value = 'Applied and saved. Undo it in the chat.'
}
async function onUndone(c: Conversation, id: string) {
  // Undoing its creation deleted it.
  const p = c.messages.find((m) => m.id === id)?.proposal
  if (p?.kind === 'trigger') return triggerApplied(p, true)
  if (p?.applied?.some((a) => a.name === editing.value && !a.existed)) {
    opened.value = files.value
    await router.push({ path: '/workflows', query: { project } })
    return
  }
  try {
    await load()
    scheduleCheck()
    notice.value = 'Undone.'
  } catch (e) {
    // Undoing its creation deleted it.
    if (e instanceof ApiError && e.status === 404) {
      opened.value = files.value
      await router.push({ path: '/workflows', query: { project } })
    } else fail(e)
  }
}
watch(dirty, (d) => d && (notice.value = ''))
// Applied, undone: said once, as a toast.
watch(notice, (n) => n && toast(n, 'ok'))
// A proposal applied from Ask Minimill may have changed this workflow:
// without edits of your own, show the new version.
watch(applied, () => {
  if (mode.value === 'edit' && !changed(files.value, opened.value)) void load().catch(fail)
})

// Leaving with unsaved changes asks first: going to another page, or
// switching project in the sidebar, which opens this editor on that one.
const unsaved = () => changed(files.value, opened.value) && !saved.value
const leaving = ref<{ project?: string; resolve: (ok: boolean) => void }>()
const leaveOpen = ref(false)
function askLeave(toProject?: string): Promise<boolean> {
  return new Promise((resolve) => {
    leaving.value = { project: toProject, resolve }
    leaveOpen.value = true
  })
}
async function confirmLeave() {
  leaving.value?.resolve(true)
  leaving.value = undefined
}
watch(leaveOpen, (open) => {
  // Closed without leaving: stay.
  if (!open && leaving.value) {
    leaving.value.resolve(false)
    leaving.value = undefined
  }
})
onBeforeRouteLeave(() => !unsaved() || askLeave())
onBeforeRouteUpdate((to) => to.query.project === route.query.project || !unsaved() || askLeave(String(to.query.project ?? '')))

onMounted(() => {
  window.addEventListener('keydown', onKey)
  void load()
    .then(() => {
      if (justCreated.name && justCreated.name === editing.value) saved.value = true
      justCreated.name = ''
      scheduleCheck()
      // Opened from a notice: its message waits in the chat.
      const ask = editing.value ? takeAsk(project, editing.value) : undefined
      if (ask) void nextTick(() => chat.value?.ask(ask))
    })
    .catch(async (e) => {
      // Switched to a project that hasn't this workflow: its list instead.
      if (e instanceof ApiError && e.status === 404 && editing.value) await router.replace({ path: '/workflows', query: { project } })
      else fail(e)
    })
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  clearTimeout(timer)
})

</script>

<template>
  <div class="page full">
    <PageHeader
      :title="editing || title"
      :project="projectName(project)"
      :crumbs="[{ label: 'Workflows', to: { path: '/workflows', query: { project } } }, { label: editing || title }]"
    >
      <template #actions>
        <span v-if="!dirty" class="save-state ok" role="status">Saved</span>
        <span v-else-if="busy" class="save-state" role="status">Saving…</span>
        <span v-else-if="errors.length" class="save-state error" role="status">Fix the problems to save</span>
        <span v-else class="save-state" role="status">Unsaved changes</span>
        <RouterLink v-if="dirty" class="button" :to="{ path: '/workflows', query: { project } }">Cancel</RouterLink>
        <Tip :text="dirty && (!validName || errors.length) ? 'Fix the problems first' : undefined">
          <span class="tip-wrap">
            <button v-if="dirty" class="positive" :disabled="busy || !validName || errors.length > 0" @click="save">
              {{ mode === 'edit' ? 'Save' : mode === 'customize' ? 'Save copy' : 'Create workflow' }}
            </button>
          </span>
        </Tip>
        <RowActions
          v-if="mode === 'edit'"
          :label="editing"
          :items="[
            { label: 'Rename', icon: Pencil, disabled: dirty, reason: 'Save first', onSelect: openRename },
            { label: 'Duplicate', icon: Copy, onSelect: () => router.push({ path: '/workflows/new', query: { project, from: editing } }) },
            { label: 'Delete', icon: Trash2, danger: true, onSelect: () => (deleteOpen = true) },
          ]"
        />
      </template>
    </PageHeader>

    <div v-if="error" class="banner bad save-error">
      {{ error }}
      <ul v-if="saveProblems.length">
        <li v-for="(p, i) in saveProblems" :key="i">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
      </ul>
      <div v-if="staleSave">
        <button @click="load">Load the version on disk</button>
        <span class="faint"> (your edits here are discarded)</span>
      </div>
    </div>

    <p v-if="fromChief && dirty" class="banner you">Opened from Ask Minimill. Nothing is saved until you save it.</p>

    <div v-if="mode !== 'edit'" class="card where">
      <Field label="Name" :error="validName ? undefined : 'Lowercase letters and digits, with single dashes between, such as fix-tests'">
        <input v-model="name" class="mono" :disabled="mode === 'customize'" pattern="[a-z0-9]+(-[a-z0-9]+)*" />
      </Field>
      <Field label="Saved in" tag="div">
        <SelectBox
          v-model="origin"
          aria-label="Saved in"
          :options="[
            { value: 'project', label: `this project (${project})` },
            { value: 'shared', label: 'yours, for every project (~/.minimill/workflows)' },
          ]"
        />
      </Field>
    </div>
    <p v-if="doc?.used_by.length" class="faint note">Used by {{ doc.used_by.join(', ') }}.</p>
    <WorkflowStrict v-if="mode === 'edit' && doc?.id" :project="project" :id="doc.id" :root="shownName" :workflows="shown" />

    <div class="layout">
      <section class="card chat-pane" aria-label="Chat">
        <ChiefChat
          v-if="topic"
          ref="chat"
          :project="project"
          :topic="topic"
          :context="chatContext"
          in-editor
          :previewing="preview ? previewId : ''"
          :placeholder="mode === 'new' ? 'Describe the workflow: what it starts from, and what each step does. Enter sends.' : undefined"
          @conversation="onConversation"
          @applied="(c, id) => onApplied(c, id)"
          @undone="(c, id) => onUndone(c, id)"
          @preview="(id) => ((previewId = id), (view = 'diagram'))"
        >
          <template #title><strong>Minimill</strong></template>
          <template #empty>
            <template v-if="mode === 'new'">
              <p><strong>What should this workflow do?</strong></p>
              <p class="faint">
                Describe it in your own words, and Minimill proposes a workflow, shown on the diagram. Nothing is saved until you apply it. Or
                <button class="link inline" @click="view = 'yaml'">start from the template</button>.
              </p>
            </template>
            <template v-else>
              <p>Tell Minimill what to change in <strong>{{ editing }}</strong>, or ask how it works.</p>
              <p class="faint">A change it proposes shows on the diagram; nothing is saved until you apply it, and you can undo it after.</p>
            </template>
            <p class="faint">Each message runs an agent on the project's runtime, which spends tokens.</p>
          </template>
        </ChiefChat>
      </section>

      <TabsRoot v-model="view" class="work">
        <TabsList class="tabs views" aria-label="View">
          <TabsTrigger value="diagram" class="tab">Diagram</TabsTrigger>
          <TabsTrigger value="yaml" class="tab">
            YAML
          </TabsTrigger>
          <TabsTrigger value="triggers" class="tab">
            Triggers
            <span v-if="startedBy.length" class="count">{{ startedBy.length }}</span>
          </TabsTrigger>
          <TabsTrigger value="children" class="tab">
            Child workflows
            <span v-if="childCount" class="count">{{ childCount }}</span>
          </TabsTrigger>
          <TabsTrigger value="agents" class="tab">
            Agents
            <span v-if="agentCount" class="count">{{ agentCount }}</span>
          </TabsTrigger>
          <TabsTrigger v-if="placed.length" value="problems" class="tab">
            {{ problemsLabel }}
            <span class="count" :class="{ bad: errors.length }">{{ errors.length || placed.length }}</span>
          </TabsTrigger>
          <span class="faint state">{{ checking ? 'checking…' : '' }}</span>
        </TabsList>

        <TabsContent value="diagram" class="pane diagram-pane" force-mount :inert="view !== 'diagram'">
          <div v-if="preview" class="preview-bar">
            <div class="what">
              <span class="label">Proposed</span>
              {{ preview.summary }}
              <span class="legend"><span class="sw added" />new <span class="sw changed" />changed</span>
            </div>
            <button class="positive" :disabled="previewing" @click="applyPreview">Apply and save</button>
            <button class="negative" :disabled="previewing" @click="discardPreview">Discard</button>
            <button class="link" @click="previewId = ''">Show current</button>
          </div>
          <p v-if="preview && previewError" class="error">{{ previewError }}</p>
          <WorkflowDiagram
            v-if="preview && previewWorkflows"
            flow-id="proposal-preview"
            class="diagram"
            :root="preview.name"
            :workflows="previewWorkflows"
            :changes="previewChanges"
          />
          <p v-else-if="preview && !previewError" class="card pad diagram empty faint">Drawing the proposal…</p>
          <template v-else-if="!preview">
            <WorkflowDiagram
              v-if="shownName"
              class="diagram"
              :root="shownName"
              :workflows="shown"
              :error-lines="errorLines"
              :stale="stale"
              @select="(line) => goto('workflow.yaml', line)"
            />
            <div v-else class="card pad diagram empty faint">
              {{ mode === 'new' ? 'Describe the workflow in the chat, and its diagram shows here.' : 'The diagram shows once workflow.yaml parses.' }}
            </div>
            <p v-if="errors.length" class="error problems-line">
              {{ errors.length }} error{{ errors.length === 1 ? '' : 's' }} in the files.
              <button class="link inline" @click="view = 'problems'">Show them</button>
            </p>
          </template>
        </TabsContent>

        <TabsContent value="yaml" class="pane yaml-pane" force-mount :inert="view !== 'yaml'">
          <div class="files">
            <TabsRoot v-model="active">
              <TabsList class="tabs" aria-label="Files">
                <TabsTrigger v-for="f in yamlFiles" :key="f.path" :value="f.path" class="tab mono">
                  <Tip :text="label(f.path) !== f.path ? `${doc?.source.path}/${f.path}` : undefined">
                    <span>{{ label(f.path) }}</span>
                  </Tip>
                  <span v-if="problemCount(f.path)" class="count bad">{{ problemCount(f.path) }}</span>
                </TabsTrigger>
              </TabsList>
            </TabsRoot>
          </div>
          <CodeEditor v-if="current" ref="editor" v-model="current.content" class="code" :path="current.path" :language="languageOf(current.path)" :marks="marks" />
        </TabsContent>

        <TabsContent v-if="placed.length" value="problems" class="pane problems-pane">
          <div class="card pad problems-card">
            <ul class="problems">
              <li v-for="(p, i) in placed" :key="i" :class="p.problem.Warning ? 'warning' : 'error'">
                <button v-if="p.path && isYAML(p.path)" class="where-link mono" @click="goto(p.path, p.line)">{{ p.path }}{{ p.line ? `:${p.line}` : '' }}</button>
                <span v-else-if="p.path" class="mono faint">{{ p.path }}{{ p.line ? `:${p.line}` : '' }}</span>
                <span v-else-if="shortWhere(p.problem)" class="mono faint">{{ shortWhere(p.problem) }}</span>
                {{ p.problem.Warning ? 'warning: ' : '' }}{{ p.problem.Field ? `${p.problem.Field}: ` : '' }}{{ p.problem.Message }}
              </li>
            </ul>
          </div>
        </TabsContent>

        <TabsContent value="triggers" class="pane triggers-pane">
          <WorkflowTriggers :project="project" :workflow="doc?.name ?? name" :triggers="startedBy" :used-by="doc?.used_by ?? []" :startable="!!doc?.workflows[doc.name]?.workspace" :unsaved="mode === 'new'" @ask="chat?.ask('Add a trigger that starts this workflow when ')" />
        </TabsContent>

        <TabsContent value="children" class="pane children-pane">
          <WorkflowChildren :project="project" :def="shown[shownName]" :workflows="shown" />
        </TabsContent>

        <TabsContent value="agents" class="pane agents-pane">
          <WorkflowAgents :project="project" :def="shown[shownName]" />
        </TabsContent>
      </TabsRoot>
    </div>

    <ConfirmDialog v-model:open="renameOpen" :title="`Rename ${editing}`" confirm-label="Rename" cancel-label="Cancel" :action="doRename">
      <Field label="New name" class="rename">
        <input v-model="newName" class="mono" pattern="[a-z0-9]+(-[a-z0-9]+)*" @keydown.enter.prevent />
      </Field>
      <p v-if="!doc?.overrides && doc?.used_by.length" class="faint">{{ doc.used_by.join(', ') }} {{ doc.used_by.length === 1 ? 'uses' : 'use' }} it, and will use the new name.</p>
    </ConfirmDialog>

    <ConfirmDialog v-model:open="deleteOpen" :title="`Delete workflow ${editing}?`" confirm-label="Delete" cancel-label="Keep it" danger :action="doDelete">
      <p>Its folder goes: <span class="mono">{{ doc?.source.path }}</span>. Past runs keep their own copy.</p>
      <p v-if="doc?.overrides">The {{ doc.overrides.origin === 'builtin' ? 'built-in' : 'shared' }} one takes over.</p>
    </ConfirmDialog>

    <ConfirmDialog
      v-model:open="leaveOpen"
      :title="leaving?.project ? `Switch to ${projectName(leaving.project)}?` : 'Leave without saving?'"
      :confirm-label="leaving?.project ? 'Switch and discard' : 'Leave and discard'"
      cancel-label="Stay"
      danger
      :action="confirmLeave"
    >
      <p>Your unsaved changes to this workflow will be lost.</p>
      <p v-if="leaving?.project && editing" class="faint">
        The editor opens <span class="mono">{{ editing }}</span> in {{ projectName(leaving.project) }}, or that project's workflows if it hasn't one by that name.
      </p>
    </ConfirmDialog>

    <CurrentDialog
      v-if="matchNow"
      v-model:open="matchNowOpen"
      :trigger="matchNow.trigger"
      mode="added"
      :noun="eventNoun(kinds, matchNow.trigger.on.event)"
      :version="matchNow.version"
      @done="doc && loadTriggers(doc)"
    />
  </div>
</template>

<style scoped>
/* As tall as the window: the chat and the diagram scroll inside it. */
.page {
  padding: var(--space-5) var(--space-8);
  display: flex;
  flex-direction: column;
  height: calc(100vh - var(--mobile-bar-h));
  box-sizing: border-box;
}
.where {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  margin-top: var(--space-4);
}
.where {
  margin-top: var(--space-3);
}
.rename {
  margin-bottom: var(--space-2);
}
.note {
  margin: var(--space-1) 0 0;
}
.layout {
  display: grid;
  grid-template-columns: minmax(320px, 2fr) minmax(0, 3fr);
  gap: var(--space-5);
  grid-template-rows: minmax(0, 1fr);
  margin-top: var(--space-4);
  flex: 1;
  min-height: 420px;
}
.chat-pane {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}
.chat-pane > * {
  flex: 1;
}
button.link.inline {
  padding: 0;
  font: inherit;
}
.work {
  position: relative;
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}
.views {
  margin-bottom: var(--space-3);
}
.pane {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
/* Both stay mounted, so the code editor keeps its state and the diagram
   its view. The hidden one keeps its size, out of sight: with display:
   none the diagram measured its nodes as empty and drew the edges to the
   wrong places when it came back. Visibility alone isn't enough: Vue Flow
   sets visibility: visible on each node, which beats the inherited value,
   so opacity hides the pane and z-index keeps it behind the other one. */
.pane[data-state='inactive'] {
  position: absolute;
  inset: 0;
  visibility: hidden;
  opacity: 0;
  z-index: -1;
  pointer-events: none;
}
.preview-bar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--you-border);
  background: var(--you-bg);
  border-radius: var(--radius-lg);
}
.preview-bar .what {
  flex: 1;
  min-width: 0;
}
.preview-bar .label {
  font-size: var(--text-xs);
  font-weight: 600;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  color: var(--you);
  margin-right: var(--space-2);
}
.legend {
  margin-left: var(--space-3);
  font-size: var(--text-sm);
  color: var(--muted);
  white-space: nowrap;
}
.sw {
  display: inline-block;
  width: 10px;
  height: 10px;
  border-radius: var(--radius-sm);
  margin: 0 var(--space-1) 0 var(--space-2);
  vertical-align: -1px;
}
.sw.added {
  background: var(--ok-bg);
  border: 1px solid var(--ok-border);
}
.sw.changed {
  background: var(--you-bg);
  border: 1px solid var(--you-border);
}
.problems-line {
  margin: 0;
  font-size: var(--text-base);
}
.where {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
}
.files {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.files .tabs {
  flex-wrap: wrap;
  border-bottom: none;
}
.files .tab {
  font-size: var(--text-sm);
}
.count.bad {
  background: var(--bad-bg);
  color: var(--bad);
}
.code {
  flex: 1;
  min-height: 240px;
}
.diagram {
  flex: 1;
  min-height: 240px;
}
.diagram.empty {
  display: grid;
  place-items: center;
  text-align: center;
}
.problems-card {
  overflow: auto;
}
.pad {
  padding: var(--space-3) var(--space-4);
}
.state {
  margin-left: auto;
  font-size: var(--text-sm);
}
.problems {
  margin: 0;
  padding-left: var(--space-5);
  font-size: var(--text-base);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.problems .warning {
  color: var(--you);
}
.where-link {
  border: none;
  background: none;
  padding: 0;
  color: var(--link);
  font-size: var(--text-sm);
  margin-right: var(--space-2);
}
.save-state {
  font-size: var(--text-sm);
  color: var(--muted);
}
.save-error {
  margin-top: 0;
}
.spacer {
  flex: 1;
}
.ok {
  color: var(--ok);
}
@media (max-width: 1023px) {
  .page {
    height: auto;
    padding: var(--space-4);
  }
  .layout {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: 480px 640px;
  }
}
</style>
