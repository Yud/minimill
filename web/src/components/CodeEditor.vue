<script setup lang="ts">
// A text editor on CodeMirror 6: YAML, Markdown or JSON highlighting, and
// problems marked in place. It keeps one editor state per path, so each
// file keeps its own undo history when you switch between them.
import { json } from '@codemirror/lang-json'
import { markdown } from '@codemirror/lang-markdown'
import { yaml } from '@codemirror/lang-yaml'
import { lintGutter, setDiagnostics, type Diagnostic } from '@codemirror/lint'
import { Compartment, EditorSelection, EditorState, type Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { basicSetup } from 'codemirror'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { darkCode, lightCode } from '../codeTheme'
import { dark } from '../theme'
import type { Language } from '../workflowEditor'

export interface Mark {
  line: number
  message: string
  warning?: boolean
}

const props = defineProps<{
  /** Which file this is: each keeps its own history. */
  path: string
  language: Language
  marks?: Mark[]
  readonly?: boolean
}>()
const text = defineModel<string>({ required: true })

const host = ref<HTMLElement>()
let view: EditorView | undefined
const states = new Map<string, EditorState>()
// The colours follow the page's theme.
const colours = new Compartment()
const colourExt = () => (dark.value ? darkCode : lightCode)

function languageExt(l: Language): Extension {
  switch (l) {
    case 'yaml':
      return yaml()
    case 'markdown':
      return markdown()
    case 'json':
      return json()
  }
  return []
}

function newState(doc: string): EditorState {
  return EditorState.create({
    doc,
    extensions: [
      basicSetup,
      languageExt(props.language),
      lintGutter(),
      colours.of(colourExt()),
      EditorView.lineWrapping,
      EditorState.readOnly.of(!!props.readonly),
      EditorView.updateListener.of((u) => {
        if (u.docChanged) text.value = u.state.doc.toString()
      }),
      EditorView.theme({
        '&': { height: '100%', fontSize: 'var(--text-sm)' },
        '.cm-scroller': { fontFamily: 'var(--mono)' },
      }),
    ],
  })
}

function applyMarks() {
  if (!view) return
  const doc = view.state.doc
  const ds: Diagnostic[] = (props.marks ?? [])
    .filter((m) => m.line >= 1 && m.line <= doc.lines)
    .map((m) => {
      const l = doc.line(m.line)
      return { from: l.from, to: l.to, severity: m.warning ? 'warning' : 'error', message: m.message }
    })
  view.dispatch(setDiagnostics(view.state, ds))
}

/** Puts the cursor at the start of a line and scrolls to it. */
function goto(line: number) {
  if (!view) return
  const l = view.state.doc.line(Math.max(1, Math.min(line, view.state.doc.lines)))
  view.dispatch({ selection: EditorSelection.cursor(l.from), effects: EditorView.scrollIntoView(l.from, { y: 'center' }) })
  view.focus()
}

onMounted(() => {
  view = new EditorView({ parent: host.value!, state: newState(text.value) })
  applyMarks()
})

onBeforeUnmount(() => view?.destroy())

// The theme changed: recolour this file now; the others when they're opened.
watch(dark, () => view?.dispatch({ effects: colours.reconfigure(colourExt()) }))

// Another file: keep this one's state, bring back or make the other's.
watch(
  () => props.path,
  (path, old) => {
    if (!view) return
    states.set(old, view.state)
    view.setState(states.get(path) ?? newState(text.value))
    view.dispatch({ effects: colours.reconfigure(colourExt()) })
    if (view.state.doc.toString() !== text.value) {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text.value } })
    }
    applyMarks()
  },
)

// Text set from outside (reload, discard): replace the document.
watch(text, (v) => {
  if (view && view.state.doc.toString() !== v) {
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: v } })
  }
})

watch(() => props.marks, applyMarks, { deep: true })

/** Forgets a file's state, for one that was removed or reloaded. */
function forget(path?: string) {
  if (path) states.delete(path)
  else states.clear()
}
defineExpose({ goto, forget })
</script>

<template>
  <div ref="host" class="code-editor" />
</template>

<style scoped>
.code-editor {
  height: 100%;
  min-height: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  overflow: hidden;
  background: var(--surface-2);
}
</style>
