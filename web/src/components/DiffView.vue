<script setup lang="ts">
// A unified diff, drawn by diff2html.
import { html } from 'diff2html'
import { ColorSchemeType } from 'diff2html/lib/types'
import 'diff2html/bundles/css/diff2html.min.css'
import { computed, ref } from 'vue'
import { dark } from '../theme'

const props = withDefaults(defineProps<{ patch: string; fileList?: boolean }>(), { fileList: true })
const rendered = computed(() =>
  html(props.patch, { drawFileList: props.fileList, outputFormat: 'line-by-line', matching: 'lines', colorScheme: dark.value ? ColorSchemeType.DARK : ColorSchemeType.LIGHT }),
)

// The file list links to #<file>. Following one changes the address, and
// the app would open the page anew: scroll to the file instead.
const root = ref<HTMLElement>()
function onClick(e: MouseEvent) {
  const href = (e.target as Element).closest('a')?.getAttribute('href')
  if (!href?.startsWith('#')) return
  e.preventDefault()
  // Within this diff: another on the page may show the same file.
  const file = [...(root.value?.querySelectorAll('[id]') ?? [])].find((el) => el.id === href.slice(1))
  file?.scrollIntoView({ block: 'start' })
}
</script>

<template>
  <p v-if="!patch.trim()" class="faint">No changes.</p>
  <!-- eslint-disable-next-line vue/no-v-html -- diff2html escapes the patch's content -->
  <div v-else ref="root" class="diff" @click="onClick" v-html="rendered" />
</template>

<style scoped>
.diff {
  font-size: var(--text-sm);
}
.diff :deep(.d2h-file-header) {
  position: static;
}
.diff :deep(.d2h-wrapper) {
  text-align: left;
}
</style>
