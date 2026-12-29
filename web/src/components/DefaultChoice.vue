<script setup lang="ts" generic="M extends string = 'default' | 'custom'">
// A setting that uses its default, shown with its value, or your own: one
// field in the slot, on the radio button's row, or several in #fields below it.
// With foreverLabel, a third choice, "forever", follows the custom one.
import { ref, useId } from 'vue'
import ChoiceGroup from './ChoiceGroup.vue'
import ChoiceItem from './ChoiceItem.vue'
import InfoTip from './InfoTip.vue'

defineProps<{ label: string; customLabel: string; foreverLabel?: string; defaultValue?: string | number; info?: string; error?: string; wide?: boolean }>()
const mode = defineModel<M>({ required: true })
const id = useId()
const own = ref<HTMLElement>()
</script>

<template>
  <div class="field">
    <span class="field-label"><span :id="id">{{ label }}</span><InfoTip v-if="info" :text="info" :label="`About ${label.toLowerCase()}`" /></span>
    <ChoiceGroup v-model="mode" :aria-labelledby="id">
      <div class="option">
        <ChoiceItem value="default">Use default<template v-if="defaultValue !== undefined">: {{ defaultValue }}</template></ChoiceItem>
      </div>
      <div class="option">
        <ChoiceItem value="custom" @click="own?.querySelector('input')?.focus()">{{ customLabel }}</ChoiceItem>
        <!-- Clicking or typing in the field chooses it; tabbing past doesn't. -->
        <span v-if="$slots.default" ref="own" class="own" :class="{ wide }" @pointerdown="mode = 'custom' as M" @input="mode = 'custom' as M"><slot /></span>
      </div>
      <div v-if="foreverLabel" class="option">
        <ChoiceItem value="forever">{{ foreverLabel }}</ChoiceItem>
      </div>
      <div v-if="$slots.fields && mode === 'custom'" class="fields"><slot name="fields" /></div>
    </ChoiceGroup>
    <small v-if="error" class="field-error">{{ error }}</small>
  </div>
</template>

<style scoped>
.option {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: var(--control-lg);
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
