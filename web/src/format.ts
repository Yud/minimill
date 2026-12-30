import type { Run } from './api'

/** "8s", "6m 12s", "1h 08m". */
export function duration(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, '0')}s`
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, '0')}m`
}

/** From start to end, or to now while it runs. */
export function took(start?: string, end?: string, now = new Date()): string {
  if (!start) return ''
  return duration((end ? new Date(end) : now).getTime() - new Date(start).getTime())
}

const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

const toDate = (at?: string | Date) => {
  if (!at) return undefined
  const d = typeof at === 'string' ? new Date(at) : at
  return Number.isNaN(d.getTime()) ? undefined : d
}

/**
 * A date and time, short and unambiguous in any locale: "2 Dec 14:39"
 * (24-hour, local time), with the year when it isn't this year's.
 */
export function stamp(at?: string | Date, now = new Date()): string {
  const d = toDate(at)
  if (!d) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  const year = d.getFullYear() === now.getFullYear() ? '' : ` ${d.getFullYear()}`
  return `${d.getDate()} ${months[d.getMonth()]}${year} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** The full date, for a tooltip: "Wed 2 Dec 2026, 14:39:05". */
export function fullDate(at?: string | Date): string {
  const d = toDate(at)
  if (!d) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  const day = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][d.getDay()]
  return `${day} ${d.getDate()} ${months[d.getMonth()]} ${d.getFullYear()}, ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/**
 * Relative within a day ("14 min ago"), else the short date ("2 Dec 14:39").
 * A time just ahead of now is "just now": the page's clock ticks, so it can
 * be a little behind.
 */
export function when(at?: string | Date, now = new Date()): string {
  const d = toDate(at)
  if (!d) return ''
  const s = (now.getTime() - d.getTime()) / 1000
  return s > -60 && s < 86400 ? ago(d.toISOString(), now) : stamp(d, now)
}

/** "just now", "14 min ago", "3 h ago", "2 d ago". */
export function ago(at?: string, now = new Date()): string {
  if (!at) return ''
  const s = (now.getTime() - new Date(at).getTime()) / 1000
  if (s < 45) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return `${Math.round(s / 86400)} d ago`
}

/**
 * A short form of a URL input: an issue key in it (ACME-123), else the
 * site's name and the last part of the path ("asana 1221088910972318").
 */
export function shortURL(value: string): string {
  let u: URL
  try {
    u = new URL(value)
  } catch {
    return value
  }
  // "github:acme/app#12" parses as a URL too, but isn't a link.
  if (!/^https?:$/.test(u.protocol)) return value
  const parts = u.pathname.split('/').filter(Boolean)
  const key = parts.find((p) => /^[A-Z][A-Z0-9_]+-\d+$/.test(p))
  if (key) return key
  const labels = u.hostname.split('.')
  const site = labels.length >= 2 ? labels[labels.length - 2]! : u.hostname
  const last = parts[parts.length - 1]
  return last ? `${site} ${last}` : site
}

/**
 * A work item's key to show. One for a commit, "acme/app:main:<full sha>",
 * becomes "main · ae8ed7e": the project is shown next to it.
 */
function workItemWords(key: string): string {
  if (!/:[0-9a-f]{40}(:|$)/.test(key)) return key
  const parts = key.split(':')
  if (parts[0]!.includes('/')) parts.shift()
  return parts.map((p) => (/^[0-9a-f]{40}$/.test(p) ? p.slice(0, 7) : p)).join(' · ')
}

/**
 * What the run is about: its inputs' values (a ticket key, usually), URLs
 * shortened. Empty when only the run id is available.
 */
export function runReference(run: Run): string {
  const inputs = run.inputs ?? {}
  for (const candidate of [inputs.title, inputs.ticket, run.work_item && workItemWords(run.work_item)]) {
    if (typeof candidate === 'string' && candidate.trim() && !candidate.trim().includes('\n')) {
      return shortURL(candidate.trim())
    }
  }
  // Scripted runs can carry whole commands and configuration in their inputs.
  if ('script' in inputs) return ''
  const values = Object.values(inputs).filter(
    (v): v is string | number | boolean => ['string', 'number', 'boolean'].includes(typeof v),
  )
  if (values.length > 0) return values.map((v) => (typeof v === 'string' ? shortURL(v) : String(v))).join(' · ')
  return ''
}

export function runLabel(run: Run): string {
  return runReference(run) || run.id.slice(-8)
}

/** A run's status to show: a run that waits for events isn't waiting for you. */
export const shownStatus = (run: Run) => (run.route_wait ? 'waiting_for_events' : run.status)

/** An event type in words, without who reports it: "code_host.review.submitted" → "review submitted". */
export const eventWords = (type: string) =>
  type
    .split('.')
    .slice(1)
    .join(' ')
    .replace(/_/g, ' ')
    .replace(/\b(pr|mr)\b/g, (w) => w.toUpperCase()) || type

export const ended = (s: string) => ['succeeded', 'failed', 'aborted', 'cancelled'].includes(s)

// usageModel is the model an attempt ran on, which Minimill adds to its
// usage report; undefined when it isn't known.
export function usageModel(u: unknown): string | undefined {
  if (u === null || typeof u !== 'object' || Array.isArray(u)) return undefined
  const m = (u as Record<string, unknown>).model
  return typeof m === 'string' && m ? m : undefined
}

// usageRows turns a runtime's usage report into labeled values.
// Runtimes name their own fields, so each name is turned into words:
// totalTokens or total_tokens → "Total tokens". With cache reads, the
// tokens without them come first (usageSummary); then totals.
export function usageRows(u: unknown): { label: string; value: string }[] {
  if (u === null || typeof u !== 'object' || Array.isArray(u)) {
    return u === undefined || u === null ? [] : [{ label: 'Usage', value: JSON.stringify(u) }]
  }
  const words = (k: string) => {
    const s = k.replace(/([a-z0-9])([A-Z])/g, '$1 $2').replace(/[_-]+/g, ' ').toLowerCase().trim()
    return s.charAt(0).toUpperCase() + s.slice(1)
  }
  const value = (v: unknown) => (typeof v === 'number' ? v.toLocaleString('en-US') : typeof v === 'string' ? v : JSON.stringify(v))
  const rows = Object.entries(u as Record<string, unknown>)
    .sort(([a], [b]) => Number(/^total/i.test(b)) - Number(/^total/i.test(a)))
    .map(([k, v]) => ({ label: words(k), value: value(v) }))
  const sum = usageSummary(u)
  return sum?.cached ? [{ label: 'Tokens, without cache reads', value: sum.tokens }, ...rows] : rows
}

/**
 * The tokens worth looking at in a usage report: those not read back from
 * the cache, and the cache reads beside them. Agents send the whole
 * conversation again each turn, mostly from the cache, which costs a small
 * fraction of new input; a total that adds them in looks far bigger than
 * the work. Runtimes name their own fields: cache reads are found by name
 * (cachedReadTokens, cache_read_input_tokens...). Undefined without a total.
 */
export function usageSummary(u: unknown): { tokens: string; cached: string } | undefined {
  if (u === null || typeof u !== 'object' || Array.isArray(u)) return undefined
  const entries = Object.entries(u as Record<string, unknown>).filter((e): e is [string, number] => typeof e[1] === 'number')
  const total = entries.find(([k]) => /^total.*tokens?$/i.test(k.replace(/[_-]/g, '')))?.[1]
  if (total === undefined) return undefined
  const cached = entries.filter(([k]) => /cache.*read|read.*cache/i.test(k)).reduce((n, [, v]) => n + v, 0)
  const fmt = (n: number) => n.toLocaleString('en-US')
  return { tokens: fmt(total - cached), cached: cached ? fmt(cached) : '' }
}

/** A value from the system, in words: "nothing_to_do" → "Nothing to do". */
export function readable(value: string): string {
  if (!/^[a-z][a-z0-9]*([_-][a-z0-9]+)*$/.test(value)) return value
  const words = value.replace(/[_-]/g, ' ')
  return words.charAt(0).toUpperCase() + words.slice(1)
}

/**
 * An error in words, when its raw text is a protocol error: "session/prompt:
 * rpc error -32602: Invalid params" → "The agent runtime rejected the
 * request (invalid params)". Other errors are already words.
 */
export function errorWords(raw: string): string {
  const rpc = /rpc error -?\d+: (.+)$/i.exec(raw)
  if (rpc) return `The agent runtime rejected the request (${rpc[1]!.trim().replace(/\.$/, '').toLowerCase()})`
  return raw
}
