<script setup lang="ts" generic="M extends string = 'default' | 'custom'">
// A setting that uses its default, shown with its value, or your own: one
// field in the slot, on the radio button's row, or several in #fields below it.
// With foreverLabel, a third choice, "forever", follows the custom one.
import { RadioGroupIndicator, RadioGroupItem, RadioGroupRoot } from 'reka-ui'
import { ref, useId } from 'vue'
import InfoTip from './InfoTip.vue'

defineProps<{ label: string; customLabel: string; foreverLabel?: string; defaultValue?: string | number; info?: string; error?: string; wide?: boolean }>()
const mode = defineModel<M>({ required: true })
const id = useId()
const own = ref<HTMLElement>()
</script>

<template>
  <div class="field">
    <span class="field-label"><span :id="id">{{ label }}</span><InfoTip v-if="info" :text="info" :label="`About ${label.toLowerCase()}`" /></span>
    <RadioGroupRoot v-model="mode" class="choices" :aria-labelledby="id">
      <div class="option">
        <RadioGroupItem value="default" class="choice">
          <span class="radio"><RadioGroupIndicator class="dot" /></span>
          <span>Use default<template v-if="defaultValue !== undefined">: {{ defaultValue }}</template></span>
        </RadioGroupItem>
      </div>
      <div class="option">
        <RadioGroupItem value="custom" class="choice" @click="own?.querySelector('input')?.focus()">
          <span class="radio"><RadioGroupIndicator class="dot" /></span>
          <span>{{ customLabel }}</span>
        </RadioGroupItem>
        <!-- Clicking or typing in the field chooses it; tabbing past doesn't. -->
        <span v-if="$slots.default" ref="own" class="own" :class="{ wide }" @pointerdown="mode = 'custom' as M" @input="mode = 'custom' as M"><slot /></span>
      </div>
      <div v-if="foreverLabel" class="option">
        <RadioGroupItem value="forever" class="choice">
          <span class="radio"><RadioGroupIndicator class="dot" /></span>
          <span>{{ foreverLabel }}</span>
        </RadioGroupItem>
      </div>
      <div v-if="$slots.fields && mode === 'custom'" class="fields"><slot name="fields" /></div>
    </RadioGroupRoot>
    <small v-if="error" class="field-error">{{ error }}</small>
  </div>
</template>

<style scoped>
.choices {
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  background: var(--surface-2);
}
.option {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: var(--control-lg);
}
.choice,
.choice:hover:not(:disabled) {
  gap: var(--space-2);
  padding: 0;
  border: none;
  background: none;
  color: var(--text);
  font-weight: 400;
}
.radio {
  width: 14px;
  height: 14px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  flex: none;
}
.choice:hover .radio,
.choice[data-state='checked'] .radio {
  border-color: var(--accent);
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--accent);
}
.own {
  display: grid;
  width: 80px;
}
.own.wide {
  flex: 1;
  width: auto;
}
.fields {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: var(--space-3) var(--space-5);
  padding: var(--space-1) 0 var(--space-2) var(--space-6);
}
.own > :slotted(input) {
  width: 100%;
  min-width: 0;
}
</style>
