<script setup lang="ts">
// A file a run created, shown by its type: an image, a video, a CSV table, Markdown or text. Other
// types, HTML and SVG included, only download. On Reka UI's Dialog.
// An image shows alone, centred, with no header or buttons. Files are
// downloaded from the Files tab, not from here.
import { DialogClose, DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle, VisuallyHidden } from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { api, runFileUrl, type RunFile } from '../api'
import { csvMaxRows, fileSize, fileViewer, parseCSV } from '../files'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ run: string; file?: RunFile; step?: string }>()
const open = defineModel<boolean>('open', { required: true })

const viewer = computed(() => (props.file ? fileViewer(props.file.type) : 'download'))
const url = computed(() => (props.file ? runFileUrl(props.run, props.file.id) : ''))
const text = ref<string>()
const error = ref<string>()
const zoomed = ref(false)
const csv = computed(() => (viewer.value === 'csv' && text.value !== undefined ? parseCSV(text.value) : undefined))

watch(
  () => [open.value, props.file?.id],
  async () => {
    text.value = error.value = undefined
    zoomed.value = false
    const f = props.file
    if (!open.value || !f || !['csv', 'markdown', 'text'].includes(fileViewer(f.type))) return
    try {
      const t = await api.runFileText(props.run, f.id)
      if (props.file?.id === f.id) text.value = t
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
    }
  },
  { immediate: true },
)
</script>

<template>
  <DialogRoot v-model:open="open">
    <DialogPortal>
      <DialogOverlay class="overlay" />
      <DialogContent v-if="file && viewer === 'image'" class="dialog file-dialog image-dialog" :class="{ zoomed }">
        <VisuallyHidden><DialogTitle>{{ file.title }}</DialogTitle></VisuallyHidden>
        <DialogDescription as="div" class="body">
          <button class="image" :aria-label="zoomed ? 'Fit to the window' : 'Enlarge'" @click="zoomed = !zoomed">
            <img :src="url" :alt="file.title" />
          </button>
        </DialogDescription>
      </DialogContent>
      <DialogContent v-else-if="file" class="dialog file-dialog">
        <DialogTitle class="title">{{ file.title }}</DialogTitle>
        <DialogDescription as="div" class="body">
          <p class="faint meta">
            <span class="mono">{{ file.name }}</span> · {{ fileSize(file.size) }}<template v-if="step"> · Created by step {{ step }}</template>
          </p>
          <p v-if="error" class="error">{{ error }}</p>
          <video v-if="viewer === 'video'" :src="url" controls preload="metadata" class="video" />
          <template v-else-if="viewer === 'csv' && csv">
            <div class="table-wrap">
              <table>
                <thead v-if="csv.rows.length">
                  <tr>
                    <th v-for="(h, i) in csv.rows[0]" :key="i">{{ h }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(r, i) in csv.rows.slice(1)" :key="i">
                    <td v-for="(c, j) in r" :key="j" :title="c">{{ c }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-if="csv.more" class="faint">The first {{ csvMaxRows.toLocaleString('en') }} rows. Download the file for the rest.</p>
          </template>
          <MarkdownText v-else-if="viewer === 'markdown' && text !== undefined" :text="text" class="markdown" />
          <pre v-else-if="viewer === 'text' && text !== undefined" class="text mono">{{ text }}</pre>
          <p v-else-if="viewer === 'download'" class="faint">This type of file can't be shown here. Download it from the Files tab to open it.</p>
        </DialogDescription>
        <div class="actions">
          <DialogClose as-child>
            <button>Close</button>
          </DialogClose>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style>
.dialog.file-dialog {
  top: 50%;
  transform: translate(-50%, -50%);
  width: min(1100px, calc(100vw - 32px));
  max-height: calc(100vh - 64px);
  display: flex;
  flex-direction: column;
}
.file-dialog .body {
  overflow: auto;
  min-height: 0;
}
.file-dialog .meta {
  font-size: var(--text-sm);
  margin: 0 0 var(--space-3);
}
.dialog.image-dialog {
  width: max-content;
  max-width: calc(100vw - 64px);
  padding: 0;
  overflow: hidden;
}
.image-dialog .image {
  display: block;
  padding: 0;
  border: none;
  background: none;
  cursor: zoom-in;
  height: auto;
}
.image-dialog .image img {
  display: block;
  max-width: calc(100vw - 64px);
  max-height: calc(100vh - 64px);
  object-fit: contain;
}
.image-dialog.zoomed .image {
  cursor: zoom-out;
}
.image-dialog.zoomed .image img {
  max-width: none;
  max-height: none;
}
.file-dialog .video {
  display: block;
  max-width: 100%;
  max-height: calc(100vh - 200px);
}
.file-dialog .table-wrap {
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius);
}
.file-dialog table {
  border-collapse: collapse;
  font-size: var(--text-sm);
}
.file-dialog th {
  position: sticky;
  top: 0;
  background: var(--surface-2);
  color: var(--muted);
  font-size: var(--text-xs);
  font-weight: 500;
  text-align: left;
}
.file-dialog th,
.file-dialog td {
  padding: var(--space-1) var(--space-3);
  border-bottom: 1px solid var(--border);
  max-width: 320px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.file-dialog .text {
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--surface-2);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-sm);
  margin: 0;
}
</style>
