<script setup lang="ts">
import {
  DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal,
  DialogRoot, DialogTitle, DialogTrigger, VisuallyHidden,
} from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, ApiError, type ImportItem, type ImportPreview, type ImportRequest, type Project } from '../api'
import Field from './Field.vue'
import SelectBox from './SelectBox.vue'

const props = defineProps<{ project: string; projects: Project[]; kind: ImportRequest['kind']; suggestedName?: string }>()
const emit = defineEmits<{ imported: [] }>()
const open = ref(false)
const source = ref('builtin')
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
  ...props.projects.filter((p) => p.id !== props.project && !p.broken).map((p) => ({ label: p.name, value: p.id })),
])
const request = () => ({ source: source.value, name: name.value, kind: props.kind })
const keyOf = (item: ImportItem) => `${item.kind}:${item.name}`
const items = computed(() => preview.value?.items ?? [])
const main = computed(() => items.value.find((item) => item.kind === props.kind && item.name === name.value))
const dependencies = computed(() => items.value.filter((item) => item !== main.value))
const clash = (item: ImportItem) => item.clash_hash && (item.target === item.name || keyOf(item) in targets.value)
const overwrite = computed(() => items.value.some(clash))
const message = (e: unknown) => e instanceof Error ? e.message : String(e)
const status = (item: ImportItem) => item.reuse ? 'Already in this project' : item.target !== item.name ? 'Renamed' : 'New'

watch([open, source], ([isOpen], _, onCleanup) => {
  name.value = ''
  options.value = []
  listError.value = ''
  listing.value = isOpen
  if (!isOpen) return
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

watch([open, source, name, targets], ([isOpen, , selected, edits], _, onCleanup) => {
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
  importing.value = true
  importError.value = ''
  try {
    await api.importDefinition(props.project, {
      ...request(),
      targets: Object.fromEntries(items.value.map((item) => [keyOf(item), item.target])),
      source_hashes: Object.fromEntries(items.value.map((item) => [keyOf(item), item.source_hash])),
      overwrite: Object.fromEntries(items.value.filter(clash).map((item) => [keyOf(item), item.clash_hash!])),
    })
    open.value = false
    emit('imported')
  } catch (e) {
    importError.value = message(e)
    if (e instanceof ApiError && e.status === 409) {
      preview.value = undefined
      targets.value = {}
      importError.value = 'The import changed. Review the refreshed preview and confirm again.'
    }
  } finally {
    importing.value = false
  }
}
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogTrigger as-child><button>{{ suggestedName ? `Import ${suggestedName}` : 'Import' }}</button></DialogTrigger>
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog import-dialog" @escape-key-down="importing && $event.preventDefault()" @interact-outside="importing && $event.preventDefault()">
        <DialogTitle class="title">Import {{ kind }}</DialogTitle>
        <VisuallyHidden><DialogDescription>Choose a source and preview the import.</DialogDescription></VisuallyHidden>
        <div class="import-fields">
          <Field label="Source" tag="div">
            <SelectBox v-model="source" :options="sources" :disabled="importing" aria-label="Source" />
          </Field>
          <Field :label="kind === 'workflow' ? 'Workflow' : 'Agent'" tag="div">
            <SelectBox v-model="name" :options="options" :disabled="listing || importing || !options.length" :aria-label="kind" />
          </Field>
          <p v-if="listing" role="status">Loading…</p>
          <p v-else-if="!options.length && !listError">No {{ kind }}s available to import.</p>
          <template v-if="main">
            <div v-if="preview?.files?.length">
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
            <h3 v-if="dependencies.length">Dependencies</h3>
            <div v-for="item in dependencies" :key="keyOf(item)">
              <Field :label="`${item.name} (${item.kind})`" :help="checking || previewError ? undefined : status(item)">
                <input :value="targets[keyOf(item)] ?? item.target" :disabled="importing" @input="rename(item, $event)" />
              </Field>
              <p v-if="!checking && !previewError && clash(item)" class="import-warning" role="status">
                That name is already in this project and will be overwritten.
                <template v-if="item.users?.length">Used by {{ item.users.join(', ') }}.</template>
              </p>
            </div>
            <div v-if="preview?.vars || preview?.agent_overrides?.length">
              <h3>Project settings excluded from import</h3>
              <p v-for="(vars, workflow) in preview.vars" :key="workflow">{{ workflow }} variables ({{ vars.join(', ') }})</p>
              <p v-if="preview.agent_overrides?.length">Agent overrides ({{ preview.agent_overrides.join(', ') }})</p>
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
.import-warning {
  color: var(--you-strong);
}
</style>
