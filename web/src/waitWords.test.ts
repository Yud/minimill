import { describe, expect, it } from 'vitest'
import type { Kinds, RouteWait } from './api'
import { continueTip, homeWaitText, waitDetails, waitLinks } from './waitWords'

const kinds: Kinds = {
  connectors: [],
  interfaces: [
    {
      name: 'tracker',
      description: '',
      label: 'Tracker',
      question: '',
      noun: 'ticket',
      events: [{ event: 'tracker.ticket.completed', description: 'The ticket was completed: done or canceled' }],
    },
    {
      name: 'code_host',
      description: '',
      label: 'Code host',
      question: '',
      noun: 'PR',
      events: [{ event: 'code_host.pr.merged', description: 'The PR was merged' }],
    },
  ],
}
const url = 'https://tracker.example/T-1'
const base: RouteWait = { step: 1, work_item: 'T-1', events: [], reason: 'Waiting for T-1', since: '2026-12-24T10:52:00Z' }

describe('an agent waiting for one event', () => {
  const w: RouteWait = { ...base, events: ['tracker.ticket.completed'], links: ['ref:1', url], conditions: [{ event: 'tracker.ticket.completed', on: ['ref:1', url] }] }
  it('links to the resource by its noun', () => expect(waitLinks(w, kinds)).toEqual([{ href: url, text: 'Open ticket' }]))
  it('describes the event first', () =>
    expect(waitDetails(w, kinds)).toEqual([{ description: 'The ticket was completed: done or canceled', event: 'tracker.ticket.completed', on: ['ref:1', url], if: undefined }]))
  it('keeps the sentence on Home without a prefix', () => expect(homeWaitText(w)).toEqual({ text: 'Waiting for T-1', markdown: true }))
})

describe('an agent waiting for several events', () => {
  const pr = 'https://code.example/pr/2'
  const w: RouteWait = {
    ...base,
    events: ['tracker.ticket.completed', 'code_host.pr.merged'],
    conditions: [
      { event: 'tracker.ticket.completed', on: [url] },
      { event: 'code_host.pr.merged', on: [pr], if: 'x' },
    ],
  }
  it('has a link per resource, each with its own noun', () =>
    expect(waitLinks(w, kinds)).toEqual([
      { href: url, text: 'Open ticket' },
      { href: pr, text: 'Open PR' },
    ]))
  it('has one detail per event', () => expect(waitDetails(w, kinds).map((d) => d.description)).toEqual(['The ticket was completed: done or canceled', 'The PR was merged']))
})

describe('an agent waiting only for a time', () => {
  const w: RouteWait = { ...base, reason: 'Waiting until tomorrow' }
  it('has no links or details', () => {
    expect(waitLinks(w, kinds)).toEqual([])
    expect(waitDetails(w, kinds)).toEqual([])
  })
  it('shows the sentence on Home', () => expect(homeWaitText(w).text).toBe('Waiting until tomorrow'))
})

describe('a route step waiting for events', () => {
  const w: RouteWait = { step: 2, work_item: 'T-1', events: ['code_host.pr.merged'], links: [url] }
  it('links by the first event noun', () => expect(waitLinks(w, kinds)).toEqual([{ href: url, text: 'Open PR' }]))
  it('lists its events', () => expect(waitDetails(w, kinds)).toEqual([{ description: 'The PR was merged', event: 'code_host.pr.merged' }]))
  it('keeps "Waits for:" on Home', () => expect(homeWaitText(w)).toEqual({ text: 'Waits for: PR merged', markdown: false }))
})

it('names the skipped blocker or ends a timer', () => {
  const wait = { step: 1, work_item: '', events: [], reason: 'Waiting for [ABC-1](https://example.com/1)' }
  expect(continueTip({ ...wait, links: ['ticket:1'] })).toBe('Start without waiting for ABC-1')
  expect(continueTip({ ...wait, reason: 'Cooling off' })).toBe('End the timer and start now')
})
