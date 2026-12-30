<script setup lang="ts">
// Settings: a project's own settings,
// kept in ~/.minimill/projects/<project>.yaml. Empty fields fall back to your
// settings and folder configs. Saving keeps the file's comments, and
// refuses a file that changed since you opened it.
import { useKept } from '../kept'
import { currentProject, knownProjects, pickProject, setCurrentProject, projectName, startProject } from '../project'
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { api, ApiError, type BaseRuleTest, type ConnectorKind, type JsonSchema, type Problem, type Project, type ProjectSettings, type Setup } from '../api'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import DefaultChoice from '../components/DefaultChoice.vue'
import EmptyState from '../components/EmptyState.vue'
import Field from '../components/Field.vue'
import InfoTip from '../components/InfoTip.vue'
import PageHeader from '../components/PageHeader.vue'
import Tip from '../components/Tip.vue'
import { toast } from '../toast'
import RuntimeList from '../components/RuntimeList.vue'
import RuntimeLogin from '../components/RuntimeLogin.vue'
import SelectBox from '../components/SelectBox.vue'
import ToggleSwitch from '../components/ToggleSwitch.vue'
import { strictDisabled } from '../strictOff'
import { wholeNumber } from '../agentEdit'
import {
  baseRuleOf,
  defaultAgentLimit,
  emailSuggestion,
  fieldValueText,
  formFromDoc,
  formChanged,
  formProblems,
  loginForm,
  noBranchReason,
  projectTrackers,
  saveForm,
  ticketFields,
  type SettingsForm,
} from '../settings'

const route = useRoute()
const router = useRouter()
const projects = ref<Project[]>(knownProjects.value)
const projectsLoaded = ref(projects.value.length > 0)
const project = ref(startProject(route.query.project))
const setup = useKept<Setup | undefined>('setup', undefined)
const ps = useKept<ProjectSettings | undefined>('settings', undefined, () => project.value)
const form = reactive<SettingsForm>(formFromDoc({}))
const error = ref<string>()
const problems = ref<Problem[]>([])
const stale = ref(false)
const saving = ref(false)
const saved = ref(false)
const importing = ref<{ name: string; yaml: string }>()
const importOpen = computed({ get: () => !!importing.value, set: (v) => !v && (importing.value = undefined) })

// The page's sections, in a nav on the left; the one in view is marked.
const sections = [
  { id: 'runtime', label: 'Agent runtime' },
  { id: 'git', label: 'Git' },
  { id: 'commands', label: 'Commands' },
  { id: 'limits', label: 'Limits and environment' },
  { id: 'run-data', label: 'Run data' },
  { id: 'strict', label: 'Strict mode' },
  { id: 'files', label: 'Settings file' },
]
const section = ref('runtime')
function goSection(id: string) {
  section.value = id
  document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
function onScroll() {
  let found = sections[0]!.id
  for (const sec of sections) {
    const el = document.getElementById(sec.id)
    if (el && el.getBoundingClientRect().top < 120) found = sec.id
  }
  // At the bottom, the last sections can't scroll up to the top: mark the last.
  if (window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 4) found = sections[sections.length - 1]!.id
  section.value = found
}
onMounted(() => window.addEventListener('scroll', onScroll, { passive: true }))
onUnmounted(() => window.removeEventListener('scroll', onScroll))

const current = computed(() => projects.value.find((p) => p.id === project.value))
const original = computed(() => ps.value?.settings ?? {})
const eff = computed(() => ps.value?.effective)
const invalid = computed(() => formProblems(form))
/** Detected commands not in the form yet: offered, never saved unasked. */
const suggested = computed(() => Object.entries(ps.value?.detected ?? {}).filter(([n]) => !form.commands.some((c) => c.name.trim() === n)))
const betterEmail = computed(() => emailSuggestion(form.gitEmail))
const noTest = computed(() => !form.commands.some((c) => c.name.trim() === 'test' && c.command.trim()) && !eff.value?.repo.commands?.test)
// Base branch from ticket: the fields come from the project trackers' ticket schemas.
const kinds = ref<ConnectorKind[]>([])
const ticketSchemas = ref<Record<string, JsonSchema | undefined>>({})
const trackers = computed(() => projectTrackers(eff.value, kinds.value))
const baseFields = computed(() => {
  const names = ticketFields(trackers.value.map((k) => ticketSchemas.value[k.name]))
  if (form.baseField && !names.includes(form.baseField)) names.push(form.baseField)
  return names
})
/** The save's problems about the rule, shown next to their fields, by field. */
const baseKeys = { 'base_from_ticket.field': 'baseField', 'base_from_ticket.regex': 'baseRegex', 'base_from_ticket.branch': 'baseBranch' } as const
const baseProblems = computed(() => {
  const out: Record<string, string> = {}
  for (const p of problems.value) {
    const key = baseKeys[p.Field as keyof typeof baseKeys]
    if (key) out[key] = out[key] ? `${out[key]} ${p.Message}` : p.Message
  }
  return out
})
const otherProblems = computed(() => problems.value.filter((p) => !(p.Field && p.Field in baseKeys)))
const testTicket = ref('')
const testing = ref(false)
const testResult = ref<BaseRuleTest>()

async function loadTicketSchemas() {
  for (const k of trackers.value) {
    if (k.name in ticketSchemas.value) continue
    const own = k.operations['tracker.ticket.get']
    try {
      const d = (await api.connector(k.name)).data.connector
      ticketSchemas.value = { ...ticketSchemas.value, [k.name]: d.reads.find((r) => r.name === own)?.output_schema }
    } catch {
      ticketSchemas.value = { ...ticketSchemas.value, [k.name]: undefined }
    }
  }
}
watch(trackers, () => void loadTicketSchemas())

async function testRule() {
  testing.value = true
  testResult.value = undefined
  const rule = baseRuleOf(form)
  try {
    testResult.value = (await api.testBaseRule(project.value, testTicket.value.trim(), rule?.field && rule.regex ? rule : undefined)).data
  } catch (e) {
    testResult.value = { error: e instanceof Error ? e.message : String(e) }
  } finally {
    testing.value = false
  }
}

// Each default-or-custom choice: the radio's value is kept apart from the
// fields, so choosing custom with empty fields doesn't flip back. Choosing
// the default empties the fields and keeps what they held, to give back if
// you choose custom again.
const identity = ref<'default' | 'custom'>('default')
const baseMode = ref<'default' | 'custom'>('default')
const limitMode = ref<'default' | 'custom'>('default')
const keepMode = ref<'default' | 'custom' | 'forever'>('default')
const ticketRule = ref(false)
const kept = { gitName: '', gitEmail: '', base: '', agentLimit: '', baseField: '', baseRegex: '', baseBranch: '', keepDays: '' }
function keep(keys: (keyof typeof kept)[], on: boolean) {
  for (const k of keys) {
    if (on) form[k] ||= kept[k]
    else {
      kept[k] = form[k]
      form[k] = ''
    }
  }
}
watch(identity, (m) => keep(['gitName', 'gitEmail'], m === 'custom'))
watch(baseMode, (m) => keep(['base'], m === 'custom'))
watch(limitMode, (m) => keep(['agentLimit'], m === 'custom'))
watch(keepMode, (m) => {
  form.keepForever = m === 'forever'
  keep(['keepDays'], m === 'custom')
})
// Only a whole number above 0 can be typed: anything else is undone.
function typeDays(e: Event) {
  const input = e.target as HTMLInputElement
  if (wholeNumber(input.value) === undefined) input.value = form.keepDays
  else form.keepDays = input.value
}
function typeLimit(e: Event) {
  const input = e.target as HTMLInputElement
  if (wholeNumber(input.value) === undefined) input.value = form.agentLimit
  else form.agentLimit = input.value
}
/** How many agents this project could run at once without a limit of its own. */
const defaultLimit = computed(() => defaultAgentLimit(original.value, eff.value))
watch(ticketRule, (on) => keep(['baseField', 'baseRegex', 'baseBranch'], on))
/** What commits use without this project's own name and email: outer settings, else git's. */
const defaultGit = computed(() => {
  const own = original.value.git
  const outer = own?.user_name || own?.user_email ? undefined : eff.value?.git
  return { name: outer?.user_name || ps.value?.checkout_git?.user_name, email: outer?.user_email || ps.value?.checkout_git?.user_email }
})
/** The base branch without this project's own: from outer settings, or empty for the remote's default. */
const defaultBase = computed(() => (original.value.base ? '' : (eff.value?.repo.base ?? '')))
/** Applied from shows only when more than this project's file applies. */
const otherSources = computed(() => (eff.value?.sources ?? []).filter((s) => s !== ps.value?.file).length > 0)

const dirty = computed(() => !!ps.value && formChanged(original.value, form))

// The model logins strict mode needs: the runtimes that take one.
const loginKinds = computed(() => Object.fromEntries((setup.value?.runtimes ?? []).flatMap((r) => (r.logins?.length ? [[r.name, r.logins]] : []))))
function addLogins() {
  for (const [name, kinds] of Object.entries(loginKinds.value)) {
    form.logins[name] ??= loginForm()
    form.logins[name].kind ||= kinds[0]!.kind
  }
}
watch(loginKinds, addLogins)
/** The runtime agents use when their own file names none. */
const defaultRuntime = computed(() => form.runtime || (original.value.runtime ? setup.value?.runtime : eff.value?.runtime) || setup.value?.runtime)

function fill(next: ProjectSettings) {
  ps.value = next
  const f = formFromDoc(next.settings)
  // The choices first: their watchers run later and find the fields as saved.
  identity.value = f.gitName || f.gitEmail ? 'custom' : 'default'
  baseMode.value = f.base ? 'custom' : 'default'
  limitMode.value = f.agentLimit ? 'custom' : 'default'
  keepMode.value = f.keepForever ? 'forever' : f.keepDays ? 'custom' : 'default'
  ticketRule.value = !!(f.baseField || f.baseRegex || f.baseBranch)
  Object.assign(kept, { gitName: '', gitEmail: '', base: '', agentLimit: '', baseField: '', baseRegex: '', baseBranch: '', keepDays: '' })
  Object.assign(form, f)
  addLogins()
  stale.value = false
}

/** Loads the settings. A refresh keeps what you changed meanwhile: saving then says if the file did too. */
async function load(refresh = false) {
  error.value = undefined
  problems.value = []
  saved.value = false
  const p = project.value
  if (!p) return
  try {
    const { data } = await api.projectSettings(p)
    if (p !== project.value || (refresh && dirty.value)) return
    fill(data)
    // A link to a section, such as #commands from a skipped test step.
    if (route.hash) {
      await nextTick()
      document.querySelector(route.hash)?.scrollIntoView({ block: 'center' })
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function loadProjects() {
  projects.value = (await api.projects()).data
  projectsLoaded.value = true
  // The project the link names, else the one you're working on.
  project.value = pickProject(project.value, currentProject.value, projects.value, true)
}

async function save() {
  saving.value = true
  error.value = undefined
  problems.value = []
  saved.value = false
  try {
    fill(await saveForm(project.value, original.value, form, ps.value?.hash))
    saved.value = true
    toast('Saved', 'ok')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    if (e instanceof ApiError) {
      problems.value = e.problems
      stale.value = e.status === 409
    }
  } finally {
    saving.value = false
  }
}

// Leaving with unsaved changes asks first: in the page's own dialog, or in
// the browser's when you reload or close the tab.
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
onBeforeRouteLeave(() => !dirty.value || askLeave())
onBeforeRouteUpdate((to) => to.query.project === route.query.project || !dirty.value || askLeave(String(to.query.project ?? '')))
function onUnload(ev: BeforeUnloadEvent) {
  if (dirty.value) ev.preventDefault()
}
onMounted(() => window.addEventListener('beforeunload', onUnload))
onUnmounted(() => window.removeEventListener('beforeunload', onUnload))

async function onImportFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (file) importing.value = { name: file.name, yaml: await file.text() }
}

async function doImport() {
  const res = await api.importProjectSettings(project.value, importing.value!.yaml, ps.value?.hash)
  fill(res.data)
}

function opened(p: string) {
  setCurrentProject(p)
  if (route.query.project !== (p || undefined)) void router.replace({ query: p ? { project: p } : {}, hash: route.hash })
}
watch(project, (p) => {
  opened(p)
  if (ps.value) fill(ps.value)
  void load(true)
})
// The settings as last seen, at once; then as they are now.
if (ps.value) fill(ps.value)
onMounted(async () => {
  if (project.value) void load(true)
  void api.setup().then((r) => (setup.value = r.data)).catch(() => {})
  await loadProjects()
  opened(project.value)
  try {
    kinds.value = (await api.connectorKinds()).data.connectors
  } catch {
    // No field list: the rule's field stays as saved.
  }
})

</script>

<template>
  <div class="page">
    <PageHeader sticky title="Project settings" :project="project ? projectName(project) : undefined">
      <template v-if="ps" #actions>
        <span v-if="saving" class="save-state" role="status">Saving…</span>
        <span v-else-if="dirty" class="save-state" role="status">Unsaved changes</span>
        <span v-else-if="saved" class="save-state ok" role="status">Saved</span>
        <button v-if="dirty" :disabled="saving" @click="load()">Discard</button>
        <Tip :text="Object.keys(invalid).length ? 'Fix the fields marked in red first' : !dirty ? 'Nothing to save' : undefined">
          <span class="tip-wrap">
            <button class="positive" :disabled="!dirty || saving || Object.keys(invalid).length > 0" @click="save">Save</button>
          </span>
        </Tip>
      </template>
    </PageHeader>

    <div v-if="projectsLoaded && !projects.length" class="card">
      <EmptyState text="No projects yet">
        <RouterLink class="button positive" to="/projects">Add your first project</RouterLink>
      </EmptyState>
    </div>

    <template v-else-if="ps">
      <p v-if="current?.broken" class="banner bad">{{ current.broken }}</p>
      <div v-if="error || problems.length || (ps.problems?.length && !problems.length) || stale" class="banner bad">
        <p v-if="error">{{ error }}</p>
        <ul v-if="otherProblems.length" class="problems">
          <li v-for="(p, i) in otherProblems" :key="i">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
        </ul>
        <p v-if="ps.problems?.length && !problems.length">
          A settings file for this project has problems: {{ ps.problems.map((p) => p.Message).join('; ') }}
        </p>
        <p v-if="stale">The file changed since you opened it. <button class="link" @click="load()">Reload</button></p>
      </div>
      <div class="layout">
      <nav class="sections" aria-label="Sections">
        <a v-for="sec in sections" :key="sec.id" :href="`#${sec.id}`" :class="{ on: section === sec.id }" @click.prevent="goSection(sec.id)">{{ sec.label }}</a>
      </nav>
      <div class="body">

      <section id="runtime">
        <header class="sec-head">
          <h2>Agent runtime</h2>
          <p>The program that runs this project's agents, such as Claude Code or Codex.</p>
        </header>
        <div class="card pad">
          <Field
            label="Default runtime"
            info="Agents in this project use this runtime. An agent that names its own runtime keeps it. Default uses the runtime from your own settings."
            tag="div"
          >
            <SelectBox
              v-model="form.runtime"
              aria-label="Default runtime"
              :options="[
                { value: '', label: original.runtime ? 'Default, from your settings or folder configs' : `Default (${eff?.runtime ?? setup?.runtime})` },
                ...(setup?.runtimes ?? []).map((r) => ({ value: r.name, label: r.name })),
              ]"
            />
          </Field>
          <div class="field runtimes">
            <span class="field-label">Runtimes on this computer</span>
            <RuntimeList :runtimes="setup?.runtimes ?? []" />
          </div>
        </div>
      </section>

      <section id="git">
        <header class="sec-head">
          <h2>Git</h2>
          <p>Who commits, and which branch each run starts from.</p>
        </header>
        <div class="card pad stack">
          <DefaultChoice
            v-model="identity"
            label="Commit author"
            info="The name and email on the commits agents make in this project. Git's own settings are used unless you set them here."
            custom-label="Set name and email"
            :default-value="defaultGit.name || defaultGit.email ? `${defaultGit.name || 'no name'} · ${defaultGit.email || 'no email'}` : 'no name or email set in git'"
          >
            <template #fields>
              <Field label="Name">
                <input v-model="form.gitName" />
              </Field>
              <Field label="Email" :error="invalid.gitEmail">
                <input v-model="form.gitEmail" type="email" />
                <small v-if="!invalid.gitEmail && betterEmail" class="warn">
                  Did you mean <strong>{{ betterEmail }}</strong>?
                  <button type="button" class="positive small" @click.prevent="form.gitEmail = betterEmail">Use it</button>
                </small>
              </Field>
            </template>
          </DefaultChoice>

          <DefaultChoice
            v-model="baseMode"
            label="Base branch"
            info="Each run makes its own branch from this one, and its pull request targets it."
            custom-label="Set branch"
            :default-value="defaultBase || `the remote's default branch`"
            wide
          >
            <input v-model="form.base" class="mono" aria-label="Branch" />
          </DefaultChoice>

          <div id="base-rule" class="rule">
            <ToggleSwitch v-model="ticketRule">
              <span class="field-label"
                >Let a ticket choose the base branch<InfoTip
                  text="For tickets that must land on another branch, such as a fix for a release. Minimill reads one field of the ticket and looks for the regex. If it matches, the run starts from the branch it names. If not, it uses the base branch above."
                  label="About the ticket rule"
              /></span>
              <small class="field-help">{{ ticketRule ? 'A matching ticket picks the branch.' : 'Off: every run starts from the base branch above.' }}</small>
            </ToggleSwitch>
            <div v-if="ticketRule" class="nested rule-body">
              <div class="grid three">
                <Field label="Ticket field" :error="invalid.baseField || baseProblems.baseField" tag="div">
                  <SelectBox
                    v-model="form.baseField"
                    aria-label="Ticket field"
                    :options="[{ value: '', label: 'Choose…' }, ...baseFields.map((f) => ({ value: f, label: f }))]"
                  />
                </Field>
                <Field
                  label="Regex"
                  info="A regular expression to find in the field. Put the branch part in parentheses to capture it."
                  :error="invalid.baseRegex || baseProblems.baseRegex"
                  help="For example: base:(.+)"
                >
                  <input v-model="form.baseRegex" class="mono" />
                </Field>
                <Field
                  label="Branch"
                  info="The branch name to build. $1 is the first captured group. Empty: the first group, or the whole match."
                  :error="baseProblems.baseBranch"
                  help="For example: release/$1"
                >
                  <input v-model="form.baseBranch" class="mono" />
                </Field>
              </div>
              <div class="field">
                <span class="field-label">Try it on a ticket</span>
                <form class="test-row" @submit.prevent="testRule">
                  <input v-model="testTicket" class="mono" aria-label="Ticket" />
                  <Tip :text="testTicket.trim() ? undefined : 'Type a ticket first'">
                    <span class="tip-wrap">
                      <button type="submit" :disabled="testing || !testTicket.trim()">{{ testing ? 'Testing…' : 'Test' }}</button>
                    </span>
                  </Tip>
                </form>
                <dl v-if="testResult && !testResult.error" class="test-result" role="status">
                  <dt class="cap">{{ testResult.field }}</dt>
                  <dd class="mono">{{ fieldValueText(testResult.value) }}</dd>
                  <dt>Branch</dt>
                  <dd v-if="testResult.branch" class="mono">{{ testResult.branch }}</dd>
                  <dd v-else class="faint">None. {{ noBranchReason(testResult) }}</dd>
                </dl>
                <small v-else-if="testResult?.error" class="field-error" role="status">{{ testResult.error }}</small>
              </div>
            </div>
          </div>
        </div>
      </section>

      <section id="commands">
        <header class="sec-head">
          <h2>Commands</h2>
          <p>Shell commands that workflow steps run in the repo.</p>
        </header>
        <div class="card pad stack">
          <Field
            label="Setup"
            info="Runs once in a run's fresh checkout, before its first step. Use it to install dependencies."
            :help="`For example: npm ci.` + (eff?.repo.setup && !original.setup ? ` Default: ${eff.repo.setup}` : '')"
          >
            <input v-model="form.setup" class="mono" />
          </Field>
          <div class="field commands">
            <span class="field-label"
              >Named commands<InfoTip
                text="A workflow step runs a command by its name. The built-in workflows run test to check an agent's work. Without a test command, test steps are skipped."
                label="About named commands"
            /></span>
            <div v-if="form.commands.length" class="command head" aria-hidden="true">
              <small class="faint name">Name</small>
              <small class="faint">Command</small>
            </div>
            <div v-for="(c, i) in form.commands" :key="i" class="command">
              <input v-model="c.name" class="mono name" aria-label="Command name" />
              <input v-model="c.command" class="mono" aria-label="Command" />
              <button class="negative" :aria-label="`Remove command ${c.name}`" @click="form.commands.splice(i, 1)">Remove</button>
            </div>
            <small v-if="invalid.commands" class="error">{{ invalid.commands }}</small>
            <p v-for="[name, cmd] in suggested" :key="name" class="banner info suggestion">
              <span
                >Found in the repo: <strong>{{ name }}</strong> <code>{{ cmd }}</code></span
              >
              <button class="positive" @click="form.commands.push({ name, command: cmd })">Use it</button>
            </p>
            <small v-if="noTest && !suggested.length" class="faint">Without a <strong>test</strong> command, test steps are skipped.</small>
            <div>
              <button @click="form.commands.push({ name: '', command: '' })">Add command</button>
            </div>
          </div>
        </div>
      </section>

      <section id="limits">
        <header class="sec-head">
          <h2>Limits and environment</h2>
        </header>
        <div class="card pad stack">
          <DefaultChoice
            v-model="limitMode"
            label="Agents running at once"
            info="The most agents this project runs at the same time. More wait their turn. Your global limit still applies."
            custom-label="Set limit"
            :default-value="defaultLimit"
            :error="invalid.agentLimit"
            wide
          >
            <input :value="form.agentLimit" inputmode="numeric" autocomplete="off" aria-label="Limit" @input="typeLimit" />
          </DefaultChoice>
          <Field
            label="Environment variables agents see"
            info="Agents start with an almost empty environment, so your tokens stay out of reach. List the variables they may see, separated by spaces. MY_APP_* matches every name that starts with MY_APP_."
            help="For example: NODE_ENV MY_APP_*"
          >
            <input v-model="form.envPass" class="mono" />
          </Field>
        </div>
      </section>

      <section id="run-data">
        <header class="sec-head">
          <h2>Run data</h2>
          <p>Minimill deletes what a run left behind once it's old: its workspace, files, transcripts and history. Runs that are active or waiting for you are never touched.</p>
        </header>
        <div class="card pad stack">
          <DefaultChoice
            v-model="keepMode"
            label="Keep run data"
            info="Counted from when the run ended. A workspace with work that was never pushed isn't deleted unasked: Minimill asks in your inbox. Branches and pull requests on the remote are never touched."
            custom-label="Use custom (days)"
            wide
            forever-label="Keep forever"
            default-value="4 weeks"
            :error="invalid.keepDays"
          >
            <input :value="form.keepDays" inputmode="numeric" autocomplete="off" aria-label="Days" @input="typeDays" />
          </DefaultChoice>
        </div>
      </section>

      <section id="strict">
        <header class="sec-head">
          <h2>Strict mode</h2>
          <p>Extra protection for running agents on code or tickets you don't fully trust.</p>
        </header>
        <div class="card pad">
          <ToggleSwitch v-model="form.strict" :disabled="strictDisabled(form.strict, ps?.strict_unavailable)">
            <span class="field-label">Strict mode</span>
            <small v-if="ps?.strict_unavailable" class="field-help">{{ ps.strict_unavailable }}</small>
            <ul v-else class="strict-list">
              <li>Shell steps and agents in Minimill's macOS sandbox can't read your SSH keys or other credential files.</li>
              <li>Connectors and supported model logins go through Minimill's proxy.</li>
              <li>Some tools may fail in the sandbox. Turn it off if a step breaks for that reason.</li>
            </ul>
            <small v-if="!ps?.strict_unavailable" class="field-help">Off by default. A run keeps the mode it started with.</small>
            <small v-for="notice in new Set(Object.values(ps?.strict_notices ?? {}))" :key="notice" class="field-help">{{ notice }}</small>
          </ToggleSwitch>
          <template v-if="form.strict">
            <template v-for="(kinds, name) in loginKinds" :key="name">
              <RuntimeLogin
                v-if="form.logins[name]"
                :runtime="name"
                :kinds="kinds"
                :form="form.logins[name]"
                :inherited="!!eff?.runtimes?.[name]?.login && !original.runtimes?.[name]?.login"
                :needed="defaultRuntime === name"
                :error="invalid[`login.${name}`]"
              />
            </template>
          </template>
        </div>
      </section>

      <section id="files">
        <header class="sec-head">
          <h2>Settings file</h2>
          <p>This page edits one YAML file. Export it to copy these settings to another project.</p>
        </header>
        <div class="card pad files">
          <p>
            <code>{{ ps.file }}</code>
            <span v-if="!ps.hash" class="faint"> (not created yet)</span>
          </p>
          <p v-if="otherSources" class="faint">
            Applied from:
            <template v-for="(s, i) in eff!.sources" :key="s">{{ i ? ' → ' : '' }}<code>{{ s }}</code></template>. Later files override earlier ones.
          </p>
          <p class="actions">
            <a v-if="ps.hash" class="button" :href="api.exportSettingsUrl(project)" download>Export</a>
            <label class="button">
              Import…
              <input type="file" accept=".yaml,.yml" hidden @change="onImportFile" />
            </label>
          </p>
        </div>
      </section>

      </div>
      </div>
    </template>
    <p v-else-if="error" class="banner bad">{{ error }}</p>

    <ConfirmDialog v-model:open="importOpen" :title="`Replace ${projectName(project)}'s settings?`" confirm-label="Replace" cancel-label="Keep mine" :action="doImport">
      <p>
        The settings in <code>{{ importing?.name }}</code> replace this project's whole settings file. Tokens aren't in an exported file, only
        references to where they're kept.
      </p>
    </ConfirmDialog>

    <ConfirmDialog
      v-model:open="leaveOpen"
      :title="leaving?.project ? `Switch to ${projectName(leaving.project)}?` : 'Leave without saving?'"
      :confirm-label="leaving?.project ? 'Switch and discard' : 'Leave and discard'"
      cancel-label="Stay"
      danger
      :action="confirmLeave"
    >
      <p>Your changes to these settings aren't saved.</p>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.pad {
  padding: var(--space-4) var(--space-5);
}
.grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3) var(--space-5);
}
.ok {
  color: var(--ok);
}
.warn {
  color: var(--you);
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.suggestion {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  margin: 0;
}
.command {
  display: flex;
  gap: var(--space-2);
  margin: var(--space-1) 0;
}
.command .name {
  width: 140px;
}
.command input:not(.name) {
  flex: 1;
}
.test-row {
  display: flex;
  gap: var(--space-2);
}
.test-row input {
  flex: 1;
}
.test-result {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: var(--space-1) var(--space-4);
  margin: 0;
}
.test-result dt {
  color: var(--text-2);
  font-weight: 500;
}
.test-result .cap::first-letter {
  text-transform: uppercase;
}
.test-result dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.files p {
  margin: 0 0 var(--space-2);
}
.actions {
  display: flex;
  gap: var(--space-2);
}
.layout {
  display: grid;
  grid-template-columns: 160px minmax(0, 1fr);
  gap: var(--space-8);
  align-items: start;
}
.sections {
  position: sticky;
  /* Below the sticky header. */
  top: calc(var(--mobile-bar-h) + var(--space-10) + var(--space-6));
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-top: var(--space-8);
}
.sections a {
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius);
  color: var(--text-2);
  text-decoration: none;
}
.sections a:hover {
  background: var(--hover);
}
.sections a.on {
  background: var(--selected);
  color: var(--text);
  box-shadow: inset 2px 0 0 var(--accent);
}
.body section {
  scroll-margin-top: calc(var(--mobile-bar-h) + var(--space-10) + var(--space-6));
}
.stack {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.nested {
  margin: var(--space-2) 0 0 var(--space-6);
}
.rule {
  display: flex;
  flex-direction: column;
  padding-top: var(--space-5);
  border-top: 1px solid var(--border);
}
.rule-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  margin-top: var(--space-3);
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--surface-2);
}
.grid.three {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
.runtimes {
  margin-top: var(--space-4);
}
.strict-list {
  margin: var(--space-1) 0;
  padding-left: var(--space-5);
  color: var(--text-2);
}
.strict-list li + li {
  margin-top: var(--space-1);
}
.command.head {
  margin-bottom: 0;
}
.command.head .name {
  width: 140px;
  flex: none;
}
.save-state {
  font-size: var(--text-sm);
  color: var(--muted);
}
.save-state.ok {
  color: var(--ok);
}
.banner p {
  margin: 0;
}
.problems {
  margin: 0 0 var(--space-2);
  padding-left: var(--space-5);
}
@media (max-width: 767px) {
  .layout {
    grid-template-columns: minmax(0, 1fr);
  }
  .sections {
    display: none;
  }
  .grid,
  .grid.three {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
