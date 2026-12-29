// The Connectors page's logic:
// an event's fields from its schema, the filter rows to and from a
// trigger's if: expression, input defaults, and a trigger in words.
import type { EventInfo, Input, JsonSchema, Trigger } from './api'

/** A field of an event's payload. */
export interface Field {
  name: string
  type: string
  description?: string
}

/** The fields of a payload schema, in the schema's order. */
export function fieldsOf(schema?: JsonSchema): Field[] {
  return Object.entries(schema?.properties ?? {}).map(([name, s]) => ({
    name,
    type: s.type === 'array' ? `list of ${s.items?.type ?? 'values'}` : (s.type ?? 'value'),
    description: s.description,
  }))
}

export type Op = 'is' | 'is_not' | 'contains' | 'includes'

/** One row of the filter: event.payload.<field> <op> <value>. */
export interface Condition {
  field: string
  op: Op
  value: string
}

export const opLabels: Record<Op, string> = { is: 'is', is_not: 'is not', contains: 'contains', includes: 'includes' }

/** The operators that fit a field: includes for lists, the rest for text. */
export function opsFor(f?: Field): Op[] {
  return f?.type.startsWith('list') ? ['includes'] : ['is', 'is_not', 'contains']
}

/** A Jinja string literal. */
export function quote(s: string): string {
  return `'${s.replace(/\\/g, '\\\\').replace(/'/g, "\\'")}'`
}

function unquote(s: string): string | undefined {
  const m = /^'((?:[^'\\]|\\.)*)'$/.exec(s.trim())
  return m ? m[1]!.replace(/\\(.)/g, '$1') : undefined
}

function conditionExpr(c: Condition): string {
  const f = `event.payload.${c.field}`
  switch (c.op) {
    case 'is':
      return `${f} == ${quote(c.value)}`
    case 'is_not':
      return `${f} != ${quote(c.value)}`
    case 'contains':
    case 'includes':
      return `${quote(c.value)} in ${f}`
  }
}

/** The if: expression the rows write; empty for no rows. */
export function toExpression(conds: Condition[], fields: Field[]): string {
  return conds
    .filter((c) => c.field)
    .map((c) => {
      const f = fields.find((x) => x.name === c.field)
      // a list field only takes "includes", a text field never does
      const op = opsFor(f).includes(c.op) ? c.op : opsFor(f)[0]!
      return conditionExpr({ ...c, op })
    })
    .join(' and ')
}

const fieldRe = /^event\.payload\.([A-Za-z_][A-Za-z0-9_]*)$/

/** Splits an expression on " and " outside quotes. */
function splitAnd(expr: string): string[] {
  const parts: string[] = []
  let cur = ''
  let inQuote = false
  for (let i = 0; i < expr.length; i++) {
    const ch = expr[i]!
    if (inQuote && ch === '\\') {
      cur += ch + (expr[i + 1] ?? '')
      i++
      continue
    }
    if (ch === "'") inQuote = !inQuote
    if (!inQuote && expr.startsWith(' and ', i)) {
      parts.push(cur)
      cur = ''
      i += 4
      continue
    }
    cur += ch
  }
  parts.push(cur)
  return parts
}

/**
 * The rows an expression is made of, or undefined when the rows can't show
 * it (then the form shows it as text). An empty expression is no rows.
 */
export function fromExpression(expr: string | undefined, fields: Field[]): Condition[] | undefined {
  if (!expr?.trim()) return []
  const out: Condition[] = []
  for (const raw of splitAnd(expr.trim())) {
    const part = raw.trim()
    let m = /^(.+?) (==|!=) ('.*')$/.exec(part)
    if (m) {
      const field = fieldRe.exec(m[1]!.trim())?.[1]
      const value = unquote(m[3]!)
      if (!field || value === undefined) return undefined
      out.push({ field, op: m[2] === '==' ? 'is' : 'is_not', value })
      continue
    }
    m = /^('.*') in (.+)$/.exec(part)
    if (m) {
      const value = unquote(m[1]!)
      const field = fieldRe.exec(m[2]!.trim())?.[1]
      if (!field || value === undefined) return undefined
      const f = fields.find((x) => x.name === field)
      out.push({ field, op: f?.type.startsWith('list') ? 'includes' : 'contains', value })
      continue
    }
    return undefined
  }
  return out
}

/** The payload field an input template reads, or undefined for fixed text or anything else. */
export function inputField(template: string | undefined): string | undefined {
  return /^\{\{\s*event\.payload\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}$/.exec(template ?? '')?.[1]
}

export const fieldTemplate = (field: string) => `{{ event.payload.${field} }}`

/**
 * Templates for a workflow's inputs: an input named like a field gets that
 * field, and ticket (or url, link) gets url. Others stay empty.
 */
export function defaultInputs(inputs: Input[], fields: Field[]): Record<string, string> {
  const names = new Set(fields.map((f) => f.name))
  const out: Record<string, string> = {}
  for (const i of inputs) {
    if (names.has(i.name)) out[i.name] = fieldTemplate(i.name)
    else if (['ticket', 'link', 'issue', 'task'].includes(i.name) && names.has('url')) out[i.name] = fieldTemplate('url')
    else out[i.name] = ''
  }
  return out
}

export type Repeat = 'never' | 'after_failure' | 'always'

/** What to do when the workflow has already run for this item. */
export function repeatWords(r: string | undefined): string {
  switch (r) {
    case 'after_failure':
      return 'Only if earlier runs failed'
    case 'always':
      return 'Run again'
    default:
      return 'Skip'
  }
}

export const repeatQuestion = (noun: string) => `If this workflow already ran for this ${noun}`

/** A filter in shorter words: event.payload. dropped. */
export function filterWords(expr: string): string {
  return expr.replace(/event\.payload\./g, '')
}

/** The trigger in words, after its workflow: project, filter, how often. Noun is what its work item is (eventNoun). */
export function triggerWords(t: Trigger, noun = 'ticket'): string {
  const parts = [`on ${t.project}`]
  if (t.on.if) parts.push(`if ${filterWords(t.on.if)}`)
  parts.push(noun === 'event' && !byLink(t) && !t.work_item.key ? 'Every event starts a run' : `${repeatQuestion(byLink(t) ? 'ticket' : noun)}: ${repeatWords(t.repeat)}`)
  return parts.join(' · ')
}

/** A trigger finds its work item by the link a run made, such as to the PR it opened. */
export const byLink = (t: Trigger) => t.work_item.match === 'links'

/** Whether triggers can use an event: a query reports it, or it's about a resource a run linked. */
export const canTrigger = (e: { query?: string; resource?: string }) => !!(e.query || e.resource)

/**
 * A blank trigger on an event. One on a resource, such as a PR, continues
 * the work item whose run opened it, every time it happens.
 */
export function newTrigger(event: string, resource?: string, noKey?: boolean): Trigger {
  if (resource) return { id: '', enabled: true, workflow: '', project: '', on: { event }, work_item: { match: 'links' }, inputs: {}, repeat: 'always' }
  return { id: '', enabled: true, workflow: '', project: '', on: { event }, work_item: { create: true }, inputs: {}, repeat: noKey ? 'always' : 'never' }
}

/**
 * A trigger's work item rule, fitted to its event: an event on a PR finds
 * the work item by link; a ticket's event by its key, so a `match: links`
 * saved on one (by an older chief) becomes a key, made if new.
 */
export function fitWorkItem(t: Trigger, linked: boolean): Trigger['work_item'] {
  const key = t.work_item?.key ? { key: t.work_item.key } : {}
  if (linked) return { match: 'links', ...key }
  if (t.work_item?.match === 'links') return { create: true, ...key }
  return t.work_item ?? {}
}

/**
 * The parameters a trigger on an event gives: the interface event's when
 * it names that, else the connector's own query's.
 */
export function paramsOf(on: string, event: EventInfo): JsonSchema | undefined {
  return on === event.type ? event.query_input : event.interface_input
}

/** The trigger as the API takes it: empty fields left out, the workflow by id when known. */
export function forSave(t: Trigger): Trigger {
  const out: Trigger = { ...t, on: { event: t.on.event }, work_item: { ...t.work_item } }
  if (t.workflow_id) out.workflow = t.workflow_id
  delete out.workflow_id
  delete out.broken
  if (t.on.if?.trim()) out.on.if = t.on.if.trim()
  const w = Object.fromEntries(Object.entries(t.on.with ?? {}).filter(([, v]) => v !== '' && v !== undefined))
  if (Object.keys(w).length) out.on.with = w
  out.inputs = Object.fromEntries(Object.entries(t.inputs ?? {}).filter(([, v]) => v !== ''))
  if (!t.when?.trim()) delete out.when
  if (!t.work_item.key?.trim()) delete out.work_item.key
  return out
}

/** "40 s ago", "3 min ago", "in 20 s": short, for poll times. */
export function relative(at: string | undefined, now = Date.now()): string {
  if (!at) return ''
  const s = Math.round((new Date(at).getTime() - now) / 1000)
  const a = Math.abs(s)
  const v = a < 60 ? `${a} s` : a < 3600 ? `${Math.round(a / 60)} min` : a < 86400 ? `${Math.round(a / 3600)} h` : `${Math.round(a / 86400)} d`
  return s < 0 ? `${v} ago` : `in ${v}`
}

/** A poll interval: "30 s", "5 min". */
export function everyWords(seconds: number): string {
  return seconds < 60 ? `${Math.round(seconds)} s` : seconds < 3600 ? `${Math.round(seconds / 60)} min` : `${Math.round(seconds / 3600)} h`
}

/** A folder for display: a home folder as ~. "/" is your own settings. */
export function folderWords(scope: string): string {
  if (scope === '/') return 'your settings (~/.minimill)'
  return scope.replace(/^\/(Users|home)\/[^/]+(?=\/|$)/, '~')
}

/**
 * Where a project's login for a connector is set, when not in the
 * project's own settings (its folder is the scope): your settings, or a
 * folder config that may serve other projects too. '' for its own.
 */
export function loginSource(scope: string, projectPath: string | undefined): string {
  if (scope === '/') return 'set in your settings'
  if (projectPath && scope === projectPath) return ''
  return `set in a folder config in ${folderWords(scope)}`
}

/** A ticket in words: its key and summary, from an event's payload. */
export function ticketWords(payload: Record<string, unknown> | undefined): string {
  const p = payload ?? {}
  return [p.key, p.summary].filter((x) => x !== undefined && x !== null && x !== '').map(String).join(' ')
}

/** The triggers that start a workflow in a project: by its id, or by name when it has none. */
export function triggersOf(triggers: Trigger[], project: string, workflow: string, id?: string): Trigger[] {
  return triggers.filter((t) => t.project === project && (id && t.workflow_id ? t.workflow_id === id : t.workflow === workflow))
}

/**
 * Earlier runs with the same inputs you entered: every text input you
 * filled in has the same value, such as the same ticket. Newest first, as
 * the runs list comes.
 */
export function sameInputRuns<R extends { inputs?: Record<string, unknown> }>(runs: R[], inputs: Record<string, unknown>): R[] {
  const entered = Object.entries(inputs).filter((e): e is [string, string] => typeof e[1] === 'string' && e[1].trim() !== '')
  if (!entered.length) return []
  return runs.filter((r) => entered.every(([name, v]) => r.inputs?.[name] === v.trim()))
}
