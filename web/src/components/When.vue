<script setup lang="ts">
// A moment: relative within a day ("2 h ago"), else "8 Dec 13:09"; the
// full date on hover.
import { computed } from 'vue'
import { fullDate, when } from '../format'
import Tip from './Tip.vue'

const props = defineProps<{ at?: string; now?: Date }>()
const text = computed(() => when(props.at, props.now))
</script>

<template>
  <Tip v-if="text" :text="fullDate(at)">
    <time :datetime="at" class="tnum">{{ text }}</time>
  </Tip>
</template>
