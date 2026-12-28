<script setup lang="ts">
// A chat with the chief of staff: the messages,
// proposals with Apply, Discard and Undo, and the box to write in. The
// conversation lives on the daemon; it reloads when the shared event
// stream says it changed. The workflow editor shows a workflow's
// conversation; the Ask Minimill drawer shows a project's.
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, type ChiefPage, type Conversation } from '../api'
import { activity, shownMessages } from '../chief'
import { events } from '../stream'
import ConfirmDialog from './ConfirmDialog.vue'
import MarkdownText from './MarkdownText.vue'
import ProposalCard from './ProposalCard.vue'

const props = defineProps<{
  project: string
  /** Which conversation: empty for the project's. */
  topic?: string
  /** What goes with each message, so "this" means what's on screen. */
  context?: Omit<ChiefPage, 'path'>
  placeholder?: string
  /** In the workflow editor: proposals show on its diagram instead of opening an editor. */
  inEditor?: boolean
  /** The proposal shown on the editor's diagram. */
  previewing?: string
}>()
const emit = defineEmits<{
  /** The conversation as loaded, each time it changes. */
  conversation: [c: Conversation]
  /** A proposal was applied; c is the conversation after, which may have moved to another topic. */
  applied: [c: Conversation, id: string]
  undone: [c: Conversation, id: string]
  open: [id: string]
  preview: [id: string]
}>()
const route = useRoute()

const conv = ref<Conversation>()
const text = ref('')
const error = ref<string>()
const sending = ref(false)
// The proposal being applied, undone or discarded.
const acting = ref('')
const resetOpen = ref(false)
const list = ref<HTMLElement>()
const input = ref<HTMLTextAreaElement>()

const topic = computed(() => props.topic ?? '')
const shown = computed(() => shownMessages(conv.value?.messages ?? []))
const busy = computed(() => !!conv.value?.busy)
const doing = computed(() => activity(conv.value?.messages ?? [], busy.value))

function fail(e: unknown) {
  error.value = e instanceof Error ? e.message : String(e)
}

// asked is the project the request was for: an answer that comes after a
// switch to another project is dropped. Don't compare with c.project: that's
// always the id, and a link can name the project.
function set(c: Conversation, asked: string) {
  if (asked !== props.project) return
  conv.value = c
  emit('conversation', c)
}

async function load() {
  const p = props.project
  if (!p) return
  try {
    const c = (await api.chief(p, topic.value)).data
    if ((c.topic ?? '') === topic.value) set(c, p)
  } catch (e) {
    fail(e)
  }
}

watch([() => props.project, topic], () => {
  conv.value = undefined
  error.value = undefined
  void load()
})

// Keep the newest message in view, unless you scrolled up to read.
let pinned = true
function onScroll() {
  const el = list.value
  if (el) pinned = el.scrollHeight - el.scrollTop - el.clientHeight < 40
}
watch(
  () => conv.value?.messages,
  async () => {
    if (!pinned) return
    await nextTick()
    list.value?.scrollTo({ top: list.value.scrollHeight })
  },
  { deep: true },
)

async function send() {
  const t = text.value.trim()
  if (!t || busy.value || sending.value || !props.project) return
  const p = props.project
  sending.value = true
  error.value = undefined
  try {
    set((await api.chiefSend(p, t, { path: route.fullPath, ...props.context }, topic.value)).data, p)
    text.value = ''
    pinned = true
  } catch (e) {
    fail(e)
  } finally {
    sending.value = false
  }
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    void send()
  }
}

async function stop() {
  const p = props.project
  try {
    set((await api.chiefCancel(p, topic.value)).data, p)
  } catch (e) {
    fail(e)
  }
}

async function reset() {
  const p = props.project
  set((await api.chiefReset(p, topic.value)).data, p)
  error.value = undefined
}

async function act(id: string, what: 'apply' | 'undo' | 'discard') {
  const p = props.project
  acting.value = id
  error.value = undefined
  try {
    const call = what === 'apply' ? api.chiefApply : what === 'undo' ? api.chiefUndo : api.chiefDiscard
    const c = (await call(p, id, topic.value)).data
    if (what === 'apply') {
      // Applying a new workflow's first proposal moves the conversation:
      // whoever shows it follows.
      conv.value = c
      emit('applied', c, id)
    } else {
      set(c, p)
      if (what === 'undo') emit('undone', c, id)
    }
  } catch {
    // The proposal shows why; load it.
    await load()
  } finally {
    acting.value = ''
  }
}

// While it answers, load it every so often as well: a notice can still be
// lost (a tab holding the shared stream that doesn't pass it on), and the
// answer mustn't wait for a reload.
let poll: ReturnType<typeof setInterval> | undefined
watch(busy, (b) => {
  clearInterval(poll)
  if (b) poll = setInterval(load, 1500)
})

// The conversation changes on the daemon (the answer arriving word by
// word); a reconnect may have missed a notice, so it reloads then too.
let timer: ReturnType<typeof setTimeout> | undefined
let unsubscribe: (() => void) | undefined
onMounted(() => {
  unsubscribe = events().onNotice((n) => {
    if (n.type === 'reconnect' || (n.type === 'chief' && (n.project === props.project || n.project === conv.value?.project) && (n.topic ?? '') === topic.value)) {
      clearTimeout(timer)
      timer = setTimeout(load, 50)
    }
  })
  void load()
  input.value?.focus()
})
onUnmounted(() => {
  clearTimeout(timer)
  clearInterval(poll)
  unsubscribe?.()
})

defineExpose({
  focus: () => input.value?.focus(),
  /**
   * Sends a message. Not again if it was the last one you sent and it was
   * answered or is being answered: the chat shows that. While the chat is
   * busy with another, the message waits in the box.
   */
  async say(t: string) {
    text.value = t
    await load()
    const said = conv.value?.messages ?? []
    if (said.at(-1)?.role !== 'error' && said.findLast((m) => m.role === 'user')?.text === t) text.value = ''
    else await send()
  },
  /** Starts a message for you to finish and send: the cursor goes to its end. */
  ask(start: string) {
    text.value = start
    void nextTick(() => {
      input.value?.focus()
      input.value?.setSelectionRange(start.length, start.length)
    })
  },
})
</script>

<template>
  <div class="chat">
    <div class="bar">
      <slot name="title" />
      <button class="quiet small" :disabled="busy || !shown.length" @click="resetOpen = true">New conversation</button>
    </div>

    <div ref="list" class="messages" @scroll="onScroll">
      <div v-if="!project" class="empty faint">Add a project first: the chat works on a project.</div>
      <div v-else-if="conv && !shown.length && !busy" class="empty">
        <slot name="empty" />
      </div>
      <template v-for="m in shown" :key="m.id">
        <div v-if="m.role === 'user'" class="msg user">{{ m.text }}</div>
        <MarkdownText v-else-if="m.role === 'assistant'" class="msg assistant" :text="m.text ?? ''" />
        <ProposalCard
          v-else-if="m.role === 'proposal' && m.proposal"
          :id="m.id"
          :project="project"
          :proposal="m.proposal"
          :busy="acting === m.id"
          :in-editor="inEditor"
          :previewing="previewing === m.id"
          @apply="act(m.id, 'apply')"
          @undo="act(m.id, 'undo')"
          @discard="act(m.id, 'discard')"
          @open="emit('open', m.id)"
          @preview="emit('preview', m.id)"
        />
        <div v-else-if="m.role === 'error'" class="msg ended" :class="{ bad: m.text !== 'Stopped.' }">{{ m.text }}</div>
      </template>
      <div v-if="busy" class="doing faint"><span class="dot" />{{ doing || 'Working' }}…</div>
    </div>

    <p v-if="error" class="error err">{{ error }}</p>
    <form class="compose" @submit.prevent="send">
      <textarea
        ref="input"
        v-model="text"
        rows="3"
        :disabled="!project"
        :placeholder="placeholder ?? 'Message'"
        @keydown="onKey"
      />
      <div class="actions">
        <button v-if="busy" type="button" class="negative" @click="stop">Stop</button>
        <button v-else type="submit" class="positive" :disabled="!text.trim() || sending || !project">Send</button>
      </div>
    </form>

    <ConfirmDialog
      v-model:open="resetOpen"
      title="Start a new conversation?"
      confirm-label="Start new"
      cancel-label="Keep this one"
      :action="reset"
    >
      This conversation and its proposals go. Applied changes stay applied.
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.chat {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
}
.bar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.bar .link {
  margin-left: auto;
  padding: 2px var(--space-2);
  font-size: var(--text-base);
  border: none;
  background: none;
  color: var(--link);
}
.bar .link:disabled {
  color: var(--muted);
}
.messages {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.empty :deep(p) {
  margin: 0 0 var(--space-2);
}
.msg {
  max-width: 100%;
  overflow-wrap: anywhere;
}
.user {
  align-self: flex-end;
  max-width: 85%;
  background: var(--hover);
  border-radius: var(--radius-lg);
  padding: var(--space-2) var(--space-3);
  white-space: pre-wrap;
}
.ended {
  font-size: var(--text-base);
  color: var(--muted);
}
.ended.bad {
  color: var(--bad);
}
.doing {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--live);
  animation: pulse 1.2s ease-in-out infinite;
}
@keyframes pulse {
  50% {
    opacity: 0.3;
  }
}
.err {
  margin: 0;
  padding: var(--space-2) var(--space-4);
  font-size: var(--text-base);
}
.compose {
  border-top: 1px solid var(--border);
  padding: var(--space-3) var(--space-4) var(--space-4);
}
.compose textarea {
  resize: none;
}
.actions {
  display: flex;
  justify-content: flex-end;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-2);
}
</style>
