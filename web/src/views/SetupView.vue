<script setup lang="ts">
import { projectName, setCurrentProject } from '../project'
// Setup: a project, the agent runtime it runs,
// who its commits come from and how its tests run, and optionally the
// connectors its workflows use. Everything here is also on the Settings
// and Connectors pages. The GUI comes here until GET /api/setup says Minimill is ready,
// unless you skip it for the session, and after you add a project
// (?project=<name>), starting at its second step.
import {
  RadioGroupIndicator,
  RadioGroupItem,
  RadioGroupRoot,
  StepperDescription,
  StepperIndicator,
  StepperItem,
  StepperRoot,
  StepperSeparator,
  StepperTitle,
  StepperTrigger,
} from 'reka-ui'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError, type Problem, type Project, type ProjectSettings, type Setup } from '../api'
import PageHeader from '../components/PageHeader.vue'
import AddProjectDialog from '../components/AddProjectDialog.vue'
import ImportConfirmation from '../components/ImportConfirmation.vue'
import ConnectorCard from '../components/ConnectorCard.vue'
import RuntimeList from '../components/RuntimeList.vue'
import { implementers, loadKinds, useKinds } from '../kinds'
import { connectorForms, connectorProblems, emailSuggestion, formFromDoc, formProblems, saveConnectors as saveConnectorForms, saveForm, type ConnectorForm, type SettingsForm } from '../settings'
import { skipSetup } from '../setup'

const router = useRouter()
const route = useRoute()
const step = ref(1)
const setup = ref<Setup>()
const projects = ref<Project[]>([])
const project = ref('')
const adding = ref(false)
const ps = ref<ProjectSettings>()
const allKinds = useKinds()
const kinds = computed(() => allKinds.value?.connectors ?? [])
/**
 * The connectors, by the interface they implement: "Where do your tickets
 * live?" and its trackers. Those that implement none come last.
 */
const groups = computed(() => {
  const k = allKinds.value
  const out = (k?.interfaces ?? []).map((i) => ({ key: i.name, title: i.question, kinds: implementers(k, i.name) })).filter((g) => g.kinds.length)
  const other = kinds.value.filter((c) => !c.implements.length)
  if (other.length) out.push({ key: '', title: 'Other connectors', kinds: other })
  return out
})
const form = reactive<SettingsForm>(formFromDoc({}))
const connectors = reactive<Record<string, ConnectorForm>>({})
const runtime = ref('')
const busy = ref(false)
const error = ref<string>()
const problems = ref<Problem[]>([])
const connectorsSaved = ref(false)
const offerImport = ref(false)

const steps = [
  { step: 1, title: 'Project', description: 'The repo to work on' },
  { step: 2, title: 'Agent', description: 'The coding agent to use' },
  { step: 3, title: 'Repo', description: 'Commits and tests' },
  { step: 4, title: 'Connectors', description: 'Optional: tickets and PRs' },
]

const usable = computed(() => projects.value.filter((p) => !p.broken))
const chosen = computed(() => setup.value?.runtimes.find((r) => r.name === runtime.value))
const invalid = computed(() => ({ ...formProblems(form), ...connectorProblems(connectors, kinds.value) }))
const anyConnector = computed(() => kinds.value.some((k) => connectors[k.name]?.enabled))

// The repo step: who the commits come from, and the test command.
const checkoutGit = computed(() => {
  const g = ps.value?.checkout_git
  return g?.user_name && g.user_email ? `${g.user_name} <${g.user_email}>` : ''
})
const needsIdentity = computed(() => !checkoutGit.value && !ps.value?.effective?.git.user_name && !ps.value?.effective?.git.user_email)
const identityMissing = computed(() => needsIdentity.value && (!form.gitName.trim() || !form.gitEmail.trim()))
const betterEmail = computed(() => emailSuggestion(form.gitEmail))
/** The test command, as one field over the form's commands. */
const testCommand = computed({
  get: () => form.commands.find((c) => c.name.trim() === 'test')?.command ?? '',
  set: (v: string) => {
    const c = form.commands.find((c) => c.name.trim() === 'test')
    if (c) c.command = v
    else form.commands.push({ name: 'test', command: v })
  },
})
const inheritedTest = computed(() => ps.value?.effective?.repo.commands?.test ?? '')
const inheritedName = computed(() => ps.value?.effective?.git.user_name || ps.value?.checkout_git?.user_name || '')
const inheritedEmail = computed(() => ps.value?.effective?.git.user_email || ps.value?.checkout_git?.user_email || '')
const detectedTest = computed(() => ps.value?.detected?.test ?? '')

function fail(e: unknown) {
  error.value = e instanceof Error ? e.message : String(e)
  problems.value = e instanceof ApiError ? e.problems : []
}

async function loadProject() {
  await loadKinds()
  ps.value = (await api.projectSettings(project.value)).data
  Object.assign(form, formFromDoc(ps.value.settings))
  Object.assign(connectors, connectorForms(ps.value.settings, kinds.value))
  runtime.value = ps.value.effective?.runtime ?? setup.value?.runtime ?? ''
}

async function toAgent() {
  error.value = undefined
  busy.value = true
  try {
    await loadProject()
    step.value = 2
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

async function toRepo() {
  error.value = undefined
  busy.value = true
  try {
    // Only write a runtime that differs from what applies already.
    if (runtime.value !== ps.value?.effective?.runtime) {
      form.runtime = runtime.value
      ps.value = await saveForm(project.value, ps.value!.settings, form, ps.value?.hash)
      Object.assign(form, formFromDoc(ps.value.settings))
    }
    step.value = 3
    if (!testCommand.value && detectedTest.value) testCommand.value = detectedTest.value
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

async function toConnectors() {
  error.value = undefined
  busy.value = true
  try {
    form.commands = form.commands.filter((c) => c.name.trim() && c.command.trim())
    ps.value = await saveForm(project.value, ps.value!.settings, form, ps.value?.hash)
    Object.assign(form, formFromDoc(ps.value.settings))
    offerImport.value = !(await api.workflows(project.value)).data.some((w) => w.source.origin === 'project')
    step.value = 4
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

async function saveConnectors() {
  error.value = undefined
  busy.value = true
  try {
    ps.value = await saveConnectorForms(project.value, ps.value!.settings, connectors, kinds.value, ps.value?.hash)
    Object.assign(connectors, connectorForms(ps.value.settings, kinds.value))
    connectorsSaved.value = true
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

function finish() {
  void router.push('/')
}

function skip() {
  skipSetup()
  void router.push('/')
}

/** The project added during this setup. Choosing a different one replaces it. */
const addedHere = ref('')

async function added(p: Project) {
  const before = addedHere.value
  addedHere.value = p.id
  error.value = undefined
  try {
    if (before && before !== p.id) await api.removeProject(before)
    projects.value = (await api.projects()).data
  } catch (e) {
    fail(e)
    return
  }
  project.value = p.id
  setCurrentProject(p.id)
  await toAgent()
}

watch(project, () => {
  connectorsSaved.value = false
})

// Adding another project while here changes only the query: start again.
watch(
  () => route.query.project,
  (p) => {
    if (p) void init()
  },
)

onMounted(() => init())

async function init() {
  try {
    setup.value = (await api.setup()).data
    projects.value = (await api.projects()).data
    // A project you just added: its setup starts after the project step.
    const asked = String(route.query.project ?? '')
    const found = usable.value.find((p) => asked && (p.id === asked || p.name === asked))
    if (found) {
      project.value = found.id
      await toAgent()
      return
    }
    project.value = usable.value[0]?.id ?? ''
  } catch (e) {
    fail(e)
  }
}
</script>

<template>
  <div class="page narrow">
    <PageHeader :title="route.query.project ? `Set up ${projectName(project || String(route.query.project), projects)}` : 'Set up Minimill'" />

    <StepperRoot v-model="step" linear class="stepper">
      <StepperItem v-for="(s, i) in steps" :key="s.step" :step="s.step" class="item" :class="{ last: i === steps.length - 1 }" :disabled="s.step > step">
        <StepperTrigger class="trigger">
          <StepperIndicator class="indicator">{{ s.step }}</StepperIndicator>
          <span class="labels">
            <StepperTitle class="title">{{ s.title }}</StepperTitle>
            <StepperDescription class="faint">{{ s.description }}</StepperDescription>
          </span>
        </StepperTrigger>
        <StepperSeparator v-if="i < steps.length - 1" class="separator" />
      </StepperItem>
    </StepperRoot>

    <section v-if="step === 1" class="card pad">
      <h2 class="first">Which project should Minimill work on?</h2>
      <p class="muted">Add the folder of a git repo. Minimill works in its own copy of it, so your code stays as it is.</p>
      <p v-if="usable.length === 1" class="picked">
        <strong>{{ usable[0]!.name }}</strong>
        <span class="faint mono path">{{ usable[0]!.path }}</span>
      </p>
      <RadioGroupRoot v-else-if="usable.length" v-model="project" class="choices">
        <RadioGroupItem v-for="p in usable" :key="p.id" :value="p.id" class="choice">
          <span class="radio"><RadioGroupIndicator class="dot" /></span>
          <span>
            <strong>{{ p.name }}</strong>
            <span class="faint mono path">{{ p.path }}</span>
          </span>
        </RadioGroupItem>
      </RadioGroupRoot>
      <div class="actions">
        <button :class="usable.length ? '' : 'positive'" @click="adding = true">{{ usable.length ? 'Choose a different project' : 'Add a project' }}</button>
        <span class="spacer" />
        <button @click="skip">Skip for now</button>
        <button v-if="usable.length" class="positive" :disabled="!project || busy" @click="toAgent">Next</button>
      </div>
    </section>

    <section v-else-if="step === 2" class="card pad">
      <h2 class="first">Which agent runtime should {{ projectName(project) }} use?</h2>
      <p class="muted">
        The coding agent that runs this project's agent steps, with your own login. Test it: the test opens a session without a prompt, so it costs
        nothing.
      </p>
      <RadioGroupRoot v-model="runtime" class="choices">
        <RadioGroupItem v-for="r in setup?.runtimes ?? []" :key="r.name" :value="r.name" :disabled="!!r.error" class="choice">
          <span class="radio"><RadioGroupIndicator class="dot" /></span>
          <span class="mono">{{ r.name }}</span>
        </RadioGroupItem>
      </RadioGroupRoot>
      <RuntimeList :runtimes="setup?.runtimes ?? []" />
      <p v-if="chosen?.error" class="error">{{ chosen.error }}</p>
      <p v-if="setup?.runtimes.some((r) => r.error)" class="faint">After you install a runtime, reload this page.</p>
      <div class="actions">
        <button @click="step = 1">Back</button>
        <span class="spacer" />
        <button @click="skip">Skip for now</button>
        <button class="positive" :disabled="!runtime || !!chosen?.error || busy" @click="toRepo">Next</button>
      </div>
    </section>

    <section v-else-if="step === 3" class="card pad">
      <h2 class="first">Who should {{ projectName(project) }}'s commits come from?</h2>
      <p v-if="checkoutGit" class="muted">
        Your checkout's git identity: <strong>{{ checkoutGit }}</strong>. Leave these empty to use it, or type another for the commits Minimill makes.
      </p>
      <p v-else-if="needsIdentity" class="muted">Git has no name and email for this checkout. Type the ones Minimill's commits should carry.</p>
      <div class="grid">
        <label class="field">
          <span>Name <span v-if="needsIdentity" class="req">required</span></span>
          <input v-model="form.gitName" />
          <small v-if="inheritedName" class="field-help">Default: {{ inheritedName }}</small>
        </label>
        <label class="field">
          <span>Email <span v-if="needsIdentity" class="req">required</span></span>
          <input v-model="form.gitEmail" type="email" />
          <small v-if="invalid.gitEmail" class="error">{{ invalid.gitEmail }}</small>
          <small v-else-if="betterEmail" class="warn">
            Did you mean <strong>{{ betterEmail }}</strong>?
            <button type="button" class="positive small" @click="form.gitEmail = betterEmail">Use it</button>
          </small>
          <small v-else-if="inheritedEmail" class="field-help">Default: {{ inheritedEmail }}</small>
        </label>
      </div>

      <h2>How do its tests run?</h2>
      <p class="muted">
        Workflows run this to check a change, and fix what fails.
        <template v-if="detectedTest && testCommand === detectedTest">Found in the repo.</template>
        Leave it empty if the repo has no tests: test steps are then skipped, and PRs say so.
      </p>
      <label class="field">
        <span>Test command</span>
        <input v-model="testCommand" class="mono" />
        <small class="field-help">{{ inheritedTest ? `Default: ${inheritedTest}` : 'e.g. make test' }}</small>
      </label>

      <div class="actions">
        <button @click="step = 2">Back</button>
        <span class="spacer" />
        <button @click="skip">Skip for now</button>
        <button class="positive" :disabled="identityMissing || !!invalid.gitEmail || busy" @click="toConnectors">Next</button>
      </div>
    </section>

    <section v-else class="card">
      <div class="pad">
        <h2 class="first">Connect your tools <span class="faint">optional</span></h2>
        <p class="muted">
          Workflows like <code>ticket-to-pr</code> read a ticket and open a pull request. Turn on what {{ projectName(project) }} uses; skip this if you don't
          need it yet.
        </p>
      </div>
      <template v-for="g in groups" :key="g.key">
        <h3 class="group pad">{{ g.title }}</h3>
        <template v-for="k in g.kinds" :key="k.name">
          <ConnectorCard
            v-if="connectors[k.name]"
            class="row"
            :project="project"
            :kind="k"
            :form="connectors[k.name]!"
            :saved="!!ps?.settings.connectors?.[k.name]"
            :inherited="ps?.settings.connectors?.[k.name] ? undefined : ps?.effective?.connectors?.[k.name]?.scope"
            :testable="connectorsSaved && !!ps?.effective?.connectors?.[k.name]"
            :problems="invalid"
          />
        </template>
      </template>
      <div v-if="offerImport" class="pad">
        <h2 class="first">Add your first workflow</h2>
        <ImportConfirmation :key="project" :project="project" kind="workflow" name="ticket-to-pr" @imported="offerImport = false">Import ticket-to-pr</ImportConfirmation>
      </div>
      <div class="pad actions">
        <button @click="step = 3">Back</button>
        <span class="spacer" />
        <template v-if="connectorsSaved">
          <span class="ok">Saved. Test them above.</span>
          <button class="positive" @click="finish">Finish</button>
        </template>
        <template v-else>
          <button @click="finish">{{ anyConnector ? 'Skip connectors' : 'Finish without connectors' }}</button>
          <button v-if="anyConnector" class="positive" :disabled="busy || Object.keys(invalid).length > 0" @click="saveConnectors">Save</button>
        </template>
      </div>
    </section>

    <p v-if="error" class="banner bad">{{ error }}</p>
    <ul v-if="problems.length" class="problems">
      <li v-for="(p, i) in problems" :key="i" class="error">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
    </ul>

    <AddProjectDialog v-model:open="adding" :different="usable.length > 0" skippable @added="added" @skip="skip" />
  </div>
</template>

<style scoped>
.group {
  margin: 0;
  padding-top: var(--space-4);
  padding-bottom: 0;
  font-size: var(--text-base);
  font-weight: 600;
  color: var(--muted);
}
button.link {
  border: none;
  background: none;
  color: var(--link);
  padding: var(--space-1) 0;
}
.stepper {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin: var(--space-6) 0 var(--space-5);
}
.item {
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.item.last {
  flex: none;
}
.trigger {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  border: none;
  background: none;
  padding: 0;
  text-align: left;
}
.indicator {
  width: 26px;
  height: 26px;
  border-radius: 999px;
  display: grid;
  place-items: center;
  border: 1px solid var(--border-strong);
  background: var(--surface);
  font-size: var(--text-base);
  font-weight: 600;
}
.item[data-state='active'] .indicator {
  background: var(--strong);
  border-color: var(--strong);
  color: var(--on-strong);
}
.item[data-state='completed'] .indicator {
  background: var(--ok-bg);
  border-color: var(--ok-border);
  color: var(--ok);
}
.labels {
  display: flex;
  flex-direction: column;
}
.title {
  font-weight: 600;
  font-size: var(--text-base);
}
.labels > * {
  margin: 0;
}
.separator {
  flex: 1;
  min-width: 24px;
  height: 1px;
  background: var(--border-strong);
}
.pad {
  padding: var(--space-4) var(--space-5);
}
h2.first {
  margin-top: 0;
  text-transform: none;
  letter-spacing: normal;
  font-size: var(--text-md);
  color: var(--text);
}
.picked {
  margin: var(--space-4) 0;
}
.choices {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-4) 0;
}
.choice {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  text-align: left;
  padding: var(--space-2) var(--space-3);
}
.choice[data-state='checked'] {
  border-color: var(--text);
}
.choice:disabled {
  opacity: 0.55;
}
.radio {
  width: 14px;
  height: 14px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  flex: none;
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--text);
}
.path {
  margin-left: var(--space-3);
}
.actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-4);
}
.pad.actions {
  margin-top: 0;
  border-top: 1px solid var(--border);
}
.spacer {
  flex: 1;
}
.ok {
  color: var(--ok);
}
.problems {
  padding-left: var(--space-5);
}
.grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
  margin: var(--space-4) 0;
}
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.req {
  margin-left: var(--space-2);
  font-size: var(--text-xs);
  color: var(--you);
}
.warn {
  color: var(--you);
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
</style>
