// The code editor's colours, from the app's own tokens (style.css), so it
// sits in the warm greys of the page in both themes: --surface-2 behind
// the text, the semantic hues for syntax. CSS variables resolve as the page
// renders, so one theme serves light and dark; the dark flag only tells
// CodeMirror which of its own defaults to start from.
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import type { Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { tags as t } from '@lezer/highlight'

const highlight = HighlightStyle.define([
  { tag: [t.propertyName, t.definition(t.propertyName)], color: 'var(--link)' },
  { tag: [t.string, t.special(t.string)], color: 'var(--ok)' },
  { tag: [t.number, t.bool, t.null, t.atom], color: 'var(--you)' },
  { tag: [t.keyword, t.operatorKeyword, t.modifier], color: 'var(--kind-agent)' },
  { tag: [t.comment, t.lineComment, t.blockComment], color: 'var(--muted)', fontStyle: 'italic' },
  { tag: [t.meta, t.punctuation, t.separator, t.bracket], color: 'var(--text-2)' },
  { tag: t.heading, color: 'var(--text)', fontWeight: '600' },
  { tag: [t.emphasis], fontStyle: 'italic' },
  { tag: [t.strong], fontWeight: '600' },
  { tag: [t.link, t.url], color: 'var(--link)', textDecoration: 'underline' },
  { tag: [t.monospace], color: 'var(--kind-shell)' },
  { tag: t.invalid, color: 'var(--bad)' },
])

function theme(dark: boolean): Extension {
  return [
    EditorView.theme(
      {
        '&': { backgroundColor: 'var(--surface-2)', color: 'var(--text)' },
        '.cm-content': { caretColor: 'var(--text)' },
        '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--text)' },
        '&.cm-focused .cm-selectionBackground, .cm-selectionBackground, ::selection': { backgroundColor: 'var(--accent-ring) !important' },
        '.cm-gutters': { backgroundColor: 'var(--surface-2)', color: 'var(--muted)', borderRight: '1px solid var(--border)' },
        '.cm-activeLine': { backgroundColor: 'var(--hover)' },
        '.cm-activeLineGutter': { backgroundColor: 'var(--hover)', color: 'var(--text-2)' },
        '.cm-foldPlaceholder': { backgroundColor: 'var(--hover)', border: '1px solid var(--border)', color: 'var(--muted)' },
        '.cm-matchingBracket, &.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--accent-bg)', outline: 'none' },
        '.cm-searchMatch': { backgroundColor: 'var(--you-bg)', outline: '1px solid var(--you-border)' },
        '.cm-tooltip': { backgroundColor: 'var(--surface)', border: '1px solid var(--border-strong)', color: 'var(--text)' },
        '.cm-panels': { backgroundColor: 'var(--surface)', color: 'var(--text)' },
      },
      { dark },
    ),
    syntaxHighlighting(highlight),
  ]
}

export const lightCode = theme(false)
export const darkCode = theme(true)
