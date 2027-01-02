<script setup lang="ts">
// The changes waiting for you on a page, each with Accept and Decline, and
// one button to accept them all.
import { computed, ref } from 'vue'
import { api, type Change } from '../api'
import ChangeItem from './ChangeItem.vue'

const props = defineProps<{ project: string; changes: Change[] }>()
/** Something was accepted or declined: load the changes again. */
const emit = defineEmits<{ changed: [] }>()

const accepting = ref(false)
const error = ref<string>()
const acceptable = computed(() => props.changes.filter((c) => !(c.problems ?? []).some((p) => !p.Warning)))
const label = computed(() => {
  const broken = props.changes.length - acceptable.value.length
  return broken ? `Accept ${acceptable.value.length}, skip ${broken} with problems` : `Accept all ${acceptable.value.length}`
})

async function acceptAll() {
  accepting.value = true
  error.value = undefined
  try {
    for (const c of acceptable.value) await api.accept(props.project, c)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    accepting.value = false
    emit('changed')
  }
}
</script>

<template>
  <section v-if="changes.length || error">
    <h2 class="you-title">
      Changes waiting for you <span class="count">{{ changes.length }}</span>
    </h2>
    <div v-if="changes.length" class="card you list">
      <ChangeItem v-for="c in changes" :key="`${c.kind}:${c.name}:${c.current}`" class="row" :project="project" :change="c" @changed="emit('changed')" />
    </div>
    <p v-if="error" class="error">{{ error }}</p>
    <div v-if="acceptable.length > 1" class="all">
      <button class="positive" :disabled="accepting" @click="acceptAll">{{ label }}</button>
    </div>
  </section>
</template>

<style scoped>
section {
  margin-bottom: var(--space-8);
}
.you-title {
  color: var(--you-strong);
}
.all {
  margin-top: var(--space-3);
  display: flex;
  justify-content: flex-end;
}
</style>
