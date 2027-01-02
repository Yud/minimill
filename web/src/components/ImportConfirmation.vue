<script setup lang="ts">
import { Download } from 'lucide-vue-next'
import {
  DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal,
  DialogRoot, DialogTitle, DialogTrigger, VisuallyHidden,
} from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, ApiError, type ImportItem, type ImportPreview, type ImportRequest } from '../api'
import Field from './Field.vue'
import ProblemList from './ProblemList.vue'
import Tip from './Tip.vue'

const props = withDefaults(defineProps<{ project: string; kind: ImportRequest['kind']; name: string; source?: string }>(), { source: 'builtin' })
const emit = defineEmits<{ imported: [name: string] }>()
const open = ref(false)
const revision = ref(0)
const preview = ref<ImportPreview>()
const targets = ref<Record<string, string>>({})
const checking = ref(false)
const importing = ref(false)
const previewError = ref('')
const importError = ref('')
/** What's wrong with a name, by its kind:name; shown under its field. */
const nameErrors = ref<Record<string, string>>({})
const details = ref<HTMLDetailsElement>()
const request = () => ({ source: props.source, name: props.name, kind: props.kind, project_names: true })
const keyOf = (item: ImportItem) => `${item.kind}:${item.name}`
const items = computed(() => preview.value?.items ?? [])
const main = computed(() => items.value.find((item) => item.kind === props.kind && item.name === props.name))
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
const clash = (item: ImportItem) => item.clash_hash && keyOf(item) in targets.value
/** The preview was refused, so what shows is from before the last edit. */
const invalid = computed(() => !!previewError.value || Object.keys(nameErrors.value).length > 0)
const overwrite = computed(() => items.value.some(clash))
/** The error to show below the fields: empty when it's all about names, which show under theirs. */
function message(e: unknown) {
  const problems = e instanceof ApiError ? e.problems : []
  const keys = new Set(items.value.map(keyOf))
  nameErrors.value = Object.fromEntries(problems.filter((p) => keys.has(p.Field ?? '')).map((p) => [p.Field, p.Message]))
  if (dependencies.value.some((item) => nameErrors.value[keyOf(item)]) && details.value) details.value.open = true
  if (problems.length && problems.every((p) => keys.has(p.Field ?? ''))) return ''
  return e instanceof Error ? e.message : String(e)
}
function status(item: ImportItem) {
  return item.reuse ? 'Already in this project' : 'New'
}

/** The names you typed. Without one, the preview names it after the project. */
const initialTargets: Record<string, string> = {}
watch([open, () => props.source, () => props.name], () => {
  preview.value = undefined
  targets.value = initialTargets
  importError.value = ''
})

watch([open, () => props.source, () => props.name, targets, revision], ([isOpen, , , edits], _, onCleanup) => {
  previewError.value = ''
  nameErrors.value = {}
  checking.value = isOpen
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
  }, edits === initialTargets ? 0 : 250)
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
  if (!main.value || checking.value || invalid.value || importing.value) return
  const target = main.value.target
  importing.value = true
  importError.value = ''
  nameErrors.value = {}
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
      targets.value = initialTargets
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
    <!-- With text, a button that shows it; without, a list row's icon. -->
    <DialogTrigger v-if="$slots.default" as-child>
      <button><slot /></button>
    </DialogTrigger>
    <Tip v-else text="Import">
      <DialogTrigger as-child>
        <button class="you icon-only" :aria-label="`Import ${name}`"><Download :size="16" aria-hidden="true" /></button>
      </DialogTrigger>
    </Tip>
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog import-dialog" @escape-key-down="importing && $event.preventDefault()" @interact-outside="importing && $event.preventDefault()">
        <DialogTitle class="title">Import {{ name }}</DialogTitle>
        <VisuallyHidden><DialogDescription>Review the import and choose where to save it.</DialogDescription></VisuallyHidden>
        <div class="import-fields">
          <ProblemList :problems="problems" />
          <template v-if="main">
            <Field label="Save as" :error="nameErrors[keyOf(main)]">
              <input :value="targets[keyOf(main)] ?? main.target" :disabled="importing" @input="rename(main, $event)" />
            </Field>
            <template v-if="!checking && !invalid && clash(main)">
              <p class="import-warning" role="status">That name is already in this project and will be overwritten.
                <template v-if="main.users?.length">Used by {{ main.users.join(', ') }}.</template>
              </p>
            </template>
            <details v-if="dependencies.length" ref="details">
              <summary>{{ dependencySummary }}</summary>
              <div v-for="item in dependencies" :key="keyOf(item)">
                <Field :label="`${item.name} (${item.kind})`" :error="nameErrors[keyOf(item)]" :help="checking || invalid ? undefined : status(item)">
                  <input :value="targets[keyOf(item)] ?? item.target" :disabled="importing" @input="rename(item, $event)" />
                </Field>
                <p v-if="!checking && !invalid && clash(item)" class="import-warning" role="status">
                  That name is already in this project and will be overwritten.
                  <template v-if="item.users?.length">Used by {{ item.users.join(', ') }}.</template>
                </p>
              </div>
            </details>
            <div v-if="Object.keys(preview?.vars ?? {}).length || preview?.agent_overrides?.length">
              <h3>Project settings excluded from import</h3>
              <p v-for="(vars, workflow) in preview?.vars" :key="workflow">{{ workflow }} variables ({{ vars.join(', ') }})</p>
              <p v-if="preview?.agent_overrides?.length">Agent overrides ({{ preview.agent_overrides.join(', ') }})</p>
            </div>
          </template>
          <p v-if="checking" role="status">Checking import…</p>
          <p v-if="previewError || importError" class="error" role="alert">{{ previewError || importError }}</p>
        </div>
        <div class="actions">
          <DialogClose as-child><button :disabled="importing">Cancel</button></DialogClose>
          <button :class="overwrite ? 'negative' : 'positive'" :disabled="!main || checking || invalid || importing" @click="submit">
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
.import-fields details > div + div {
  margin-top: var(--space-2);
}
.import-warning {
  color: var(--you-strong);
}
</style>
