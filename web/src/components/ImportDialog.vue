<script setup lang="ts">
import {
  DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal,
  DialogRoot, DialogTitle, DialogTrigger, VisuallyHidden,
} from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, ApiError, type ImportItem, type ImportPreview, type ImportRequest, type Project } from '../api'
import Field from './Field.vue'
import ProblemList from './ProblemList.vue'
import SelectBox from './SelectBox.vue'

const props = defineProps<{ project: string; projects?: Project[]; kind: ImportRequest['kind']; suggestedName?: string; workflowName?: string; workflowSource?: string }>()
const emit = defineEmits<{ imported: [name: string] }>()
const open = ref(false)
const source = ref(props.workflowSource ?? 'builtin')
const revision = ref(0)
const name = ref('')
const options = ref<{ label: string; value: string }[]>([])
const preview = ref<ImportPreview>()
const targets = ref<Record<string, string>>({})
const listing = ref(false)
const checking = ref(false)
const importing = ref(false)
const listError = ref('')
const previewError = ref('')
const importError = ref('')
const sources = computed(() => [
  { label: 'Built-in', value: 'builtin' },
  ...(props.projects ?? []).filter((p) => p.id !== props.project && !p.broken).map((p) => ({ label: p.name, value: p.id })),
])
const request = () => ({ source: source.value, name: name.value, kind: props.kind })
const keyOf = (item: ImportItem) => `${item.kind}:${item.name}`
const items = computed(() => preview.value?.items ?? [])
const main = computed(() => items.value.find((item) => item.kind === props.kind && item.name === name.value))
const dependencies = computed(() => items.value.filter((item) => item !== main.value))
const dependencySummary = computed(() => {
  const counts = (['workflow', 'agent', 'step', 'prompt'] as const).flatMap((kind) => {
    const n = dependencies.value.filter((item) => item.kind === kind && !item.reuse).length
    return n ? [`${n} ${kind}${n === 1 ? '' : 's'}`] : []
  })
  return counts.length ? `Also imports ${new Intl.ListFormat('en').format(counts)}` : 'Included dependencies'
})
const problems = computed(() => (preview.value?.problems ?? []).map((p) => {
  const file = p.File?.split(/[/\\]/).slice(-2).join('/')
  return [file, p.Field, p.Message].filter(Boolean).join(': ')
}))
const clash = (item: ImportItem) => item.clash_hash && (keyOf(item) in targets.value || (!props.workflowName && item.target === item.name))
const overwrite = computed(() => items.value.some(clash))
const message = (e: unknown) => e instanceof Error ? e.message : String(e)
function status(item: ImportItem) {
  if (item.reuse) return 'Already in this project'
  if (props.workflowName && item.clash_hash && !clash(item)) return 'Renamed because the original name is taken'
  return item.target !== item.name ? 'Renamed' : 'New'
}

watch([open, source], ([isOpen], _, onCleanup) => {
  name.value = isOpen ? props.workflowName ?? '' : ''
  options.value = []
  listError.value = ''
  listing.value = isOpen && !props.workflowName
  if (!listing.value) return
  let active = true
  onCleanup(() => { active = false })
  void api.previewImport(props.project, request()).then(({ data }) => {
    if (!active) return
    options.value = (data.names ?? []).map((value) => ({ label: value, value }))
    if (source.value === 'builtin' && options.value.some(({ value }) => value === props.suggestedName)) {
      name.value = props.suggestedName!
    }
  }).catch((e) => {
    if (active) listError.value = message(e)
  }).finally(() => {
    if (active) listing.value = false
  })
})

watch([open, source, name], () => {
  preview.value = undefined
  targets.value = {}
  importError.value = ''
})

watch([open, source, name, targets, revision], ([isOpen, , selected, edits], _, onCleanup) => {
  previewError.value = ''
  checking.value = !!(isOpen && selected)
  if (!checking.value) return
  const req = { ...request(), targets: edits }
  let active = true
  const timer = setTimeout(async () => {
    try {
      const { data } = await api.previewImport(props.project, req)
      if (active) preview.value = data
    } catch (e) {
      if (active) previewError.value = message(e)
    } finally {
      if (active) checking.value = false
    }
  }, Object.keys(edits).length ? 250 : 0)
  onCleanup(() => {
    active = false
    clearTimeout(timer)
  })
})

function rename(item: ImportItem, event: Event) {
  importError.value = ''
  targets.value = { ...targets.value, [keyOf(item)]: (event.target as HTMLInputElement).value }
}

async function submit() {
  if (!main.value || checking.value || previewError.value || importing.value) return
  const target = main.value.target
  importing.value = true
  importError.value = ''
  try {
    await api.importDefinition(props.project, {
      ...request(),
      targets: Object.fromEntries(items.value.map((item) => [keyOf(item), item.target])),
      source_hashes: Object.fromEntries(items.value.map((item) => [keyOf(item), item.source_hash])),
      ...(overwrite.value ? { overwrite: Object.fromEntries(items.value.filter(clash).map((item) => [keyOf(item), item.clash_hash!])) } : {}),
    })
    open.value = false
    emit('imported', target)
  } catch (e) {
    importError.value = message(e)
    if (e instanceof ApiError && e.status === 409) {
      preview.value = undefined
      targets.value = {}
      revision.value++
      importError.value = 'The import changed. Review the refreshed preview and confirm again.'
    }
  } finally {
    importing.value = false
  }
}
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogTrigger as-child>
      <button><slot>{{ suggestedName ? `Import ${suggestedName}` : 'Import' }}</slot></button>
    </DialogTrigger>
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog import-dialog" @escape-key-down="importing && $event.preventDefault()" @interact-outside="importing && $event.preventDefault()">
        <DialogTitle class="title">Import {{ workflowName ?? kind }}</DialogTitle>
        <VisuallyHidden><DialogDescription>Review the import and choose where to save it.</DialogDescription></VisuallyHidden>
        <div class="import-fields">
          <template v-if="!workflowName">
            <Field label="Source" tag="div">
              <SelectBox v-model="source" :options="sources" :disabled="importing" aria-label="Source" />
            </Field>
            <Field :label="kind === 'workflow' ? 'Workflow' : 'Agent'" tag="div">
              <SelectBox v-model="name" :options="options" :disabled="listing || importing || !options.length" :aria-label="kind" />
            </Field>
            <p v-if="listing" role="status">Loading…</p>
            <p v-else-if="!options.length && !listError">No {{ kind }}s available to import.</p>
          </template>
          <ProblemList v-if="workflowName" :problems="problems" />
          <template v-if="main">
            <div v-if="!workflowName && preview?.files?.length">
              <h3>Preview</h3>
              <details v-for="(file, index) in preview.files" :key="file.path" :open="index === 0">
                <summary>{{ file.path }}</summary>
                <pre tabindex="0">{{ file.content }}</pre>
              </details>
            </div>
            <Field label="Save as">
              <input :value="targets[keyOf(main)] ?? main.target" :disabled="importing" @input="rename(main, $event)" />
            </Field>
            <template v-if="!checking && !previewError && clash(main)">
              <p class="import-warning" role="status">That name is already in this project and will be overwritten.
                <template v-if="main.users?.length">Used by {{ main.users.join(', ') }}.</template>
              </p>
            </template>
            <component :is="workflowName ? 'details' : 'div'" v-if="dependencies.length">
              <summary v-if="workflowName">{{ dependencySummary }}</summary>
              <h3 v-else>Dependencies</h3>
              <div v-for="item in dependencies" :key="keyOf(item)">
                <Field :label="`${item.name} (${item.kind})`" :help="checking || previewError ? undefined : status(item)">
                  <input :value="targets[keyOf(item)] ?? item.target" :disabled="importing" @input="rename(item, $event)" />
                </Field>
                <p v-if="!checking && !previewError && clash(item)" class="import-warning" role="status">
                  That name is already in this project and will be overwritten.
                  <template v-if="item.users?.length">Used by {{ item.users.join(', ') }}.</template>
                </p>
              </div>
            </component>
            <div v-if="Object.keys(preview?.vars ?? {}).length || preview?.agent_overrides?.length">
              <h3>Project settings excluded from import</h3>
              <p v-for="(vars, workflow) in preview?.vars" :key="workflow">{{ workflow }} variables ({{ vars.join(', ') }})</p>
              <p v-if="preview?.agent_overrides?.length">Agent overrides ({{ preview.agent_overrides.join(', ') }})</p>
            </div>
          </template>
          <p v-if="checking" role="status">Checking import…</p>
          <p v-if="listError || previewError || importError" class="error" role="alert">{{ listError || previewError || importError }}</p>
        </div>
        <div class="actions">
          <DialogClose as-child><button :disabled="importing">Cancel</button></DialogClose>
          <button :class="overwrite ? 'negative' : 'positive'" :disabled="!main || checking || !!previewError || importing" @click="submit">
            {{ importing ? 'Importing…' : overwrite ? 'Overwrite' : 'Import' }}
          </button>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
.import-dialog {
  top: var(--space-8);
  display: flex;
  flex-direction: column;
  max-height: calc(100dvh - var(--space-8) * 2);
}
.import-fields {
  display: grid;
  gap: var(--space-4);
  overflow: auto;
  padding: var(--space-1);
}
.import-fields h3, .import-fields p {
  margin: 0;
}
.import-fields h3 {
  font-size: var(--text-sm);
}
.import-fields pre {
  max-height: 12rem;
  overflow: auto;
  margin: var(--space-1) 0;
  padding: var(--space-2);
  background: var(--log-bg);
  color: var(--log-text);
}
.import-fields details > div + div {
  margin-top: var(--space-2);
}
.import-warning {
  color: var(--you-strong);
}
</style>
