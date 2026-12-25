<script setup lang="ts">
// The tools an agent may use: one row per source (Minimill, each connector),
// with its switch on the right. A row opens to show its tools when you click
// its name or turn it on; turning it off closes it.
import { ChevronRight } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { ref } from 'vue'
import { groupOn, groupSummary, partOn, setOff } from '../agentEdit'
import type { AgentToolGroup } from '../api'
import ToggleSwitch from './ToggleSwitch.vue'

defineProps<{ groups: AgentToolGroup[]; externalHelp: string }>()
/** The ids of the tools that are off. */
const disabled = defineModel<string[]>('disabled', { required: true })
const external = defineModel<boolean>('external', { required: true })

const open = ref<Record<string, boolean>>({})
function toggleGroup(g: AgentToolGroup, on: boolean) {
  disabled.value = setOff(disabled.value, g.id, !on)
  open.value[g.id] = on
}
function togglePart(g: AgentToolGroup, id: string, on: boolean) {
  disabled.value = setOff(disabled.value, `${g.id}.${id}`, !on)
}
</script>

<template>
  <div class="card">
    <CollapsibleRoot v-for="g in groups" :key="g.id" class="row source" :open="!!open[g.id]" @update:open="(v: boolean) => (open[g.id] = v)">
      <div class="head">
        <CollapsibleTrigger class="trigger">
          <ChevronRight :size="16" class="chev" aria-hidden="true" />
          <span class="name">{{ g.label }}</span>
          <span class="faint">{{ groupSummary(disabled, g) }}</span>
        </CollapsibleTrigger>
        <ToggleSwitch :label="g.label" :model-value="groupOn(disabled, g)" @update:model-value="(on) => toggleGroup(g, on)" />
      </div>
      <CollapsibleContent class="body">
        <div v-for="p in g.parts ?? []" :key="p.id" class="part">
          <div class="what">
            <span>{{ p.label }}</span>
            <small class="field-help mono">{{ p.tools.join(', ') }}</small>
          </div>
          <ToggleSwitch
            :label="`${g.label}: ${p.label}`"
            :model-value="partOn(disabled, g, p)"
            :disabled="!groupOn(disabled, g)"
            @update:model-value="(on) => togglePart(g, p.id, on)"
          />
        </div>
        <small v-if="g.tools?.length" class="field-help mono">{{ g.tools.join(', ') }}</small>
      </CollapsibleContent>
    </CollapsibleRoot>
    <div class="row head external">
      <div class="what">
        <span class="name">External MCPs</span>
        <small class="field-help">{{ externalHelp }}</small>
      </div>
      <ToggleSwitch v-model="external" label="External MCPs" />
    </div>
  </div>
</template>

<style scoped>
.head,
.part {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
}
.head {
  padding-right: var(--space-5);
}
.trigger,
.trigger:hover:not(:disabled) {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--space-2);
  min-width: 0;
  height: auto;
  padding: var(--space-3) 0 var(--space-3) var(--space-4);
  border: none;
  background: none;
  text-align: left;
}
.name {
  font-weight: 500;
  color: var(--text);
}
.chev {
  flex: none;
  color: var(--muted);
}
.trigger:hover .chev {
  color: var(--text);
}
.trigger[data-state='open'] .chev {
  transform: rotate(90deg);
}
/* Under the source's name, past the chevron. */
.body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-1) var(--space-5) var(--space-4) calc(var(--space-4) + 16px + var(--space-2));
}
.body[hidden] {
  display: none;
}
.what {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  overflow-wrap: anywhere;
}
.external {
  padding: var(--space-3) var(--space-5) var(--space-3) calc(var(--space-4) + 16px + var(--space-2));
}
</style>
