<script setup lang="ts">
// An agent session on the run: Minimill prepares the workspace and
// a brief, and gives the command that starts Claude there with the run's
// context. On Reka UI's Dialog.
import { DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { ref, watch } from 'vue'
import { api, type Session } from '../api'

const props = defineProps<{ run: string }>()
const open = defineModel<boolean>('open', { required: true })

const session = ref<Session>()
const error = ref<string>()
const busy = ref(false)
const copied = ref(false)

async function prepare() {
  busy.value = true
  error.value = undefined
  try {
    session.value = (await api.session(props.run)).data
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

watch(open, (o) => {
  if (!o) return
  session.value = undefined
  copied.value = false
  void prepare()
})

async function copy() {
  if (!session.value) return
  await navigator.clipboard.writeText(session.value.command)
  copied.value = true
}
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog session-dialog">
        <DialogTitle class="title">Open an agent session</DialogTitle>
        <DialogDescription as="div" class="body">
          <p class="faint">
            Claude starts in the run's workspace with a brief of what the run did, and can ask Minimill for
            transcripts, diffs and events. The session is yours: it isn't recorded in the run, and Minimill doesn't
            push what you do.
          </p>
          <p v-if="busy && !session" class="faint">Preparing the workspace…</p>
          <template v-if="session">
            <p v-if="session.active" class="banner you">
              The run is still going. Its next step needs the workspace clean: commit or undo your changes before it
              goes on.
            </p>
            <p v-if="session.recreated" class="banner">
              The workspace had been deleted, so it's a new clone of the branch the run pushed (or of its base). Work
              that wasn't pushed is gone.
            </p>
            <pre class="command mono">{{ session.command }}</pre>
            <p class="faint small">
              Workspace <code>{{ session.workspace }}</code> on <code>{{ session.branch }}</code>
            </p>
          </template>
        </DialogDescription>
        <p v-if="error" class="error">{{ error }}</p>
        <div class="actions">
          <DialogClose as-child>
            <button>Close</button>
          </DialogClose>
          <button class="positive" :disabled="!session" @click="copy">{{ copied ? 'Copied' : 'Copy command' }}</button>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style>
.session-dialog {
  width: min(680px, calc(100vw - 32px));
}
.session-dialog .command {
  white-space: pre-wrap;
  word-break: break-all;
  background: var(--hover);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-sm);
  margin: var(--space-2) 0;
}
.session-dialog .small {
  font-size: var(--text-sm);
  word-break: break-all;
}
</style>
