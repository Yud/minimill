<script setup lang="ts">
// One file that differs from the version you accepted: what
// changed, as a diff, Accept, and Decline, which puts the accepted version
// back. Both take the version you're looking at; if the file changed again
// since, nothing happens.
import { Check, ChevronRight, X } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { computed, ref } from 'vue'
import { api, type Change } from '../api'
import ConfirmDialog from './ConfirmDialog.vue'
import DiffView from './DiffView.vue'
import RowActions from './RowActions.vue'
import WarningList from './WarningList.vue'

const props = defineProps<{ project: string; change: Change }>()
const emit = defineEmits<{ changed: [] }>()

const open = ref(false)
const patch = ref<string>()
const error = ref<string>()
const busy = ref(false)

const errors = computed(() => (props.change.problems ?? []).filter((p) => !p.Warning))
const warnings = computed(() => (props.change.problems ?? []).filter((p) => p.Warning))
const declining = ref(false)
const kindLabel = { workflow: 'Workflow', connector: 'Connector', step: 'Step', agent: 'Agent', prompt: 'Prompt' } as const
const stateLabel = { new: 'added', modified: 'changed', deleted: 'deleted' } as const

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
    emit('changed')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

async function decline() {
  await api.decline(props.project, props.change)
  emit('changed')
}
</script>

<template>
  <CollapsibleRoot class="change" :open="open" @update:open="load">
    <div class="head">
      <CollapsibleTrigger class="trigger">
        <span>{{ kindLabel[change.kind] }} <span class="name">{{ change.name }}</span> {{ stateLabel[change.state] }}</span>
        <ChevronRight class="chev" :size="16" aria-hidden="true" />
        <span v-if="errors.length" class="error count">{{ errors.length }} problem{{ errors.length > 1 ? 's' : '' }}</span>
      </CollapsibleTrigger>
      <RowActions inline
        :label="change.name"
        :items="[
          { label: 'Accept', icon: Check, look: 'tint tint-ok', disabled: busy || errors.length > 0, reason: errors.length ? 'Fix its problems first' : undefined, onSelect: accept },
          { label: 'Decline', icon: X, danger: true, disabled: busy, onSelect: () => (declining = true) },
        ]"
      />
    </div>
    <ul v-if="errors.length" class="problems">
      <li v-for="(p, i) in errors" :key="`e${i}`" class="error">{{ p.Field ? `${p.Field}: ` : '' }}{{ p.Message }}</li>
    </ul>
    <WarningList :scope="`${project}/${change.kind}/${change.name}`" :warnings="warnings" />
    <p v-if="error" class="error">{{ error }}</p>
    <CollapsibleContent class="body">
      <DiffView v-if="patch !== undefined" :patch="patch" />
      <p v-else-if="!error" class="faint">Loading the diff…</p>
    </CollapsibleContent>
    <ConfirmDialog
      v-model:open="declining"
      :title="`Are you sure you want to decline the change to ${change.name}?`"
      :confirm-label="change.state === 'new' ? 'Decline and delete' : 'Decline'"
      cancel-label="Cancel"
      danger
      :action="decline"
    >
      <p v-if="change.state === 'new'">You never accepted it, so it's deleted from disk.</p>
      <p v-else>The version you accepted is put back on disk.</p>
    </ConfirmDialog>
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
  align-items: center;
  gap: var(--space-2);
  cursor: pointer;
}
.chev {
  flex: none;
  color: var(--muted);
  transition: transform 0.1s;
}
.trigger:hover {
  background: none;
}
.trigger:hover .chev {
  color: var(--text);
}
.trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
.name {
  color: var(--project);
  font-weight: 600;
  overflow-wrap: anywhere;
}
.count {
  font-size: var(--text-sm);
}
.problems {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-4);
  font-size: var(--text-base);
}
.body {
  margin-top: var(--space-3);
}
</style>
