<script setup lang="ts">
// Start a run: pick a project and a workflow, fill its inputs, and
// optionally override its vars.
import When from '../components/When.vue'
import { useKept } from '../kept'
import { currentProject, pickProject, setCurrentProject, projectName, knownProjects, startProject } from '../project'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import CheckBox from '../components/CheckBox.vue'
import ChoiceGroup from '../components/ChoiceGroup.vue'
import ChoiceItem from '../components/ChoiceItem.vue'
import Field from '../components/Field.vue'
import PageHeader from '../components/PageHeader.vue'
import SelectBox from '../components/SelectBox.vue'
import Tip from '../components/Tip.vue'
import { toast } from '../toast'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError, type Input, type Problem, type Project, type Run, type WorkflowInfo, type WorkItem } from '../api'
import { readable, shortURL } from '../format'
import { sameInputRuns } from '../triggers'
import { varText, varValue } from '../vars'

const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>(knownProjects.value)
const loadedProjects = ref(projects.value.length > 0)
const workflows = ref<WorkflowInfo[]>([])
const project = ref(startProject(route.query.project))
const workflow = ref(String(route.query.workflow ?? ''))
// The New connector link opens this built-in directly.
const connectorBuilder = route.query.workflow === 'build-connector'
/** The workflows to choose from, as last seen. */
const lastWorkflows = useKept<WorkflowInfo[]>('start.workflows', [], () => `${project.value}/${connectorBuilder}`)
const inputs = ref<Record<string, unknown>>({})
const vars = ref<Record<string, string>>({})
// A workflow that continues a PR needs the work item whose PR it is.
const workItems = ref<WorkItem[]>([])
const loadedWorkItems = ref(false)
const workItem = ref('')
const problems = ref<Problem[]>([])
const error = ref<string>()
const busy = ref(false)

const chosen = computed(() => workflows.value.find((w) => w.name === workflow.value))
const blocking = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => !p.Warning)

onMounted(async () => {
  try {
    projects.value = (await api.projects()).data
    loadedProjects.value = true
    // The project the link names, else the one you're working on.
    project.value = pickProject(project.value, currentProject.value, projects.value)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
})

watch(
  project,
  async (p) => {
    setCurrentProject(p)
    workflows.value = []
    if (!p) return
    try {
      const loading = api.workflows(p)
      // The last ones at once, after the page is set up: its fields follow the choice.
      await nextTick()
      if (p !== project.value) return
      workflows.value = lastWorkflows.value
      const next = (await loading).data.filter((w) => w.startable && (connectorBuilder ? w.name === 'build-connector' : w.source.origin === 'project'))
      if (p !== project.value) return
      // Only when they changed: a new list empties the fields you may be filling in.
      if (JSON.stringify(next) !== JSON.stringify(workflows.value)) workflows.value = next
      lastWorkflows.value = next
      if (!workflows.value.some((w) => w.name === workflow.value)) workflow.value = ''
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
    }
  },
  { immediate: true },
)

// Earlier runs of the workflow in the project, to warn when one already
// had the inputs you entered.
const earlierRuns = ref<Run[]>([])
const entered = computed(() => {
  const out: Record<string, unknown> = {}
  for (const i of chosen.value?.inputs ?? []) {
    const v = inputs.value[i.name]
    if (!(i.has_default && v === i.default)) out[i.name] = v
  }
  return out
})
const already = computed(() => sameInputRuns(earlierRuns.value, entered.value))

watch(chosen, async (w) => {
  earlierRuns.value = []
  if (w) {
    try {
      earlierRuns.value = (await api.runs({ project: project.value, workflow: w.name, limit: 500 })).data
    } catch {
      // the warning is a hint
    }
  }
})

// The open work items with a PR to continue, for a workflow that needs one.
watch(chosen, async (w) => {
  workItems.value = []
  loadedWorkItems.value = false
  workItem.value = ''
  if (!w?.continues_work_item) return
  try {
    workItems.value = (await api.workItems(project.value)).data.filter((i) => i.branch)
    if (workItems.value.length === 1) workItem.value = workItems.value[0]!.key
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loadedWorkItems.value = true
  }
})

const workItemLabel = (i: WorkItem) => [i.key, ...(i.links ?? []).filter((l) => l !== i.key).map(shortURL)].join(' · ')

watch(chosen, (w) => {
  problems.value = []
  error.value = undefined
  const next: Record<string, unknown> = {}
  for (const i of w?.inputs ?? []) next[i.name] = i.has_default ? i.default : i.type === 'boolean' ? false : ''
  inputs.value = next
  vars.value = Object.fromEntries((w?.vars ?? []).map((v) => [v.name, varText(v.default)]))
})

/** Inputs as the API wants them: numbers as numbers, objects parsed; empty optional ones left out. */
function inputValues(): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const i of chosen.value?.inputs ?? []) {
    const v = inputs.value[i.name]
    if (v === '' || v === undefined) continue
    if (i.type === 'number') out[i.name] = Number(v)
    else if (i.type === 'object' && typeof v === 'string') out[i.name] = JSON.parse(v)
    else out[i.name] = v
  }
  return out
}

/** Vars you changed, as the kind of value each default is. */
function varValues(): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const v of chosen.value?.vars ?? []) {
    const s = vars.value[v.name] ?? ''
    if (s === varText(v.default)) continue
    out[v.name] = varValue(s, v.default)
  }
  return out
}

async function start() {
  busy.value = true
  error.value = undefined
  problems.value = []
  try {
    const { data } = await api.startRun({
      project: project.value,
      workflow: workflow.value,
      inputs: inputValues(),
      vars: varValues(),
      work_item: chosen.value?.continues_work_item ? workItem.value : undefined,
    })
    toast('Run started', 'ok')
    await router.push(`/runs/${encodeURIComponent(data.id)}`)
  } catch (e) {
    if (e instanceof ApiError) problems.value = e.problems
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

/** The Settings section a problem's field is set in, if it's one. */
const settingsSection = (field?: string) => (field && ['git', 'commands'].includes(field.split('.')[0]!) ? field.split('.')[0] : '')

function inputOptions(i: Input) {
  const options = (i.values ?? []).map((value) => ({
    value,
    label: i.options?.[value]?.label || value,
    description: i.options?.[value]?.description,
  }))
  if (!i.required && !i.has_default) options.unshift({ value: '', label: '—', description: undefined })
  return options
}

/** Choices with descriptions are radio buttons, below the input's own description. */
const asRadios = (i: Input) => i.type === 'enum' && inputOptions(i).some((o) => o.description)

/** An input's or var's label, else its name in words. */
const fieldLabel = (f: { name: string; label?: string }) => f.label || readable(f.name)

const inputType = (i: Input) => (i.type === 'number' ? 'number' : 'text')
</script>

<template>
  <div class="page narrow">
    <PageHeader title="Start a run" :project="project ? projectName(project) : undefined" />
    <form class="card form" @submit.prevent="start">
      <p v-if="loadedProjects && !project" class="faint">No project to run on yet. <RouterLink to="/projects">Add a project</RouterLink> first.</p>

      <Field v-if="project" label="Workflow" tag="div">
        <span v-if="connectorBuilder">Build connector</span>
        <SelectBox
          v-else
          aria-label="Workflow"
          v-model="workflow"
          required
          placeholder="Choose a workflow"
          :options="workflows.map((w) => ({ value: w.name, label: blocking(w).length ? `${w.name} (has problems)` : w.name, disabled: blocking(w).length > 0 }))"
        />
      </Field>

      <template v-if="chosen">
        <p v-if="chosen.description" class="muted">{{ chosen.description }}</p>
        <p v-if="chosen.changes?.length" class="banner you">
          Some files this workflow uses changed since you accepted them. Runs use the accepted versions:
          <RouterLink :to="{ path: '/workflows', query: { project } }">review and accept the changes</RouterLink> first.
        </p>

        <Field v-if="chosen.continues_work_item" label="Pull request" required tag="div">
          <p v-if="loadedWorkItems && !workItems.length" class="faint">
            No open PRs that Minimill opened in {{ project }}. Run a workflow that opens one first.
          </p>
          <SelectBox
            v-else
            v-model="workItem"
            required
            placeholder="Choose the PR"
            aria-label="Pull request"
            :options="workItems.map((i) => ({ value: i.key, label: workItemLabel(i) }))"
          />
        </Field>

        <Field
          v-for="i in chosen.inputs ?? []"
          :key="i.name"
          :label="fieldLabel(i)"
          :help="asRadios(i) ? undefined : i.description"
          :required="i.required"
          :tag="i.type === 'enum' || i.type === 'boolean' ? 'div' : 'label'"
        >
          <template v-if="asRadios(i)">
            <small v-if="i.description" class="field-help">{{ i.description }}</small>
            <ChoiceGroup
              :model-value="i.required && inputs[i.name] === '' ? undefined : String(inputs[i.name] ?? '')"
              :aria-label="fieldLabel(i)"
              :name="i.name"
              :required="i.required"
              @update:model-value="(v) => (inputs[i.name] = v)"
            >
              <ChoiceItem v-for="o in inputOptions(i)" :key="o.value" :value="o.value" :description="o.description">{{ o.label }}</ChoiceItem>
            </ChoiceGroup>
          </template>
          <SelectBox
            v-else-if="i.type === 'enum'"
            :model-value="String(inputs[i.name] ?? '')"
            :aria-label="fieldLabel(i)"
            :required="i.required"
            :options="inputOptions(i)"
            @update:model-value="(v) => (inputs[i.name] = v)"
          />
          <CheckBox v-else-if="i.type === 'boolean'" :model-value="!!inputs[i.name]" :aria-label="fieldLabel(i)" @update:model-value="(v: boolean) => (inputs[i.name] = v)">{{ fieldLabel(i) }}</CheckBox>
          <textarea v-else-if="i.type === 'object'" v-model="inputs[i.name] as string" rows="3" placeholder="JSON" :required="i.required" />
          <input v-else v-model="inputs[i.name]" :type="inputType(i)" :required="i.required" />
        </Field>

        <details v-if="chosen.vars?.length">
          <summary>Advanced settings</summary>
          <Field v-for="v in chosen.vars" :key="v.name" :label="fieldLabel(v)" :help="v.description">
            <input v-model="vars[v.name]" class="mono" />
          </Field>
        </details>
      </template>

      <div v-if="error" class="banner bad">
        <template v-if="!problems.length">{{ error }}</template>
        <ul v-else>
          <li v-for="(p, n) in problems" :key="n">
            <template v-if="settingsSection(p.Field)">
              {{ p.Message }}
              <RouterLink :to="{ path: '/settings', query: { project }, hash: `#${settingsSection(p.Field)}` }">Open Settings</RouterLink>
            </template>
            <template v-else><code v-if="p.Field">{{ p.Field }}</code> {{ p.Message }}</template>
          </li>
        </ul>
      </div>

      <div v-if="already.length" class="banner you">
        <strong>{{ workflow }} already ran with these inputs</strong> in {{ projectName(project) }}:
        <template v-for="(r, n) in already.slice(0, 3)" :key="r.id"
          >{{ n ? ', ' : ' ' }}<RouterLink :to="`/runs/${encodeURIComponent(r.id)}`" class="mono">{{ r.id }}</RouterLink> ({{ r.status }}<template v-if="r.created_at">, <When :at="r.created_at" /></template>)</template
        ><template v-if="already.length > 3"> and {{ already.length - 3 }} more</template>. Starting is still allowed.
      </div>
      <div>
        <Tip :text="!chosen ? 'Choose a workflow first' : chosen.continues_work_item && !workItem ? 'Choose the PR first' : undefined">
          <span class="tip-wrap">
            <button class="positive" type="submit" :disabled="busy || !chosen || (chosen.continues_work_item && !workItem)">
              {{ already.length ? 'Start anyway' : 'Start run' }}
            </button>
          </span>
        </Tip>
      </div>
    </form>
  </div>
</template>

<style scoped>
.form {
  padding: var(--space-5) var(--space-6);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
details .field {
  margin-top: var(--space-3);
}
summary {
  cursor: pointer;
  font-weight: 500;
}
</style>
