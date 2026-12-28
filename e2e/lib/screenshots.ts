import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'

type Role = Parameters<Page['getByRole']>[0]
type Target = { label: string } | { role: Role; name: string }
export type Step = { action: 'click' | 'wait'; target: Target }
  | { action: 'fill' | 'select'; target: Target; value: string }
export type Screenshot = { title: string; path: string; steps: Step[] }

const roles = new Set([
  'alert', 'alertdialog', 'application', 'article', 'banner', 'blockquote', 'button', 'caption', 'cell',
  'checkbox', 'code', 'columnheader', 'combobox', 'complementary', 'contentinfo', 'definition', 'deletion',
  'dialog', 'directory', 'document', 'emphasis', 'feed', 'figure', 'form', 'generic', 'grid', 'gridcell',
  'group', 'heading', 'img', 'insertion', 'link', 'list', 'listbox', 'listitem', 'log', 'main', 'marquee',
  'math', 'menu', 'menubar', 'menuitem', 'menuitemcheckbox', 'menuitemradio', 'meter', 'navigation', 'none',
  'note', 'option', 'paragraph', 'presentation', 'progressbar', 'radio', 'radiogroup', 'region', 'row',
  'rowgroup', 'rowheader', 'scrollbar', 'search', 'searchbox', 'separator', 'slider', 'spinbutton', 'status',
  'strong', 'subscript', 'superscript', 'switch', 'tab', 'table', 'tablist', 'tabpanel', 'term', 'textbox',
  'time', 'timer', 'toolbar', 'tooltip', 'tree', 'treegrid', 'treeitem',
])

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('expected an object')
  return value as Record<string, unknown>
}

function keys(value: Record<string, unknown>, expected: string[]) {
  if (Object.keys(value).length !== expected.length || !expected.every((key) => Object.hasOwn(value, key))) {
    throw new Error(`expected fields ${expected.join(', ')}`)
  }
}

function nonempty(value: unknown, field: string): string {
  if (typeof value !== 'string' || !value.trim()) throw new Error(`${field} must be a non-empty string`)
  return value
}

function parseStep(value: unknown): Step {
  const step = object(value)
  const { action } = step
  if (action !== 'click' && action !== 'fill' && action !== 'select' && action !== 'wait') {
    throw new Error('action must be click, fill, select or wait')
  }
  const needsValue = action === 'fill' || action === 'select'
  keys(step, needsValue ? ['action', 'target', 'value'] : ['action', 'target'])
  const locator = object(step.target)
  let target: Target
  if (Object.hasOwn(locator, 'label')) {
    keys(locator, ['label'])
    target = { label: nonempty(locator.label, 'label') }
  } else {
    keys(locator, ['role', 'name'])
    const role = nonempty(locator.role, 'role')
    if (!roles.has(role)) throw new Error('expected a valid ARIA role')
    target = { role: role as Role, name: nonempty(locator.name, 'name') }
  }
  if (!needsValue) return { action, target }
  if (typeof step.value !== 'string') throw new Error('value must be a string')
  return { action, target, value: step.value }
}

export function parseList(json: string): Screenshot[] {
  let list: unknown
  try {
    list = JSON.parse(json)
  } catch {
    throw new Error('The screenshot list must be valid JSON.')
  }
  if (!Array.isArray(list) || !list.length) throw new Error('Expected a non-empty array of screenshots.')
  return list.map((value, index) => {
    try {
      const entry = object(value)
      keys(entry, ['title', 'path', 'steps'])
      const title = nonempty(entry.title, 'title')
      const path = nonempty(entry.path, 'path')
      const base = 'http://localhost'
      const url = new URL(path, base)
      if (!path.startsWith('/') || path.startsWith('//') || url.origin !== base
        || !url.searchParams.get('project')?.trim() || url.searchParams.has('token')) {
        throw new Error('path must be a local page with ?project= and without a token')
      }
      if (!Array.isArray(entry.steps)) throw new Error('steps must be an array')
      const steps = entry.steps.map((step, index) => {
        try {
          return parseStep(step)
        } catch (error) {
          throw new Error(`step ${index + 1}: ${(error as Error).message}`)
        }
      })
      return { title, path: url.pathname + url.search + url.hash, steps }
    } catch (error) {
      throw new Error(`Screenshot ${index + 1}: ${(error as Error).message}`)
    }
  })
}

export type Result = { title: string; status: 'passed'; file: string }
  | { title: string; status: 'failed'; error: string; controls: string[]; file?: string }

export function writeUnique(dir: string, title: string, extension: string, contents: string | Buffer): string {
  const stem = title.toLowerCase().replace(/[^a-z0-9]+/g, '-').slice(0, 100).replace(/^-|-$/g, '') || 'screenshot'
  for (let count = 1; ; count++) {
    const file = `${stem}${count === 1 ? '' : `-${count}`}.${extension}`
    try {
      writeFileSync(join(dir, file), contents, { flag: 'wx' })
      return file
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error
    }
  }
}

export function writeResults(dir: string, results: Result[]): string {
  return writeUnique(dir, 'results', 'json', JSON.stringify(results, null, 2) + '\n')
}
