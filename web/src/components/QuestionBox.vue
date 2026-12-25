<script setup lang="ts">
// The question widget: the same wherever a question shows.
// Choices are a numbered list (keys 1–9 pick one); an agent's question
// also takes an answer in your own words; Skip step and Abort are small
// buttons (Abort a negative one), and each asks you to confirm. A question that shows the diff (an
// approval before a push) shows the run's changes so far.
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api, type Answer, type Diff, type InboxItem } from '../api'
import ConfirmDialog from './ConfirmDialog.vue'
import DiffView from './DiffView.vue'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ item: InboxItem }>()
const emit = defineEmits<{ done: [] }>()

const body = computed(() => props.item.body ?? {})
const agent = computed(() => props.item.kind === 'question' && body.value.agent === true)
const text = computed(() => body.value.question ?? body.value.message ?? props.item.title)
// Choices besides the ones every item has (abort, and skip for an agent).
const choices = computed(() =>
  (body.value.choices ?? []).filter((c) => c !== 'abort' && !(props.item.kind === 'interrupted' && c === 'skip')),
)
const show = computed(() => (body.value.show ?? []).filter((s) => s !== 'diff' && s !== 'diff_stat'))
const wantsDiff = computed(() => (body.value.show ?? []).some((s) => s === 'diff' || s === 'diff_stat'))
const handoff = computed(() => body.value.handoff)
const canSkip = computed(() => agent.value || (props.item.kind === 'interrupted' && (body.value.choices ?? []).includes('skip')))

const reply = ref('')
const comment = ref('')
const skipping = ref(false)
const aborting = ref(false)
const reason = ref('')
const busy = ref(false)
const error = ref<string>()
const diff = ref<Diff>()
const diffError = ref<string>()
const root = ref<HTMLElement>()

const choiceLabel = (c: string) => (props.item.kind === 'interrupted' && c === 'retry' ? 'Run the step again' : c)

async function send(a: Answer) {
  busy.value = true
  error.value = undefined
  try {
    await api.answer(props.item.id, a)
    emit('done')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

const sendText = () => reply.value.trim() && send({ choice: '', text: reply.value.trim() })
const choose = (c: string) => send({ choice: c, text: agent.value ? undefined : comment.value.trim() || undefined })
// From the confirmation dialogs: errors show in the dialog, which stays open.
async function confirmed(choice: 'skip' | 'abort') {
  await api.answer(props.item.id, { choice, text: reason.value.trim() || undefined })
  emit('done')
}

// Keys 1–9 pick a choice, unless you're typing, and only in the first
// question on the page.
function onKey(e: KeyboardEvent) {
  if (busy.value || e.altKey || e.ctrlKey || e.metaKey || skipping.value || aborting.value) return
  const t = e.target as HTMLElement | null
  if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return
  if (document.querySelector('.question') !== root.value) return
  const n = Number(e.key)
  if (Number.isInteger(n) && n >= 1 && n <= choices.value.length) {
    e.preventDefault()
    choose(choices.value[n - 1]!)
  }
}

onMounted(async () => {
  window.addEventListener('keydown', onKey)
  if (!wantsDiff.value) return
  try {
    diff.value = (await api.runDiff(props.item.run)).data
  } catch (e) {
    diffError.value = e instanceof Error ? e.message : String(e)
  }
})
onUnmounted(() => window.removeEventListener('keydown', onKey))

function formatHandoff(h: unknown): [string, string][] {
  if (h && typeof h === 'object' && !Array.isArray(h)) {
    return Object.entries(h as Record<string, unknown>).map(([k, v]) => [k, typeof v === 'string' ? v : JSON.stringify(v, null, 2)])
  }
  return [['', typeof h === 'string' ? h : JSON.stringify(h, null, 2)]]
}
</script>

<template>
  <div ref="root" class="question">
    <MarkdownText class="text" :text="text" />
    <div v-for="(s, i) in show" :key="i" class="show">
      <MarkdownText :text="s" />
    </div>

    <details v-if="wantsDiff" class="changes" open>
      <summary>The run's changes so far</summary>
      <p v-if="diffError" class="error">Couldn't load the diff: {{ diffError }}</p>
      <DiffView v-else-if="diff" :patch="diff.patch" />
      <p v-else class="faint">Loading the diff…</p>
    </details>

    <details v-if="handoff !== undefined" class="handoff">
      <summary>Handoff: what a fresh session needs to carry on</summary>
      <dl>
        <template v-for="[k, v] in formatHandoff(handoff)" :key="k">
          <dt v-if="k">{{ k }}</dt>
          <dd>{{ v }}</dd>
        </template>
      </dl>
    </details>

    <ol class="choices" :aria-label="agent ? 'Answers' : 'Choices'">
      <li v-for="(c, i) in choices" :key="c">
        <button class="choice" :disabled="busy" @click="choose(c)">
          <span class="num" aria-hidden="true">{{ i + 1 }}</span>
          <span class="label">{{ choiceLabel(c) }}</span>
        </button>
      </li>
      <li v-if="agent" class="other">
        <span class="num" aria-hidden="true">{{ choices.length + 1 }}</span>
        <textarea
          v-model="reply"
          rows="1"
          placeholder="Or answer in your own words…"
          aria-label="Answer in your own words"
          :disabled="busy"
          @keydown.enter.exact.prevent="sendText"
        />
        <button class="send positive" :disabled="busy || !reply.trim()" @click="sendText">Send answer</button>
      </li>
    </ol>

    <input v-if="!agent" v-model="comment" class="comment" placeholder="Comment (optional), sent with your choice" :disabled="busy" />

    <div class="secondary">
      <button v-if="canSkip" class="small" :disabled="busy" @click="skipping = true">Skip step…</button>
      <button class="small negative" :disabled="busy" @click="aborting = true">Abort run…</button>
      <span v-if="choices.length" class="faint keys">Press 1–{{ Math.min(choices.length, 9) }} to choose</span>
    </div>

    <ConfirmDialog v-model:open="skipping" title="Skip this step?" confirm-label="Skip step" cancel-label="Keep waiting" :action="() => confirmed('skip')">
      <ul v-if="agent">
        <li>The agent stops at once; it doesn't finish anything else it meant to do. To let it finish without the blocked part, answer it instead.</li>
        <li>Its changes so far are kept and committed, and you'll see them in the diff before anything is pushed.</li>
        <li>The step is marked skipped with your reason. Its summary is the handoff's "done so far" plus your reason.</li>
        <li>If the step is inside a <code>repeat</code>, the repeat stops too and the run continues after it. No retries or further rounds run.</li>
      </ul>
      <ul v-else>
        <li>The step is marked skipped and the run continues after it. Anything it changed before Minimill stopped is kept.</li>
      </ul>
      <textarea v-model="reason" rows="2" placeholder="Reason (optional), such as “CI will run the integration tests”" />
    </ConfirmDialog>

    <ConfirmDialog v-model:open="aborting" title="Abort the run?" confirm-label="Abort run" cancel-label="Keep waiting" danger :action="() => confirmed('abort')">
      <ul>
        <li>The run ends now, as aborted. Nothing more runs and nothing is pushed.</li>
        <li>Its workspace stays, with every step's changes committed, until you delete it.</li>
      </ul>
      <textarea v-model="reason" rows="2" placeholder="Reason (optional)" />
    </ConfirmDialog>

    <p v-if="error" class="error">{{ error }}</p>
  </div>
</template>

<style scoped>
.text {
  font-size: var(--text-md);
  font-weight: 600;
  margin: 0 0 var(--space-3);
}
.show {
  margin: 0 0 var(--space-3);
  padding: var(--space-2) var(--space-3);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
}
.changes,
.handoff {
  margin: var(--space-2) 0 var(--space-3);
}
.changes summary,
.handoff summary {
  cursor: pointer;
  color: var(--you);
  font-weight: 500;
  margin-bottom: var(--space-2);
}
.changes {
  max-height: 520px;
  overflow: auto;
}
.handoff dt {
  font-weight: 600;
  margin-top: var(--space-2);
}
.handoff dd {
  margin: 2px 0 0;
  white-space: pre-wrap;
}
.choices {
  list-style: none;
  margin: var(--space-3) 0 var(--space-2);
  padding: 0;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  background: var(--surface);
  overflow: hidden;
}
.choices li + li {
  border-top: 1px solid var(--border);
}
.choice {
  all: unset;
  box-sizing: border-box;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  cursor: pointer;
  text-align: left;
}
.choice:hover:not(:disabled) {
  background: var(--you-bg);
}
.choice:disabled {
  opacity: 0.55;
  cursor: default;
}
.num {
  flex: none;
  width: 22px;
  height: 22px;
  border-radius: var(--radius);
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  font-family: var(--mono);
  font-size: var(--text-sm);
  color: var(--muted);
  background: var(--sidebar);
}
.label {
  flex: 1;
  line-height: 22px;
}
.other {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-4);
}
.other textarea {
  flex: 1;
  min-height: 22px;
  border: none;
  padding: 2px 0;
  background: transparent;
  resize: vertical;
}
.other textarea:focus {
  outline: none;
}
.other:focus-within {
  background: var(--sidebar);
}
.send {
  padding: var(--space-1) var(--space-3);
}
.comment {
  width: 100%;
  box-sizing: border-box;
  margin-bottom: var(--space-2);
}
.secondary {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-1);
}
.keys {
  margin-left: auto;
}
</style>
