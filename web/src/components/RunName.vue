<script setup lang="ts">
// A run's name on one line. A long one (its inputs can be any text) is
// cut, with all of it in a tooltip.
import { computed } from 'vue'
import Tip from './Tip.vue'

const props = defineProps<{ name: string }>()
// Names this short always fit: no tooltip that only repeats them.
const long = computed(() => props.name.length > 30)
</script>

<template>
  <Tip :text="long ? name : undefined"><span class="run-name mono">{{ name }}</span></Tip>
</template>

<style scoped>
.run-name {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
