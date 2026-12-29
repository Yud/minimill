<script setup lang="ts">
// A run's resources created, as one labeled line of links,
// and how many files it created. Nothing when
// there are none. Given the run's steps, hovering a link names the step
// that created it.
import { ExternalLink } from 'lucide-vue-next'
import type { Resource, RunFile, Step } from '../api'
import { createdBy } from '../resources'
import Tip from './Tip.vue'

defineProps<{ resources?: Resource[]; files?: RunFile[]; steps?: Step[]; linkFiles?: boolean }>()
defineEmits<{ files: [] }>()
</script>

<template>
  <div v-if="resources?.length || files?.length" class="created">
    <span v-if="resources?.length" class="part">
      <span class="faint">{{ linkFiles ? 'Resources:' : 'Resources created:' }}</span>
      <template v-for="(x, i) in resources" :key="x.ref || x.url">
        <template v-if="i">,</template>
        <Tip :text="steps ? createdBy(x, steps) : undefined">
          <a :href="x.url" target="_blank" rel="noopener noreferrer" @click.stop class="resource-link">{{ x.title }} <ExternalLink :size="12" aria-hidden="true" /></a>
        </Tip>
      </template>
    </span>
    <button v-if="files?.length && linkFiles" type="button" class="quiet files-link" @click="$emit('files')">
      {{ files.length }} {{ files.length === 1 ? 'file' : 'files' }} created
    </button>
    <span v-else-if="files?.length" class="part"><span class="faint">Files created:</span> {{ files.length }}</span>
  </div>
</template>

<style scoped>
.created {
  font-size: var(--text-sm);
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
}
.resource-link {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
}
.files-link {
  height: auto;
  padding: 0;
  color: var(--link);
  font-size: inherit;
}
.part {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-1);
}
</style>
