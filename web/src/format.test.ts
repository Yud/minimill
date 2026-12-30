import { describe, expect, it } from 'vitest'
import type { Step } from './api'
import { ago, duration, fullDate, readable, runLabel, stamp, usageModel, usageRows, usageSummary, when } from './format'

describe('format', () => {
  it('durations', () => {
    expect(duration(8_000)).toBe('8s')
    expect(duration(372_000)).toBe('6m 12s')
    expect(duration(4_080_000)).toBe('1h 08m')
  })
  it('ago', () => {
    const now = new Date('2026-12-02T12:00:00Z')
    expect(ago('2026-12-02T11:46:00Z', now)).toBe('14 min ago')
    expect(ago('2026-12-02T09:00:00Z', now)).toBe('3 h ago')
  })
  it('labels a run by its inputs', () => {
    const base = { id: '01JDEADBEEFCAFE', project: 'app', workflow: 'w', status: 'running' as const }
    expect(runLabel({ ...base, inputs: { ticket: 'ACME-123' } })).toBe('ACME-123')
    expect(runLabel({ ...base, inputs: { script: 'build', ticket: 'APP-42' } })).toBe('APP-42')
    expect(runLabel({ ...base, inputs: { script: 'build' } })).toBe('BEEFCAFE')
    expect(runLabel({ ...base, work_item: 'APP-42', inputs: { mode: 'fast' } })).toBe('APP-42')
    const sha = '0123456789abcdef0123456789abcdef01234567'
    expect(runLabel({ ...base, work_item: `acme/app:main:${sha}` })).toBe('main · 0123456')
    expect(runLabel({ ...base, work_item: `acme/app:main:checks:${sha}:failed` })).toBe('main · checks · 0123456 · failed')
    expect(runLabel({ ...base, work_item: 'github:acme/app#12' })).toBe('github:acme/app#12')
    expect(runLabel(base)).toBe('BEEFCAFE')
    expect(runLabel({ ...base, inputs: { ticket: 'https://app.asana.com/1/14/project/15/task/1221088910972318?focus=true' } })).toBe(
      'asana 1221088910972318',
    )
    expect(runLabel({ ...base, inputs: { ticket: 'https://acme.atlassian.net/browse/ACME-123' } })).toBe('ACME-123')
  })
})

describe('stamp', () => {
  it('is the day, the month in words and the 24-hour time, in local time; the year when not this one', () => {
    const now = new Date(2026, 11, 15)
    expect(stamp(new Date(2026, 11, 2, 14, 39), now)).toBe('2 Dec 14:39')
    expect(stamp(new Date(2027, 0, 9, 7, 5), now)).toBe('9 Jan 2027 07:05')
  })
  it('when: relative within a day, else the date', () => {
    const now = new Date(2026, 11, 15, 12, 0)
    expect(when(new Date(2026, 11, 15, 10, 0), now)).toBe('2 h ago')
    expect(when(new Date(2026, 11, 8, 13, 9), now)).toBe('8 Dec 13:09')
    expect(fullDate(new Date(2026, 11, 8, 13, 9, 5))).toBe('Tue 8 Dec 2026, 13:09:05')
  })
  it('readable: system values in words', () => {
    expect(readable('nothing_to_do')).toBe('Nothing to do')
    expect(readable('not_needed')).toBe('Not needed')
    expect(readable('ACME-12')).toBe('ACME-12')
    expect(readable('session/prompt: error')).toBe('session/prompt: error')
  })
  it('is empty without a date', () => {
    expect(stamp(undefined)).toBe('')
    expect(stamp('not a date')).toBe('')
  })

  it('labels usage values, totals first', () => {
    expect(usageRows({ inputTokens: 12000, total_tokens: 12500, model: 'm' })).toEqual([
      { label: 'Total tokens', value: '12,500' },
      { label: 'Input tokens', value: '12,000' },
      { label: 'Model', value: 'm' },
    ])
    expect(usageRows(undefined)).toEqual([])
    expect(usageRows(7)).toEqual([{ label: 'Usage', value: '7' }])
  })
})

describe('usageModel', () => {
  it('reads the model from a usage report', () => {
    expect(usageModel({ totalTokens: 3, model: 'opus' })).toBe('opus')
    expect(usageModel({ totalTokens: 3 })).toBeUndefined()
    expect(usageModel(undefined)).toBeUndefined()
    expect(usageModel([1])).toBeUndefined()
  })
})

describe('usageSummary', () => {
  // A real report: an agent session that found its ticket already done.
  const report = { inputTokens: 12, outputTokens: 1038, cachedReadTokens: 107919, cachedWriteTokens: 16784, totalTokens: 125753 }
  it('leads with the tokens not read from the cache', () => {
    expect(usageSummary(report)).toEqual({ tokens: '17,834', cached: '107,919' })
    expect(usageRows(report)[0]).toEqual({ label: 'Tokens, without cache reads', value: '17,834' })
  })
  it('finds cache reads by any runtime naming', () => {
    expect(usageSummary({ total_tokens: 100, cache_read_input_tokens: 60 })).toEqual({ tokens: '40', cached: '60' })
  })
  it('without cache reads, is the total; without a total, nothing', () => {
    expect(usageSummary({ totalTokens: 500, inputTokens: 400 })).toEqual({ tokens: '500', cached: '' })
    expect(usageRows({ totalTokens: 500 })[0]?.label).toBe('Total tokens')
    expect(usageSummary({ inputTokens: 5 })).toBeUndefined()
    expect(usageSummary(undefined)).toBeUndefined()
  })
})

describe('errorWords', () => {
  it('words a protocol error, keeps others', async () => {
    const { errorWords } = await import('./format')
    expect(errorWords('session/prompt: rpc error -32602: Invalid params')).toBe('The agent runtime rejected the request (invalid params)')
    expect(errorWords('exit status 1')).toBe('exit status 1')
  })
})

describe('waiting for events', () => {
  it('has its own status, apart from waiting for you', async () => {
    const { shownStatus } = await import('./format')
    const run = { id: 'r1', project: 'app', workflow: 'w', status: 'waiting' as const }
    expect(shownStatus(run)).toBe('waiting')
    expect(shownStatus({ ...run, route_wait: { step: 5, work_item: 'ACME-1', events: [] } })).toBe('waiting_for_events')
  })

  it('says event types in words', async () => {
    const { eventWords } = await import('./format')
    expect(eventWords('code_host.review.submitted')).toBe('review submitted')
    expect(eventWords('code_host.pr.merged')).toBe('PR merged')
    expect(eventWords('odd')).toBe('odd')
  })
})

it("says just now for a time a little ahead of the page's clock", () => {
  const now = new Date('2026-12-02T10:00:00Z')
  expect(when('2026-12-02T10:00:20Z', now)).toBe('just now')
  expect(when('2026-12-02T12:00:00Z', now)).toBe(stamp('2026-12-02T12:00:00Z', now))
})
