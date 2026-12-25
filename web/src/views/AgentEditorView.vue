<script setup lang="ts">
// Create, duplicate or edit an agent. Editing saves over the
// version you opened: if the file changed on disk since (your editor), it
// isn't overwritten. A built-in agent can't be edited; customizing it
// saves a copy, in the project or yours, that overrides it.
import { ToggleGroupItem, ToggleGroupRoot } from 'reka-ui'
import { computed, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { api, ApiError, type AgentEdit, type AgentInfo, type AgentToolGroup, type Problem, type RuntimeModels } from '../api'
import { affectsNote, agentEdit, externalMCPsHelp, lowestLimit, toolGroups, toolsHelp, wholeNumber } from '../agentEdit'
import { takeDraft } from '../chief'
import AgentTools from '../components/AgentTools.vue'
import CodeEditor from '../components/CodeEditor.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import DefaultChoice from '../components/DefaultChoice.vue'
import Field from '../components/Field.vue'
import InfoTip from '../components/InfoTip.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SelectBox from '../components/SelectBox.vue'
import { projectName } from '../project'

const route = useRoute()
const router = useRouter()
const project = String(route.query.project ?? '')
const editing = typeof route.query.name === 'string' ? route.query.name : ''
const from = typeof route.query.from === 'string' ? route.query.from : ''

// The runtimes Minimill can start,
// as the daemon lists them.
const runtimes = ref<string[]>([])

const name = ref('')
const origin = ref<'project' | 'shared'>('project')
const description = ref('')
// Empty: the project's default runtime.
const runtime = ref('')
const model = ref('')
const maxRunning = ref<number | ''>('')
const limitMode = ref<'default' | 'custom'>('default')
// The limit to save: empty for the default.
const ownLimit = computed(() => (limitMode.value === 'custom' ? maxRunning.value : ''))
function setLimit(n?: number) {
  maxRunning.value = n ?? ''
  limitMode.value = n ? 'custom' : 'default'
}
// Only a whole number above 0 can be typed: anything else is undone.
function typeLimit(e: Event) {
  const input = e.target as HTMLInputElement
  const n = wholeNumber(input.value)
  if (n === undefined) input.value = String(maxRunning.value)
  else maxRunning.value = n
}
// How many agents may run at once anyway, as the backend resolves it.
const defaultLimit = ref<number>()
// The tools that are off, as the file lists them. It may name connectors this
// project doesn't have (the agent may be shared): saving keeps them.
const disableTools = ref<string[]>([])
// The Tools section's rows: Minimill's and the project's connectors'.
const allGroups = ref<AgentToolGroup[]>([])
const groups = computed(() => toolGroups(allGroups.value, name.value))
// External MCPs are on unless the file disables them.
const disableExternalMCPs = ref(false)
const externalMCPs = computed({
  get: () => !disableExternalMCPs.value,
  set: (on: boolean) => (disableExternalMCPs.value = !on),
})
// Who a change affects, before saving.
const affects = computed(() => affectsNote(origin.value, projectName(project)))
const instructions = ref('')
const hash = ref('')
const source = ref<AgentInfo>()
const tab = ref('preview')
const busy = ref(false)
const error = ref<string>()
const problems = ref<Problem[]>([])
const stale = ref(false)
// What's open is the chief of staff's proposal, not yet saved.
const fromChief = ref(false)

// What this page does: edit a file in place, or create a new one.
const mode = computed(() => (editing ? (source.value?.source.origin === 'builtin' ? 'customize' : 'edit') : 'new'))
const title = computed(() =>
  mode.value === 'edit' ? `Edit ${editing}` : mode.value === 'customize' ? `Customize ${editing}` : from ? `Duplicate ${from}` : 'New agent',
)
// The save button says what saving does.
const saveLabel = computed(() => (mode.value === 'edit' ? 'Save' : mode.value === 'customize' ? 'Save copy' : 'Create agent'))
const runtimeOptions = computed(() =>
  runtimes.value.includes(runtime.value) || !runtime.value ? runtimes.value : [...runtimes.value, runtime.value],
)
// The project's default runtime, from its settings.
const projectRuntime = ref('')
// The runtime the agent runs on: the one picked, else what it ran on
// (which counts the settings' per-agent override), else the project's.
const runsOn = computed(() => runtime.value || (source.value && !source.value.runtime ? source.value.runs_on : projectRuntime.value))

// The models runsOn offers, as the daemon asked it (and keeps); undefined
// while asking.
const models = ref<RuntimeModels>()
watch(
  runsOn,
  async (rt) => {
    models.value = undefined
    if (!rt) return
    let list: RuntimeModels
    try {
      list = (await api.runtimeModels(rt)).data
    } catch (e) {
      list = { models: [], error: e instanceof Error ? e.message : String(e) }
    }
    if (rt === runsOn.value) models.value = list
  },
  { immediate: true },
)
// No list to pick from: the model is typed.
const typeModel = computed(() => !!models.value && (!!models.value.error || models.value.models.length === 0))
const modelOptions = computed(() => {
  const list = (models.value?.models ?? []).map((m) => ({ value: m.value, label: m.name || m.value }))
  if (model.value && !list.some((o) => o.value === model.value)) list.push({ value: model.value, label: model.value })
  return [{ value: '', label: 'Runtime default' }, ...list]
})

// What the project's default is, when the agent we started from uses it.
const defaultLabel = computed(() => (source.value && !source.value.runtime ? `Project default (${source.value.runs_on})` : 'Project default'))

async function load() {
  error.value = undefined
  stale.value = false
  const all = (await api.agents(project)).data
  const a = all.find((x) => x.name === (editing || from))
  // A proposal from the chief of staff, opened here unsaved.
  const draft = from ? undefined : takeDraft('agent', project, editing || undefined)
  fromChief.value = !!draft
  if (!a) {
    if (draft) useDraft(draft.name, draft.agent)
    // Not in this project (the switcher brought us here): its agents instead.
    else if (editing || from) await router.replace({ path: '/agents', query: { project } })
    // Nothing to preview yet: write it.
    if (!instructions.value.trim()) tab.value = 'write'
    loaded = snapshot()
    return
  }
  source.value = a
  description.value = a.description ?? ''
  runtime.value = a.runtime ?? ''
  model.value = a.model ?? ''
  setLimit(a.max_running)
  disableTools.value = [...(a.disable_tools ?? [])]
  disableExternalMCPs.value = !!a.disable_external_mcps
  instructions.value = a.instructions
  if (mode.value === 'edit') {
    name.value = a.name
    origin.value = a.source.origin as 'project' | 'shared'
    hash.value = a.hash
  } else if (mode.value === 'customize') {
    name.value = a.name
  } else {
    name.value = `${a.name}-copy`
  }
  if (draft) useDraft(a.name, draft.agent)
  // A draft from the chief is unsaved from the start.
  loaded = draft ? '' : snapshot()
}

// What the form held when it loaded, to tell whether leaving loses edits.
const snapshot = () => JSON.stringify([name.value, origin.value, description.value, runtime.value, model.value, ownLimit.value, disableExternalMCPs.value, disableTools.value, instructions.value])
let loaded = ''
let saved = false
const unsaved = () => !saved && snapshot() !== loaded

function useDraft(agentName: string, d: AgentEdit) {
  name.value = agentName
  description.value = d.description ?? ''
  runtime.value = d.runtime ?? ''
  model.value = d.model ?? ''
  setLimit(d.max_running)
  disableTools.value = [...(d.disable_tools ?? [])]
  disableExternalMCPs.value = !!d.disable_external_mcps
  instructions.value = d.instructions
  if (mode.value !== 'edit') origin.value = d.origin
}

async function save() {
  error.value = undefined
  problems.value = []
  if (!instructions.value.trim()) {
    error.value = 'Write the instructions first.'
    return
  }
  busy.value = true
  try {
    const form = {
      origin: origin.value,
      description: description.value,
      runtime: runtime.value,
      model: model.value,
      maxRunning: ownLimit.value,
      disableExternalMCPs: disableExternalMCPs.value,
      disableTools: disableTools.value,
      instructions: instructions.value,
    }
    await api.saveAgent(project, name.value.trim(), agentEdit(form, mode.value === 'edit' ? hash.value : undefined))
    saved = true
    await router.push({ path: '/agents', query: { project } })
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    if (e instanceof ApiError) {
      problems.value = e.problems
      stale.value = e.status === 409 && mode.value === 'edit'
    }
  } finally {
    busy.value = false
  }
}

// Leaving with unsaved edits asks first, in the page's own dialog.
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

onMounted(() =>
  void load().catch((e) => {
    error.value = e instanceof Error ? e.message : String(e)
    loaded = snapshot()
  }),
)
onMounted(() => void api.agentTools(project).then((r) => (allGroups.value = r.data)).catch(() => {}))
onMounted(() => void api.setup().then((s) => (runtimes.value = s.data.runtimes.map((r) => r.name))).catch(() => {}))
onMounted(() =>
  void api
    .projectSettings(project)
    .then((s) => {
      projectRuntime.value = s.data.effective?.runtime ?? ''
      defaultLimit.value = lowestLimit(s.data.effective?.agent_limits)
    })
    .catch(() => {}),
)
</script>

<template>
  <div class="page narrow">
    <PageHeader sticky :title="title" :project="projectName(project)" :crumbs="[{ label: 'Agents', to: { path: '/agents', query: { project } } }, { label: title }]">
      <template #actions>
        <RouterLink class="button" :to="{ path: '/agents', query: { project } }">Cancel</RouterLink>
        <button class="positive" type="submit" form="agent-form" :disabled="busy">{{ saveLabel }}</button>
      </template>
      <template #meta><span data-testid="affects">{{ affects }}</span></template>
    </PageHeader>

    <p v-if="fromChief" class="banner you">Opened from Ask Minimill. Nothing is saved until you save it.</p>

    <form id="agent-form" @submit.prevent="save">
      <section aria-labelledby="general-heading">
        <header class="sec-head">
          <h2 id="general-heading">General</h2>
        </header>
        <div class="card pad">
          <div class="two">
            <Field label="Name" help="Lowercase letters, digits, - and _">
              <input v-model="name" class="mono" required :disabled="mode !== 'new'" pattern="[a-z][a-z0-9_\-]*" />
            </Field>
            <Field label="Saved in" tag="div">
              <SelectBox
                aria-label="Saved in"
                v-model="origin"
                :disabled="mode === 'edit'"
                :options="[
                  { value: 'project', label: `this project (${projectName(project)})` },
                  { value: 'shared', label: 'yours, for every project (~/.minimill/agents)' },
                ]"
              />
            </Field>
          </div>
          <Field label="Description" help="e.g. Reviews a PR for security issues">
            <input v-model="description" />
          </Field>
        </div>
      </section>

      <section aria-labelledby="instructions-heading">
        <header class="sec-head instructions-head">
          <h2 id="instructions-heading">Instructions</h2>
          <ToggleGroupRoot :model-value="tab" type="single" class="segmented" aria-label="Instructions view" @update:model-value="(v) => v && (tab = String(v))">
            <ToggleGroupItem value="write">Write</ToggleGroupItem>
            <ToggleGroupItem value="preview">Preview</ToggleGroupItem>
          </ToggleGroupRoot>
        </header>
        <CodeEditor v-if="tab === 'write'" v-model="instructions" class="editor" path="instructions.md" language="markdown" aria-label="Instructions" />
        <div v-else class="preview">
          <MarkdownText v-if="instructions.trim()" :text="instructions" />
          <p v-else class="faint">Nothing to preview.</p>
        </div>
      </section>

      <section aria-labelledby="runtime-heading">
        <header class="sec-head">
          <h2 id="runtime-heading">Runtime</h2>
          <p>The program and model that run this agent.</p>
        </header>
        <div class="card pad">
          <div class="two">
            <Field label="Runtime" tag="div">
              <SelectBox v-model="runtime" aria-label="Runtime" :options="[{ value: '', label: defaultLabel }, ...runtimeOptions.map((r) => ({ value: r, label: r }))]" />
            </Field>
            <Field label="Model" tag="div" :help="typeModel ? `Default: the runtime's default` : undefined">
              <input v-if="typeModel" v-model="model" class="mono" aria-label="Model" />
              <SelectBox v-else v-model="model" aria-label="Model" :options="modelOptions" />
            </Field>
          </div>

          <DefaultChoice
            v-model="limitMode"
            label="At most running at once"
            info="This limit applies across all your projects: agents with this name count together, whichever project they run in. More wait their turn."
            custom-label="Set limit"
            :default-value="defaultLimit"
            wide
          >
            <input :value="maxRunning" inputmode="numeric" autocomplete="off" :required="limitMode === 'custom'" aria-label="Limit" @input="typeLimit" />
          </DefaultChoice>
        </div>
      </section>

      <section aria-labelledby="tools-heading">
        <header class="sec-head">
          <h2 id="tools-heading">Tools<InfoTip :text="toolsHelp" label="About tools" /></h2>
          <p>What this agent can use while it works.</p>
        </header>
        <AgentTools v-model:disabled="disableTools" v-model:external="externalMCPs" :groups="groups" :external-help="externalMCPsHelp(runsOn)" />
      </section>

      <p v-if="source?.permissions" class="faint">
        Its permissions are kept as the file has them; they're edited in the file for now.
      </p>

      <div v-if="error" class="banner bad">
        {{ error }}
        <ul v-if="problems.length">
          <li v-for="(p, i) in problems" :key="i">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
        </ul>
        <div v-if="stale">
          <button type="button" @click="load">Load the version on disk</button>
          <span class="faint"> (your edits here are discarded)</span>
        </div>
      </div>

    </form>

    <ConfirmDialog
      v-model:open="leaveOpen"
      :title="leaving?.project ? `Switch to ${projectName(leaving.project)}?` : 'Leave without saving?'"
      :confirm-label="leaving?.project ? 'Switch and discard' : 'Leave and discard'"
      cancel-label="Stay"
      danger
      :action="confirmLeave"
    >
      <p>Your unsaved changes to this agent will be lost.</p>
      <p v-if="leaving?.project && (editing || from)" class="faint">
        The editor opens <span class="mono">{{ editing || from }}</span> in {{ projectName(leaving.project) }}, or that project's agents if it hasn't one by that name.
      </p>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
/* The sticky header has its own padding below: less margin under it. */
.page .page-header {
  margin-bottom: var(--space-2);
}
.sec-head {
  margin-top: var(--space-6);
}
section:first-child .sec-head {
  margin-top: 0;
}
.pad {
  padding: var(--space-4) var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.two {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-4);
}
.instructions-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.editor {
  height: 420px;
}
.preview {
  min-height: 200px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: var(--space-3) var(--space-4);
  background: var(--surface);
}
@media (max-width: 767px) {
  .two {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
