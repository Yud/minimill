<script setup lang="ts">
// A run's resources created, as one labeled line of links,
// and how many files it created. Nothing when
// there are none. On the run page (linkFiles), each part has an emoji, like
// the lines above it. Given the run's steps, hovering a link names the step
// that created it.
import { ExternalLink } from 'lucide-vue-next'
import type { Resource, RunFile, Step } from '../api'
import { createdBy } from '../resources'
import Tip from './Tip.vue'

defineProps<{ resources?: Resource[]; files?: RunFile[]; steps?: Step[]; linkFiles?: boolean }>()
defineEmits<{ files: [] }>()
</script>

<template>
  <div v-if="resources?.length || files?.length" class="created" :class="{ 'meta-line': linkFiles }">
    <span v-if="resources?.length" class="part">
      <span v-if="linkFiles" class="emoji" aria-hidden="true">🔗</span>
      <span class="faint">{{ linkFiles ? 'Resources:' : 'Resources created:' }}</span>
      <template v-for="(x, i) in resources" :key="x.ref || x.url">
        <template v-if="i">,</template>
        <Tip :text="steps ? createdBy(x, steps) : undefined">
          <a :href="x.url" target="_blank" rel="noopener noreferrer" @click.stop class="resource-link">{{ x.title }} <ExternalLink :size="12" aria-hidden="true" /></a>
        </Tip>
      </template>
    </span>
    <span v-if="files?.length && linkFiles" class="part">
      <span class="emoji" aria-hidden="true">📄</span>
      <button type="button" class="quiet files-link" @click="$emit('files')">
        {{ files.length }} {{ files.length === 1 ? 'file' : 'files' }} created
      </button>
    </span>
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
/* On the run page: the same gap as between the lines above. */
.meta-line {
  margin-top: var(--space-1);
}
.resource-link {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
}
.files-link {
  min-height: 0;
  border: 0;
  padding: 0;
  color: var(--link);
  font-size: inherit;
}
/* With the part's gap, as far from its label as on the lines above. */
.emoji {
  margin-right: var(--space-1);
}
.part {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0 var(--space-1);
}
</style>
