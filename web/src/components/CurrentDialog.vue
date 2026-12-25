<script setup lang="ts">
// Turning a trigger on, or adding one: it
// reacts to events from now on, and tickets that already match start
// nothing unless you tick them here. Lists what matches the trigger's
// query now, and what the trigger would do with each.
import CheckBox from './CheckBox.vue'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { computed, onMounted, ref } from 'vue'
import { api, type CurrentTicket, type Trigger } from '../api'
import { ticketWords } from '../triggers'

const props = defineProps<{
  trigger: Trigger
  noun: string
  /** enable: turn it on here (it's off); added: it was just added, already on. */
  mode: 'enable' | 'added'
  version: string
}>()
const emit = defineEmits<{ done: [version?: string] }>()
const open = defineModel<boolean>('open', { required: true })

const tickets = ref<CurrentTicket[]>()
const loadError = ref<string>()
const chosen = ref<Set<string>>(new Set())
const busy = ref(false)
const error = ref<string>()
const notice = ref<string>()

const runnable = computed(() => (tickets.value ?? []).filter((t) => t.runs))
const others = computed(() => (tickets.value ?? []).filter((t) => !t.runs))
const allChosen = computed(() => runnable.value.length > 0 && runnable.value.every((t) => chosen.value.has(t.event.id)))
function toggle(id: string, on: boolean) {
  const s = new Set(chosen.value)
  if (on) s.add(id)
  else s.delete(id)
  chosen.value = s
}
function toggleAll(on: boolean) {
  chosen.value = new Set(on ? runnable.value.map((t) => t.event.id) : [])
}
const url = (t: CurrentTicket) => (typeof t.event.payload?.url === 'string' ? t.event.payload.url : undefined)

onMounted(async () => {
  try {
    tickets.value = (await api.currentTickets(props.trigger.id)).data.tickets
  } catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  }
})

const n = computed(() => chosen.value.size)
const confirmLabel = computed(() => {
  const runs = n.value ? `run ${n.value} ${n.value === 1 ? props.noun : props.noun + 's'}` : ''
  if (props.mode === 'enable') return runs ? `Turn on and ${runs}` : 'Turn on'
  return runs ? runs.charAt(0).toUpperCase() + runs.slice(1) : 'Done'
})

async function confirm() {
  busy.value = true
  error.value = undefined
  let version: string | undefined
  try {
    if (props.mode === 'enable') version = (await api.enableTrigger(props.trigger.id, true, props.version)).data.version
    if (n.value) {
      const r = await api.runCurrent(props.trigger.id, [...chosen.value])
      if (r.data.missing.length) {
        notice.value = `${r.data.missing.length} changed since this list was made and weren't run; the trigger sees their next change.`
        emit('done', version)
        return
      }
    }
    emit('done', version)
    open.value = false
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    // Turned on, but running failed: the page should still show it on.
    if (version) emit('done', version)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent class="dialog current-dialog">
        <DialogTitle class="title">{{ mode === 'enable' ? 'Turn the trigger on' : 'Trigger added' }}</DialogTitle>
        <DialogDescription class="faint">
          From now on, <span class="mono">{{ trigger.workflow }}</span> starts when <span class="mono">{{ trigger.on.event }}</span> happens.
          {{ noun.charAt(0).toUpperCase() + noun.slice(1) }}s that already match start nothing unless you tick them here.
        </DialogDescription>

        <p v-if="loadError" class="error">Couldn't list what matches now: {{ loadError }}</p>
        <p v-else-if="!tickets" class="faint">Asking the tracker what matches now…</p>
        <template v-else>
          <p v-if="!tickets.length" class="faint">Nothing matches now.</p>
          <template v-if="runnable.length">
            <CheckBox class="all" :model-value="allChosen" @update:model-value="(v: boolean) => toggleAll(v)">
              {{ runnable.length }} {{ runnable.length === 1 ? noun : noun + 's' }} would start a run
            </CheckBox>
            <ul class="list">
              <li v-for="t in runnable" :key="t.event.id">
                <CheckBox :model-value="chosen.has(t.event.id)" @update:model-value="(v: boolean) => toggle(t.event.id, v)">
                  <span class="ticket">{{ ticketWords(t.event.payload) || t.work_item }}</span>
                </CheckBox>
                <a v-if="url(t)" :href="url(t)" target="_blank" rel="noopener" class="faint small">open</a>
              </li>
            </ul>
          </template>
          <CollapsibleRoot v-if="others.length" class="others">
            <CollapsibleTrigger class="others-trigger faint"
              ><span class="chev" aria-hidden="true">▸</span> {{ others.length }} {{ runnable.length ? 'more ' : '' }}{{ others.length === 1 ? 'matches' : 'match' }} the search but wouldn't start a run</CollapsibleTrigger
            >
            <CollapsibleContent>
            <ul class="list">
              <li v-for="t in others" :key="t.event.id">
                <span class="ticket">{{ ticketWords(t.event.payload) || t.work_item }}</span>
                <span class="faint small"
                  >{{ t.reason }}<template v-if="t.ran">
                    · <RouterLink :to="`/runs/${t.ran}`">see the run</RouterLink></template
                  ></span
                >
              </li>
            </ul>
            </CollapsibleContent>
          </CollapsibleRoot>
        </template>

        <p v-if="notice" class="banner you">{{ notice }}</p>
        <p v-if="error" class="error">{{ error }}</p>
        <div class="actions">
          <DialogClose as-child>
            <button>{{ notice ? 'Close' : mode === 'enable' ? 'Cancel' : n ? 'Not now' : 'Close' }}</button>
          </DialogClose>
          <button v-if="!notice && (mode === 'enable' || n)" class="positive" :disabled="busy || (mode === 'enable' && !tickets && !loadError)" @click="confirm">
            {{ busy ? 'Working…' : confirmLabel }}
          </button>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style>
.current-dialog {
  top: 10vh;
  width: min(620px, calc(100vw - 32px));
  max-height: 80vh;
  overflow: auto;
}
.current-dialog .all {
  display: flex;
  gap: var(--space-2);
  align-items: center;
  font-weight: 500;
  margin: var(--space-4) 0 var(--space-2);
}
.current-dialog .list {
  list-style: none;
  padding: 0;
  margin: 0 0 var(--space-2);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  max-height: 300px;
  overflow: auto;
}
.current-dialog .list li {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-3);
}
.current-dialog .list li + li {
  border-top: 1px solid var(--border);
}
.current-dialog .list label {
  display: flex;
  gap: var(--space-2);
  align-items: center;
  min-width: 0;
}
.current-dialog .ticket {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.current-dialog .small {
  font-size: var(--text-sm);
  flex: none;
}
.current-dialog .others {
  margin-top: var(--space-3);
}
.current-dialog .others-trigger {
  border: none;
  background: none;
  padding: 2px 0;
  margin-bottom: var(--space-2);
}
.current-dialog .others-trigger[data-state='open'] .chev {
  display: inline-block;
  transform: rotate(90deg);
}
</style>
