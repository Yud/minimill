<script setup lang="ts" generic="T extends string">
// A dropdown: Reka UI's Select, the same on every page. v-model is a
// string (or a union of them); an option whose value is '' ("All projects") works too, though
// Reka keeps '' for "nothing chosen", so it goes by a stand-in inside.
// Attributes (class, aria-label) go to the button that opens it.
import { Check, ChevronDown } from 'lucide-vue-next'
import {
  SelectContent,
  SelectIcon,
  SelectItem,
  SelectItemIndicator,
  SelectItemText,
  SelectPortal,
  SelectRoot,
  SelectTrigger,
  SelectValue,
  SelectViewport,
} from 'reka-ui'
import { computed } from 'vue'


defineOptions({ inheritAttrs: false })
const props = defineProps<{ options: { value: T; label: string; disabled?: boolean }[]; placeholder?: string; disabled?: boolean; required?: boolean }>()
const model = defineModel<T>({ required: true })

const blank = '__blank__'
const inner = computed({
  get: () => (model.value === '' ? (props.options.some((o) => o.value === '') ? blank : undefined) : model.value),
  set: (v: unknown) => (model.value = (v === blank || v == null ? '' : String(v)) as T),
})
</script>

<template>
  <SelectRoot v-model="inner" :disabled="disabled" :required="required">
    <SelectTrigger class="select-trigger" v-bind="$attrs">
      <SelectValue :placeholder="placeholder ?? 'Choose…'" class="select-value" />
      <SelectIcon as-child>
        <ChevronDown :size="14" class="select-chevron" aria-hidden="true" />
      </SelectIcon>
    </SelectTrigger>
    <SelectPortal>
      <SelectContent class="select-content" position="popper" :side-offset="4">
        <SelectViewport class="select-viewport">
          <SelectItem
            v-for="o in options"
            :key="o.value"
            :value="o.value === '' ? blank : o.value"
            :disabled="o.disabled"
            class="select-item"
          >
            <SelectItemIndicator class="select-check"><Check :size="14" aria-hidden="true" /></SelectItemIndicator>
            <SelectItemText>{{ o.label }}</SelectItemText>
          </SelectItem>
        </SelectViewport>
      </SelectContent>
    </SelectPortal>
  </SelectRoot>
</template>

<style>
/* Not scoped: the list is portalled to <body>. */
.select-trigger {
  display: inline-flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  min-width: 0;
  font-weight: 400;
  padding: var(--space-2) var(--space-3) var(--space-2) var(--space-3);
  text-align: left;
}
.select-trigger[data-placeholder] .select-value {
  font-style: italic;
  color: var(--muted);
}
.select-value {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.select-chevron {
  flex: none;
  color: var(--muted);
}
.select-content {
  z-index: 50;
  min-width: var(--reka-select-trigger-width);
  max-height: var(--reka-select-content-available-height);
  background: var(--surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  box-shadow: var(--shadow-md);
  overflow: hidden;
}
.select-viewport {
  padding: var(--space-1);
}
.select-item {
  position: relative;
  display: flex;
  align-items: center;
  padding: var(--space-2) var(--space-3) var(--space-2) var(--space-8);
  border-radius: var(--radius-sm);
  color: var(--text);
  cursor: pointer;
  user-select: none;
  outline: none;
}
.select-item[data-highlighted] {
  background: var(--hover);
}
.select-item[data-state='checked'] {
  font-weight: 500;
}
.select-item[data-disabled] {
  color: var(--muted);
  cursor: default;
}
.select-check {
  position: absolute;
  left: 8px;
  display: inline-flex;
  color: var(--link);
}
</style>
