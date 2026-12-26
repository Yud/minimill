<script setup lang="ts">
// Text on one line. When it's long it is cut, with all of it in a
// tooltip: a run's name, say, whose inputs can be any text.
import { computed } from 'vue'
import Tip from './Tip.vue'

const props = defineProps<{ text: string; mono?: boolean }>()
// Text this short fits: no tooltip that only repeats it.
const long = computed(() => props.text.length > 30)
</script>

<template>
  <Tip :text="long ? text : undefined"><span class="cut-text" :class="{ mono }">{{ text }}</span></Tip>
</template>

<style scoped>
.cut-text {
  display: block;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
