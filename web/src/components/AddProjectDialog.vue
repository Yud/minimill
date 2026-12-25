<script setup lang="ts">
// Adding a project: your checkout's folder, chosen in the macOS folder
// dialog or typed, and a name. On Reka UI's Dialog.
import { DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { ref, watch } from 'vue'
import { api, ApiError, type Project } from '../api'

const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ added: [project: Project] }>()

const path = ref('')
const name = ref('')
const error = ref<string>()
const busy = ref(false)
const canPick = ref(true)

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
    if (e instanceof ApiError && e.status === 501) canPick.value = false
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
        <DialogTitle class="title">Add a project</DialogTitle>
        <DialogDescription as="div" class="body">
          <p class="faint">A git checkout Minimill works on. Minimill never changes your checkout: runs work in clones of it.</p>
          <label class="field">
            <span>Folder</span>
            <span class="pathrow">
              <input v-model="path" class="mono" aria-label="Folder" @keydown.enter="add" />
              <button v-if="canPick" type="button" @click="pick">Choose…</button>
            </span>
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
          <button class="positive" :disabled="busy || !path.trim()" @click="add">{{ busy ? 'Adding…' : 'Add project' }}</button>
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
