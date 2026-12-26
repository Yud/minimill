// Home's attention queue: one list
// across projects, grouped by what it asks of you.
import type { InboxItem, Run } from './api'
import { readable } from './format'

export interface NeedsYou {
  item: InboxItem
  run?: Run
}

export interface HomeGroups {
  needsYou: NeedsYou[]
  /** Runs that wait for events, such as a review of their PR. */
  waiting: Run[]
  running: Run[]
  queued: Run[]
  done: Run[]
}

/** How recent a finished run must be to show under "Done recently". */
export const recentMs = 24 * 3600 * 1000

// Items waiting for an answer come before failed runs, which only need a
// look, and notices, which only tell you something.
const order: Record<InboxItem['kind'], number> = { question: 0, decision: 0, interrupted: 1, failed: 2, notice: 3, cleanup: 3 }

const time = (s?: string) => (s ? new Date(s).getTime() : 0)

export function groupHome(runs: Run[], open: InboxItem[], now = new Date(), project = ''): HomeGroups {
  const byId = new Map(runs.map((r) => [r.id, r]))
  const mine = (r?: Run) => !project || r?.project === project
  const needsYou = open
    .filter((item) => item.status === 'open')
    .map((item) => ({ item, run: byId.get(item.run) }))
    .filter((n) => mine(n.run))
    .sort((a, b) => order[a.item.kind] - order[b.item.kind] || time(b.item.created_at) - time(a.item.created_at))
  const flagged = new Set(needsYou.map((n) => n.item.run))
  const shown = runs.filter((r) => mine(r) && !flagged.has(r.id))
  return {
    needsYou,
    waiting: shown.filter((r) => r.route_wait).sort((a, b) => time(b.route_wait?.since) - time(a.route_wait?.since)),
    // Any other waiting run with no open item has just been answered: it's
    // about to run again.
    running: shown.filter((r) => r.status === 'running' || (r.status === 'waiting' && !r.route_wait)).sort((a, b) => time(b.started_at) - time(a.started_at)),
    queued: shown.filter((r) => r.status === 'queued').sort((a, b) => time(a.created_at) - time(b.created_at)),
    done: shown
      .filter((r) => r.ended_at && now.getTime() - time(r.ended_at) < recentMs)
      .sort((a, b) => time(b.ended_at) - time(a.ended_at)),
  }
}

export interface PastItem {
  item: InboxItem
  run?: Run
}

/** Notifications no longer open, newest first; of one project if given. */
export function pastItems(runs: Run[], items: InboxItem[], project = ''): PastItem[] {
  const byId = new Map(runs.map((r) => [r.id, r]))
  return items
    .filter((item) => item.status !== 'open')
    .map((item) => ({ item, run: byId.get(item.run) }))
    .filter((p) => !project || p.run?.project === project)
    .sort((a, b) => time(b.item.created_at) - time(a.item.created_at) || b.item.id - a.item.id)
}

/** How a notification closed. One you never closed closed with its run. */
export function closedWords(item: InboxItem): string {
  if (item.status === 'answered') {
    const said = [item.answer?.choice && readable(item.answer.choice), item.answer?.text].filter(Boolean).join(': ')
    return said ? `Answered: ${said}` : 'Answered'
  }
  return item.answered_at ? 'Dismissed' : 'Closed with its run'
}

/** A notification's text: its title, and what it shows when opened. */
export interface ItemWords {
  title: string
  /** Markdown. */
  body?: string
  /** The raw error, word for word. */
  error?: string
  /** The body starts with the title, so the title stays cut when open. */
  repeats?: boolean
}

/** One line up to this long shows as it is, with nothing to open. */
const shortLine = 120
const isShort = (text: string) => text.length <= shortLine && !text.includes('\n')
const firstLine = (text: string) => text.split('\n')[0]!.trim()

/**
 * A notification in words. It has a body or an error only when its title
 * doesn't already say it all. A question without a title of its own takes
 * its first line. So does a notice that has only a long title: it opens to
 * all of it, word for word, since it's likely a raw error.
 */
export function itemWords(item: InboxItem): ItemWords {
  const b = item.body
  if (item.kind === 'notice' || item.kind === 'failed') {
    const all = item.title.trim()
    const raw = b?.error?.trim()
    const body = b?.body?.trim() || undefined
    const error = raw && !all.includes(raw) ? raw : undefined
    if (!body && !error && !isShort(all)) return { title: firstLine(all), error: all, repeats: true }
    return { title: all, body, error }
  }
  const text = (b?.question ?? b?.message ?? item.title).trim()
  const title = item.title.trim()
  if (title && title !== text) return { title, body: text }
  if (isShort(text)) return { title: text }
  return { title: firstLine(text), body: text, repeats: true }
}

/** What kind of notification it is, in words. */
export const kindLabel: Record<InboxItem['kind'], string> = {
  question: 'Question',
  decision: 'Decision',
  interrupted: 'Interrupted',
  failed: 'Failed',
  notice: 'Notice',
  cleanup: 'Unpushed work',
}
