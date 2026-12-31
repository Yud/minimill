<script setup lang="ts">
// Adding a project: your repo's folder, typed or, where Minimill can show
// one, chosen in a folder dialog, and a name. On Reka UI's Dialog.
import { DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { onMounted, ref, watch } from 'vue'
import { api, ApiError, type Project } from '../api'

const open = defineModel<boolean>('open', { required: true })
const props = defineProps<{
  /** It chooses another project than the one you have. */
  different?: boolean
  /** Offers Skip for now, during setup. */
  skippable?: boolean
}>()
const emit = defineEmits<{ added: [project: Project]; skip: [] }>()

const path = ref('')
const name = ref('')
const error = ref<string>()
const busy = ref(false)
const canPick = ref(false)

onMounted(async () => {
  try {
    canPick.value = (await api.canPickFolder()).data.available
  } catch {
    // no Choose button: you can still type the path
  }
})

watch(open, (o) => {
  if (!o) return
  path.value = name.value = ''
  error.value = undefined
})

async function pick() {
  error.value = undefined
  try {
    const r = (await api.pickFolder()).data
    if (!r.cancelled) path.value = r.path
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function add() {
  busy.value = true
  error.value = undefined
  try {
    const p = (await api.addProject(path.value.trim(), name.value.trim())).data
    open.value = false
    emit('added', p)
  } catch (e) {
    error.value = e instanceof ApiError && e.problems.length ? e.problems.map((p) => p.Message).join('; ') : e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

const folderName = (p: string) => p.replace(/\/+$/, '').split('/').pop() ?? ''
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog">
        <DialogTitle class="title">{{ props.different ? 'Choose a different project' : 'Add a project' }}</DialogTitle>
        <DialogDescription as="div" class="body">
          <p class="faint">Minimill works in its own copy of your repo, so your code stays as it is.</p>
          <label class="field">
            <span>Folder</span>
            <span class="pathrow">
              <input v-model="path" class="mono" aria-label="Folder" @keydown.enter="add" />
              <button v-if="canPick" type="button" @click="pick">Choose…</button>
            </span>
            <small class="faint">The full path of a git repo, e.g. /home/you/code/my-app</small>
          </label>
          <label class="field">
            <span>Name <small class="faint">optional</small></span>
            <input v-model="name" />
            <small class="faint">Default: {{ folderName(path) || "the folder's name" }}</small>
          </label>
        </DialogDescription>
        <p v-if="error" class="error">{{ error }}</p>
        <div class="actions">
          <DialogClose as-child>
            <button :disabled="busy">Cancel</button>
          </DialogClose>
          <button v-if="props.skippable" :disabled="busy" @click="emit('skip')">Skip for now</button>
          <button class="positive" :disabled="busy || !path.trim()" @click="add">{{ busy ? 'Adding…' : props.different ? 'Use this project' : 'Add project' }}</button>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin-top: var(--space-3);
}
.field > span:first-child {
  font-weight: 500;
}
.pathrow {
  display: flex;
  gap: var(--space-2);
}
.pathrow input {
  flex: 1;
}
</style>
