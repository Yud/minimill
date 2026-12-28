// What a run waits for, in words.
// The run page shows the sentence and a link; the event names go under Details.
import type { Kinds, RouteWait } from './api'
import { eventNoun, interfaceOf } from './kinds'
import { eventWords } from './format'

/** Use the agent's readable label, including a linked ticket's key. */
export function waitSubject(reason: string): string {
  return reason.replace(/^waiting for\s+/i, '').replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
}

export function continueTip(wait: RouteWait): string {
  return wait.conditions?.length || wait.links?.length
    ? `Start without waiting for ${waitSubject(wait.reason ?? '')}`
    : 'End the timer and start now'
}

export interface WaitLink {
  href: string
  /** "Open ticket": the noun is the connector's word for the resource. */
  text: string
}

export interface WaitDetail {
  /** The event's description from its interface, when it has one. */
  description?: string
  /** The internal event name. */
  event: string
  /** The resources it is about, and the condition's `if`. */
  on?: string[]
  if?: string
}

const isURL = (v: string) => /^https?:\/\//.test(v)

/** The links to what a run waits for, one per web address, named by the resource's noun. */
export function waitLinks(wait: RouteWait, kinds: Kinds | undefined): WaitLink[] {
  const out: WaitLink[] = []
  const add = (href: string, event: string | undefined) => {
    if (!isURL(href) || out.some((l) => l.href === href)) return
    out.push({ href, text: `Open ${event ? eventNoun(kinds, event) : 'link'}` })
  }
  for (const c of wait.conditions ?? []) for (const on of c.on) add(on, c.event)
  for (const l of wait.links ?? []) add(l, wait.events[0])
  return out
}

/** The events it waits for, one each: the connector's description first, the internal name after. */
export function waitDetails(wait: RouteWait, kinds: Kinds | undefined): WaitDetail[] {
  const describe = (event: string) => {
    const iface = interfaceOf(kinds, event)
    return kinds?.interfaces.find((i) => i.name === iface)?.events.find((e) => e.event === event)?.description
  }
  if (wait.conditions?.length) {
    return wait.conditions.map((c) => ({ description: describe(c.event), event: c.event, on: c.on, if: c.if }))
  }
  return wait.events.map((event) => ({ description: describe(event), event }))
}

/** Home's line: the agent's sentence as it is, else "Waits for:" and the events. */
export function homeWaitText(wait: RouteWait | undefined): { text: string; markdown: boolean } {
  if (wait?.reason) return { text: wait.reason, markdown: true }
  return { text: `Waits for: ${(wait?.events ?? []).map(eventWords).join(', ')}`, markdown: false }
}
