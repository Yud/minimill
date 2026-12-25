<script setup lang="ts">
// One file that differs from the version you accepted: what
// changed, as a diff, and Accept. Accepting takes the version you're
// looking at; if the file changed again since, nothing is accepted.
import Tip from './Tip.vue'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { computed, ref } from 'vue'
import { api, type Change } from '../api'
import DiffView from './DiffView.vue'
import WarningList from './WarningList.vue'

const props = defineProps<{ project: string; change: Change }>()
const emit = defineEmits<{ accepted: [] }>()

const open = ref(false)
const patch = ref<string>()
const error = ref<string>()
const busy = ref(false)

const errors = computed(() => (props.change.problems ?? []).filter((p) => !p.Warning))
const warnings = computed(() => (props.change.problems ?? []).filter((p) => p.Warning))
const stateLabel = { new: 'new', modified: 'changed', deleted: 'deleted' } as const

async function load(isOpen: boolean) {
  open.value = isOpen
  if (!isOpen || patch.value !== undefined) return
  try {
    patch.value = (await api.changeDiff(props.project, props.change)).data.patch
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function accept() {
  busy.value = true
  error.value = undefined
  try {
    await api.accept(props.project, props.change)
    emit('accepted')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <CollapsibleRoot class="change" :open="open" @update:open="load">
    <div class="head">
      <CollapsibleTrigger class="trigger">
        <span class="chev" aria-hidden="true">▸</span>
        <span class="kind">{{ change.kind }}</span>
        <span class="mono name">{{ change.name }}</span>
        <span class="state" :class="change.state">{{ stateLabel[change.state] }}</span>
        <span v-if="errors.length" class="error count">{{ errors.length }} problem{{ errors.length > 1 ? 's' : '' }}</span>
      </CollapsibleTrigger>
      <Tip :text="errors.length ? 'Fix its problems first' : undefined"><span class="tip-wrap"><button class="positive small" :disabled="busy || errors.length > 0" @click="accept">
        Accept
      </button></span></Tip>
    </div>
    <p class="faint path mono">{{ change.path }}</p>
    <ul v-if="errors.length" class="problems">
      <li v-for="(p, i) in errors" :key="`e${i}`" class="error">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
    </ul>
    <WarningList class="warnings" :scope="`${project}/${change.kind}/${change.name}`" :warnings="warnings" />
    <p v-if="error" class="error">{{ error }}</p>
    <CollapsibleContent class="body">
      <DiffView v-if="patch !== undefined" :patch="patch" />
      <p v-else-if="!error" class="faint">Loading the diff…</p>
    </CollapsibleContent>
  </CollapsibleRoot>
</template>

<style scoped>
.change {
  padding: var(--space-3) var(--space-4);
}
.head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.trigger {
  all: unset;
  flex: 1;
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  cursor: pointer;
}
.chev {
  color: var(--muted);
  font-size: var(--text-xs);
  transition: transform 0.1s;
}
.trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.kind {
  color: var(--muted);
  font-size: var(--text-sm);
  text-transform: uppercase;
  letter-spacing: 0.05em;
  min-width: 64px;
}
.name {
  font-weight: 600;
}
.state {
  font-size: var(--text-sm);
  padding: 0 var(--space-2);
  border-radius: 999px;
  background: var(--you-bg);
  color: var(--you);
}
.state.new {
  background: var(--info-bg);
  color: var(--info);
}
.state.deleted {
  background: var(--bad-bg);
  color: var(--bad);
}
.count {
  font-size: var(--text-sm);
}
.path {
  margin: 2px 0 0 var(--space-6);
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
}
.problems {
  margin: var(--space-2) 0 0 var(--space-6);
  padding-left: var(--space-4);
  font-size: var(--text-base);
}
.warnings {
  margin-left: var(--space-6);
}
.body {
  margin-top: var(--space-3);
}
</style>
