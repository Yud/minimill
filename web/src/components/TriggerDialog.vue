<script setup lang="ts">
// Adding or editing a trigger:
// project, workflow, the query's parameters, a filter built from rows (or
// written as an expression), inputs from the event's fields, and how
// often. While you edit, it's checked against the latest event or the
// example, and says what it would do. Test does a dry run on what matches
// now (TriggerTest).
import CheckBox from './CheckBox.vue'
import Tip from './Tip.vue'
import { X } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { computed, onUnmounted, ref, watch } from 'vue'
import { api, ApiError, type EventInfo, type Trigger, type TriggerCheck, type WorkflowInfo } from '../api'
import {
  defaultInputs,
  fieldTemplate,
  fieldsOf,
  fitWorkItem,
  forSave,
  fromExpression,
  inputField,
  opLabels,
  opsFor,
  paramsOf,
  repeatWords,
  toExpression,
  type Condition,
} from '../triggers'
import { connectorLabel, eventNoun, useKinds } from '../kinds'
import SelectBox from './SelectBox.vue'
import TriggerTest from './TriggerTest.vue'

const props = defineProps<{
  connector: string
  event: EventInfo
  /** The trigger to edit, or a new one. */
  trigger: Trigger
  /** The projects that get the connector: id and name. */
  projects: { id: string; name: string }[]
  version: string
  /** Open with the test panel showing. */
  testing?: boolean
}>()
const emit = defineEmits<{ saved: [version: string, trigger: Trigger, created: boolean]; conflict: [] }>()
const open = defineModel<boolean>('open', { required: true })

const form = ref<Trigger>(JSON.parse(JSON.stringify(props.trigger)))
if (!form.value.repeat) form.value.repeat = 'never'
form.value.on.with ??= {}
form.value.inputs ??= {}
const isNew = !props.trigger.id
// An event on a PR finds the work item whose run opened it: no key to give.
const linked = !!props.event.resource
form.value.work_item = fitWorkItem(form.value, linked)
const fields = fieldsOf(props.event.payload_schema)
// An event about no ticket, such as a branch's update, has no key: each is
// its own work item, unless you give a key.
const perEvent = !linked && !fields.some((f) => f.name === 'key')
const kinds = useKinds()
// What the event is about (PR, task), from the manifests. A linked
// trigger's work item is the ticket whose run opened the PR.
const itemNoun = computed(() => eventNoun(kinds.value, form.value.on.event))
const noun = computed(() => (linked ? 'ticket' : itemNoun.value))
const resourceWord = computed(() => (linked ? itemNoun.value : ''))

// Who reports it: any connector implementing the interface event (the
// default, so the trigger keeps working with another tracker or code
// host), or only this one. Each has its own parameters.
const ownEvent = computed(() => form.value.on.event === props.event.type)
const reporters = computed(() => {
  const iface = props.event.interface
  if (!iface) return []
  const name = iface.split('.')[0] ?? ''
  const label = kinds.value?.interfaces.find((i) => i.name === name)?.label ?? name
  return [
    { value: iface, label: `Any ${label.toLowerCase()} (${iface})` },
    { value: props.event.type, label: `Only ${connectorLabel(kinds.value, props.connector)} (${props.event.type})` },
  ]
})
const reportedBy = computed({
  get: () => form.value.on.event,
  set: (v: string) => {
    form.value.on.event = v
    // Keep what the other event takes too, such as the branch.
    const takes = paramsOf(v, props.event)?.properties ?? {}
    form.value.on.with = Object.fromEntries(Object.entries(form.value.on.with ?? {}).filter(([k]) => k in takes))
  },
})
const params = computed(() => Object.entries(paramsOf(form.value.on.event, props.event)?.properties ?? {}))
const requiredParams = computed(() => new Set(paramsOf(form.value.on.event, props.event)?.required ?? []))

// The filter: rows, or the expression as text when the rows can't show it.
const parsed = fromExpression(form.value.on.if, fields)
const rows = ref<Condition[]>(parsed ?? [])
const asText = ref(parsed === undefined)
watch(
  rows,
  (r) => {
    if (!asText.value) form.value.on.if = toExpression(r, fields)
  },
  { deep: true },
)
function addRow() {
  const f = fields.find((x) => x.name === 'labels') ?? fields[0]
  if (f) rows.value.push({ field: f.name, op: opsFor(f)[0]!, value: '' })
}
function showAsText() {
  asText.value = true
}
function showAsRows() {
  const r = fromExpression(form.value.on.if, fields)
  if (r) {
    rows.value = r
    asText.value = false
  }
}
const textFits = computed(() => fromExpression(form.value.on.if, fields) !== undefined)
function setOp(c: Condition) {
  const ops = opsFor(fields.find((f) => f.name === c.field))
  if (!ops.includes(c.op)) c.op = ops[0]!
}

// Workflows of the chosen project; the startable ones can be picked.
const workflows = ref<WorkflowInfo[]>([])
const wfError = ref<string>()
const chosen = computed(() => workflows.value.find((w) => w.name === form.value.workflow))
async function loadWorkflows() {
  workflows.value = []
  wfError.value = undefined
  if (!form.value.project) return
  try {
    workflows.value = (await api.workflows(form.value.project)).data
  } catch (e) {
    wfError.value = e instanceof Error ? e.message : String(e)
  }
}
watch(() => form.value.project, loadWorkflows, { immediate: true })
if (!form.value.project && props.projects.length === 1) form.value.project = props.projects[0]!.id

// Picking a workflow gives its inputs defaults from the event's fields.
function pickWorkflow(name: string) {
  form.value.workflow = name
  const w = workflows.value.find((x) => x.name === name)
  form.value.workflow_id = w?.id || undefined
  form.value.inputs = defaultInputs(w?.inputs ?? [], fields)
}
const workflowName = computed({
  get: () => (chosen.value?.source.origin === 'project' ? form.value.workflow : ''),
  set: pickWorkflow,
})
// An input comes from a field, or is fixed text.
const fixed = '__fixed__'
function sourceOf(name: string): string {
  return inputField(form.value.inputs?.[name]) ?? fixed
}
function setSource(name: string, v: string) {
  form.value.inputs![name] = v === fixed ? '' : fieldTemplate(v)
}
const sourceOptions = [...fields.map((f) => ({ value: f.name, label: `the ${f.name}` })), { value: fixed, label: 'fixed text' }]

const repeatOptions = computed(() => (['never', 'after_failure', 'always'] as const).map((r) => ({ value: r, label: repeatWords(r, noun.value) })))
const repeat = computed({ get: () => form.value.repeat || 'never', set: (v) => (form.value.repeat = v) })

// The check, while you edit.
const check = ref<TriggerCheck>()
const checkError = ref<string>()
let timer: ReturnType<typeof setTimeout> | undefined
watch(
  form,
  () => {
    clearTimeout(timer)
    timer = setTimeout(runCheck, 400)
  },
  { deep: true, immediate: true },
)
onUnmounted(() => clearTimeout(timer))
async function runCheck() {
  if (!form.value.project) {
    check.value = undefined
    return
  }
  try {
    check.value = (await api.checkTrigger(forSave(form.value))).data
    checkError.value = undefined
  } catch (e) {
    checkError.value = e instanceof Error ? e.message : String(e)
  }
}
const problems = computed(() => [...(check.value?.problems ?? []), ...saveProblems.value])
const problemsFor = (prefix: string) => problems.value.filter((p) => p.field === prefix || p.field?.startsWith(prefix + '.'))
// The problems no field shows: anything a row doesn't list, a whole-field
// one such as `inputs` (rows list `inputs.<name>`), and those under More,
// which may be closed.
const shownAtField = (f?: string) =>
  !!f &&
  (['project', 'workflow', 'on.if'].includes(f) ||
    f === 'on.with' ||
    f.startsWith('on.with.') ||
    (f.startsWith('inputs.') && !!chosen.value?.inputs?.some((i) => `inputs.${i.name}` === f)) ||
    (linked && (f === 'work_item' || f.startsWith('work_item.'))))
const otherProblems = computed(() => problems.value.filter((p) => !shownAtField(p.field)))
const ticket = computed(() => {
  const p = check.value?.event?.payload
  if (!p) return ''
  return [p.key, p.summary].filter(Boolean).map(String).join(' ')
})

// Testing: the panel shows once you press Test; pressing it again runs it
// again on the form as it is now.
const testOpen = ref(!!props.testing)
const tester = ref<InstanceType<typeof TriggerTest>>()
const testing = computed(() => forSave(form.value))
function test() {
  if (testOpen.value) void tester.value?.run()
  else testOpen.value = true
}

// Saving.
const busy = ref(false)
const error = ref<string>()
const saveProblems = ref<{ field?: string; message: string }[]>([])
const canSave = computed(() => !!form.value.project && !!form.value.workflow && !busy.value)
async function save() {
  busy.value = true
  error.value = undefined
  saveProblems.value = []
  try {
    const r = await api.saveTrigger(forSave(form.value), props.version)
    emit('saved', r.data.version, r.data.trigger, isNew)
    open.value = false
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) {
      error.value = 'The triggers changed somewhere else since this page loaded. They are loaded again: check, then save.'
      emit('conflict')
    } else if (e instanceof ApiError && e.problems.length) {
      error.value = "It wasn't saved:"
      saveProblems.value = e.problems.map((p) => ({ field: p.Field, message: p.Message }))
    } else {
      error.value = e instanceof Error ? e.message : String(e)
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog trigger-dialog">
        <DialogTitle class="title">{{ isNew ? 'Add a trigger' : 'Edit the trigger' }}</DialogTitle>
        <DialogDescription class="faint lead">
          When <span class="mono">{{ form.on.event }}</span> happens: {{ event.description }}
        </DialogDescription>

        <div class="grid">
          <template v-if="reporters.length">
            <label for="t-reporter">Reported by</label>
            <div>
              <SelectBox id="t-reporter" v-model="reportedBy" aria-label="Reported by" :options="reporters" />
              <p class="faint small">
                <template v-if="ownEvent">Only this connector's events. Its own query parameters, if any, can narrow them.</template>
                <template v-else>Whichever connector the project uses for it, now or later.</template>
              </p>
            </div>
          </template>

          <template v-if="projects.length === 1 && form.project === projects[0]!.id">
            <span class="label">Project</span>
            <div>
              <span id="t-project">{{ projects[0]!.name }}</span>
              <p v-for="(p, i) in problemsFor('project')" :key="i" class="error small">{{ p.message }}</p>
            </div>
          </template>
          <template v-else>
          <label for="t-project">Project</label>
          <div>
            <SelectBox
              id="t-project"
              v-model="form.project"
              aria-label="Project"
              placeholder="Choose a project"
              :options="projects.map((p) => ({ value: p.id, label: p.name }))"
            />
            <p v-for="(p, i) in problemsFor('project')" :key="i" class="error small">{{ p.message }}</p>
          </div>
          </template>

          <label for="t-workflow">Run</label>
          <div>
            <SelectBox
              id="t-workflow"
              v-model="workflowName"
              aria-label="Workflow"
              :placeholder="form.project ? 'Choose a workflow' : 'Choose a project first'"
              :disabled="!form.project"
              :options="workflows.filter((w) => w.source.origin === 'project').map((w) => ({ value: w.name, label: w.name, disabled: !w.startable }))"
            />
            <p v-if="chosen && chosen.source.origin !== 'project'" class="faint small">Current workflow: {{ chosen.name }}</p>
            <p v-if="chosen?.description" class="faint small">{{ chosen.description }}</p>
            <p v-if="wfError" class="error small">{{ wfError }}</p>
            <p v-for="(p, i) in problemsFor('workflow')" :key="i" class="error small">{{ p.message }}</p>
          </div>

          <template v-for="[name, s] in params" :key="name">
            <label :for="`t-with-${name}`">{{ name }}<span v-if="requiredParams.has(name)" class="req" title="required">*</span></label>
            <div>
              <CheckBox v-if="s.type === 'boolean'" :id="`t-with-${name}`" :model-value="!!form.on.with![name]" :aria-label="name" @update:model-value="(v: boolean) => (form.on.with![name] = v)" />
              <input v-else-if="s.type === 'number' || s.type === 'integer'" :id="`t-with-${name}`" v-model.number="form.on.with![name]" type="number" />
              <input v-else :id="`t-with-${name}`" v-model="form.on.with![name]" class="wide mono" :placeholder="s.description" />
              <p v-if="s.description" class="faint small">{{ s.description }}</p>
            </div>
          </template>
          <p v-for="(p, i) in problemsFor('on.with')" :key="`w${i}`" class="error small span">{{ p.field }}: {{ p.message }}</p>

          <label>Only if</label>
          <div>
            <template v-if="!asText">
              <div v-for="(c, i) in rows" :key="i" class="cond">
                <span class="faint and">{{ i ? 'and' : 'the' }}</span>
                <SelectBox v-model="c.field" aria-label="Field" :options="fields.map((f) => ({ value: f.name, label: f.name }))" @update:model-value="setOp(c)" />
                <SelectBox
                  v-model="c.op"
                  aria-label="Comparison"
                  :options="opsFor(fields.find((f) => f.name === c.field)).map((o) => ({ value: o, label: opLabels[o] }))"
                />
                <input v-model="c.value" aria-label="Value" class="value" />
                <Tip text="Remove this condition"><button class="icon small" aria-label="Remove this condition" @click="rows.splice(i, 1)"><X :size="14" aria-hidden="true" /></button></Tip>
              </div>
              <p v-if="!rows.length" class="faint small">{{ perEvent ? 'Every time it happens.' : `Every ${noun} the event reports.` }}</p>
              <div class="links">
                <button class="small" :disabled="!fields.length" @click="addRow">+ Add a condition</button>
                <button class="small link" @click="showAsText">Write an expression</button>
              </div>
            </template>
            <template v-else>
              <input v-model="form.on.if" class="wide mono" aria-label="Filter expression" placeholder="'agent-ready' in event.payload.labels" />
              <div class="links">
                <button class="small link" :disabled="!textFits" :title="textFits ? '' : 'The conditions can\'t show this expression'" @click="showAsRows">
                  Use conditions
                </button>
              </div>
            </template>
            <p v-for="(p, i) in problemsFor('on.if')" :key="i" class="error small">{{ p.message }}</p>
          </div>

          <template v-if="chosen?.inputs?.length">
            <label>Inputs</label>
            <div class="inputs">
              <div v-for="inp in chosen.inputs" :key="inp.name" class="input">
                <span class="mono">{{ inp.name }}<span v-if="inp.required && !inp.has_default" class="req" title="required">*</span></span>
                <SelectBox
                  :model-value="sourceOf(inp.name)"
                  :aria-label="`Where ${inp.name} comes from`"
                  :options="sourceOptions"
                  @update:model-value="(v: string) => setSource(inp.name, v)"
                />
                <input v-if="sourceOf(inp.name) === fixed" v-model="form.inputs![inp.name]" :aria-label="`${inp.name}`" :placeholder="inp.has_default ? 'its default' : ''" />
                <p v-for="(p, i) in problemsFor(`inputs.${inp.name}`)" :key="i" class="error small full">{{ p.message }}</p>
              </div>
            </div>
          </template>

          <label for="t-repeat">How often</label>
          <div>
            <SelectBox id="t-repeat" v-model="repeat" aria-label="How often" :options="repeatOptions" />
            <p class="faint small">
              <template v-if="repeat === 'never'">The workflow runs once on each {{ noun }}, whatever the outcome.</template>
              <template v-else-if="repeat === 'after_failure'">It runs again when every earlier run on that {{ noun }} failed or was cancelled.</template>
              <template v-else>Every matching event starts a run.</template>
            </p>
          </div>

          <template v-if="linked">
            <span class="label">Work item</span>
            <div>
              <p class="small linked">
                The {{ noun }} whose run opened the {{ resourceWord }}: the run continues it, on the {{ resourceWord }}'s branch. Events on other
                {{ resourceWord }}s are skipped.
              </p>
              <p v-for="(p, i) in problemsFor('work_item')" :key="`l${i}`" class="error small">{{ p.message }}</p>
            </div>
          </template>
        </div>

        <CollapsibleRoot class="more">
          <CollapsibleTrigger class="more-trigger"><span class="chev" aria-hidden="true">▸</span> More</CollapsibleTrigger>
          <CollapsibleContent class="grid">
            <template v-if="!linked">
              <label for="t-key">Work item key</label>
              <div>
                <input id="t-key" v-model="form.work_item.key" class="wide mono" :placeholder="perEvent ? '{{ event.id }}' : '{{ event.payload.key }}'" />
                <p v-if="perEvent" class="faint small">Each event has its own. Give a key to count several as one, for "how often".</p>
                <p v-else class="faint small">Tells runs on the same {{ noun }} apart, for "how often".</p>
                <CheckBox v-if="!perEvent" :model-value="!!form.work_item.create" class="check" @update:model-value="(v: boolean) => (form.work_item.create = v)">Start tracking the {{ noun }} when Minimill hasn't seen it yet</CheckBox>
                <p v-for="(p, i) in problemsFor('work_item')" :key="i" class="error small">{{ p.message }}</p>
              </div>
            </template>
            <label for="t-when">Only when</label>
            <div>
              <input id="t-when" v-model="form.when" class="wide mono" placeholder="work_item.status != 'closed'" />
              <p class="faint small">A condition on the work item, checked before starting.</p>
              <p v-for="(p, i) in problemsFor('when')" :key="i" class="error small">{{ p.message }}</p>
            </div>
          </CollapsibleContent>
        </CollapsibleRoot>

        <div class="tried" aria-live="polite">
          <p v-if="checkError" class="error">{{ checkError }}</p>
          <template v-else-if="check">
            <p class="faint small">
              Tried on {{ check.example ? "the connector's example" : 'the latest event' }}<template v-if="ticket">: {{ ticket }}</template>
            </p>
            <p v-if="!check.event" class="faint">No event or example to try it on yet.</p>
            <p v-else-if="check.runs && form.workflow" class="ok">
              Would start <span class="mono">{{ form.workflow }}</span
              ><template v-if="check.inputs && Object.keys(check.inputs).length">
                with
                <template v-for="(v, k, i) in check.inputs" :key="k">{{ i ? ', ' : '' }}<span class="mono">{{ k }}</span> = {{ String(v) }}</template></template
              >.
            </p>
            <p v-else-if="check.runs" class="ok">It matches.</p>
            <p v-else class="you">Wouldn't start a run: {{ check.reason }}</p>
          </template>
          <ul v-if="otherProblems.length" class="problems">
            <li v-for="(p, i) in otherProblems" :key="i" class="error">{{ p.field ? `${p.field}: ` : '' }}{{ p.message }}</li>
          </ul>
        </div>

        <TriggerTest v-if="testOpen && form.project" ref="tester" :trigger="testing" :payload-schema="event.payload_schema" />

        <p v-if="error" class="error">{{ error }}</p>
        <div class="actions">
          <DialogClose as-child>
            <button>Cancel</button>
          </DialogClose>
          <Tip :text="form.project ? '' : 'Choose a project first'">
            <span><button :disabled="!form.project" @click="test">Test</button></span>
          </Tip>
          <button class="positive" :disabled="!canSave" @click="save">{{ isNew ? 'Add trigger' : 'Save' }}</button>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style>
.trigger-dialog {
  top: 6vh;
  width: min(720px, calc(100vw - 32px));
  max-height: 88vh;
  overflow: auto;
}
.trigger-dialog .lead {
  margin: 0 0 var(--space-4);
}
.trigger-dialog .grid {
  display: grid;
  grid-template-columns: 110px 1fr;
  gap: var(--space-3) var(--space-4);
  align-items: start;
}
.trigger-dialog .grid > label,
.trigger-dialog .grid > .label {
  padding-top: var(--space-2);
  font-weight: 500;
}
.trigger-dialog .linked {
  margin: var(--space-2) 0 0;
}
.trigger-dialog .span {
  grid-column: 1 / -1;
  margin: 0;
}
.trigger-dialog .small {
  font-size: var(--text-sm);
  margin: var(--space-1) 0 0;
}
.trigger-dialog .wide {
  width: 100%;
  box-sizing: border-box;
}
.trigger-dialog .req {
  color: var(--bad);
  margin-left: 2px;
}
.trigger-dialog .cond {
  display: flex;
  gap: var(--space-2);
  align-items: center;
  margin-bottom: var(--space-2);
}
.trigger-dialog .cond .and {
  width: 28px;
  font-size: var(--text-sm);
}
.trigger-dialog .cond .value {
  flex: 1;
  min-width: 0;
}
.trigger-dialog .links {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}
.trigger-dialog button.link {
  border-color: transparent;
  background: none;
  color: var(--link);
}
.trigger-dialog .inputs {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.trigger-dialog .input {
  display: grid;
  grid-template-columns: 120px auto 1fr;
  gap: var(--space-2);
  align-items: center;
}
.trigger-dialog .input .full {
  grid-column: 1 / -1;
}
.trigger-dialog .check {
  display: flex;
  gap: var(--space-2);
  align-items: center;
  font-size: var(--text-base);
  margin-top: var(--space-2);
}
.trigger-dialog .more {
  margin-top: var(--space-3);
}
.trigger-dialog .more-trigger {
  border: none;
  background: none;
  padding: var(--space-1) 0;
  color: var(--muted);
  margin-bottom: var(--space-2);
}
.trigger-dialog .more-trigger[data-state='open'] .chev {
  display: inline-block;
  transform: rotate(90deg);
}
.trigger-dialog .tried {
  margin-top: var(--space-4);
  padding: var(--space-3) var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--hover);
}
.trigger-dialog .tried p {
  margin: 2px 0;
}
.trigger-dialog .ok {
  color: var(--ok);
}
.trigger-dialog .you {
  color: var(--you);
}
.trigger-dialog .problems {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-4);
}
</style>
