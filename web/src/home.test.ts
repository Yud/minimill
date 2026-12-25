import { describe, expect, it } from 'vitest'
import type { InboxItem, Run } from './api'
import { closedWords, groupHome, pastItems } from './home'

const now = new Date('2026-12-02T12:00:00Z')
const run = (id: string, status: Run['status'], extra: Partial<Run> = {}): Run => ({
  id,
  project: 'app',
  workflow: 'ticket-to-pr',
  status,
  created_at: '2026-12-02T10:00:00Z',
  started_at: '2026-12-02T10:00:01Z',
  ...extra,
})
const item = (id: number, runId: string, kind: InboxItem['kind'], created_at: string): InboxItem => ({
  id,
  run: runId,
  kind,
  title: kind,
  status: 'open',
  created_at,
})

describe('groupHome', () => {
  const runs = [
    run('asks', 'waiting'),
    run('failed', 'failed', { ended_at: '2026-12-02T11:00:00Z' }),
    run('interrupted', 'waiting'),
    run('busy', 'running'),
    run('answered', 'waiting'),
    run('follows', 'waiting', { route_wait: { step: 5, work_item: 'ACME-1', events: ['code_host.pr.merged'] } }),
    run('later', 'queued'),
    run('done', 'succeeded', { ended_at: '2026-12-02T11:30:00Z' }),
    run('old', 'succeeded', { ended_at: '2026-11-30T11:30:00Z' }),
    run('elsewhere', 'running', { project: 'web' }),
  ]
  const open = [
    item(1, 'failed', 'failed', '2026-12-02T11:00:00Z'),
    item(2, 'interrupted', 'interrupted', '2026-12-02T11:50:00Z'),
    item(3, 'asks', 'question', '2026-12-02T11:40:00Z'),
  ]

  it('puts answers first, then interrupted, then failed runs', () => {
    const g = groupHome(runs, open, now)
    expect(g.needsYou.map((n) => n.item.run)).toEqual(['asks', 'interrupted', 'failed'])
  })

  it('shows each run once: a run that needs you is not also running or done', () => {
    const g = groupHome(runs, open, now)
    expect(g.running.map((r) => r.id).sort()).toEqual(['answered', 'busy', 'elsewhere'])
    expect(g.waiting.map((r) => r.id)).toEqual(['follows'])
    expect(g.queued.map((r) => r.id)).toEqual(['later'])
    expect(g.done.map((r) => r.id)).toEqual(['done'])
  })

  it('filters by project', () => {
    const g = groupHome(runs, open, now, 'web')
    expect(g.needsYou).toEqual([])
    expect(g.running.map((r) => r.id)).toEqual(['elsewhere'])
  })
})

describe('pastItems', () => {
  const runs = [run('a', 'succeeded'), run('b', 'failed', { project: 'web' })]
  const items: InboxItem[] = [
    { ...item(1, 'a', 'question', '2026-12-01T10:00:00Z'), status: 'answered' },
    { ...item(2, 'b', 'notice', '2026-12-02T10:00:00Z'), status: 'dismissed' },
    item(3, 'a', 'notice', '2026-12-02T11:00:00Z'),
  ]

  it('lists closed items, newest first, without the open ones', () => {
    expect(pastItems(runs, items).map((p) => p.item.id)).toEqual([2, 1])
  })

  it('filters by project', () => {
    expect(pastItems(runs, items, 'app').map((p) => p.item.id)).toEqual([1])
  })
})

describe('closedWords', () => {
  const closed = (extra: Partial<InboxItem>): InboxItem => ({ ...item(1, 'a', 'question', ''), ...extra })

  it('says how it closed', () => {
    expect(closedWords(closed({ status: 'answered', answer: { choice: 'install' } }))).toBe('Answered: Install')
    expect(closedWords(closed({ status: 'answered', answer: { text: 'Use npm' } }))).toBe('Answered: Use npm')
    expect(closedWords(closed({ status: 'dismissed', answered_at: '2026-12-02T10:00:00Z' }))).toBe('Dismissed')
    expect(closedWords(closed({ status: 'dismissed' }))).toBe('Closed with its run')
  })
})
