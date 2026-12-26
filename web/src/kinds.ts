// The connectors Minimill has, and the interfaces they implement, as their
// manifests describe them. Every connector's label,
// settings fields and nouns come from here: the GUI names no vendor.
import { ref, type Ref } from 'vue'
import { api, type ConnectorKind, type Kinds, type Step } from './api'

const state = ref<Kinds>()
let loading: Promise<Kinds> | undefined

/** The kinds, loaded once and shared; undefined until they arrive. */
export function useKinds(): Ref<Kinds | undefined> {
  void loadKinds().catch(() => {})
  return state
}

/** The kinds, once loaded. A failed load is tried again next time. */
export function loadKinds(): Promise<Kinds> {
  if (!loading) {
    loading = api.connectorKinds().then(
      (r) => (state.value = r.data),
      (e) => {
        loading = undefined
        throw e
      },
    )
  }
  return loading
}

const empty: Kinds = { connectors: [], interfaces: [] }

export function kindOf(kinds: Kinds | undefined, name: string): ConnectorKind | undefined {
  return (kinds ?? empty).connectors.find((k) => k.name === name)
}

/** Whether a connector reports events. One with none has no triggers and no polling. */
export function hasEvents(kind: ConnectorKind | undefined): boolean {
  return Object.keys(kind?.events ?? {}).length > 0
}

/** What agents can do with a connector, in words: its reads and actions. */
export function abilityWords(kind: ConnectorKind | undefined): string {
  const parts = [
    kind?.reads?.length ? `reads ${kind.reads.join(', ')}` : '',
    kind?.actions?.length ? `actions ${kind.actions.join(', ')}` : '',
  ].filter(Boolean)
  return parts.join(' · ') || 'nothing yet'
}

/** A connector's name as people write it: its manifest's label. */
export function connectorLabel(kinds: Kinds | undefined, name: string): string {
  return kindOf(kinds, name)?.label ?? name
}

/** The interface an event or operation names (tracker.ticket.assigned → tracker), or undefined for a connector's own. */
export function interfaceOf(kinds: Kinds | undefined, name: string): string | undefined {
  const first = name.split('.')[0] ?? ''
  return (kinds ?? empty).interfaces.some((i) => i.name === first) ? first : undefined
}

/**
 * Who reports a trigger's event, in words: the connector's label for its
 * own event, "any tracker" for an interface's.
 */
export function eventSource(kinds: Kinds | undefined, event: string): string {
  const iface = interfaceOf(kinds, event)
  if (iface) return `any ${((kinds ?? empty).interfaces.find((i) => i.name === iface)?.label ?? iface).toLowerCase()}`
  return connectorLabel(kinds, event.split('.')[0] ?? '')
}

/**
 * What an event's item is called: the interface's noun (ticket, PR) for an
 * interface event, the connector's for its own (task, issue). 'event' for
 * one about no item of its own, such as a branch's update. 'ticket' when
 * nothing says.
 */
export function eventNoun(kinds: Kinds | undefined, event: string): string {
  const k = kinds ?? empty
  const iface = interfaceOf(k, event)
  const defs = k.connectors.flatMap((c) => Object.entries(c.events ?? {}).filter(([name, e]) => name === event || e.interface === event).map(([, e]) => e))
  if (defs.length && defs.every((e) => e.no_key)) return 'event'
  if (iface) return k.interfaces.find((i) => i.name === iface)?.noun || 'ticket'
  const kind = kindOf(k, event.split('.')[0] ?? '')
  const res = kind?.events[event]?.resource
  const own = res && kind?.nouns[res]?.noun
  if (own) return own
  // It names no resource, such as a PR opened in the repo: the interface's word.
  const of = kind?.events[event]?.interface
  return of ? eventNoun(k, of) : 'ticket'
}

/** What a connector's items are called, when it has one kind: Asana's tasks. */
export function connectorNoun(kinds: Kinds | undefined, name: string): string {
  const nouns = Object.values(kindOf(kinds, name)?.nouns ?? {})
  return nouns.length === 1 ? nouns[0]!.noun : 'ticket'
}

/** The connectors that implement an interface. */
export function implementers(kinds: Kinds | undefined, iface: string): ConnectorKind[] {
  return (kinds ?? empty).connectors.filter((k) => k.implements.includes(iface))
}

/**
 * The ticket's summary, once a step has read the ticket: the first step
 * that called tracker.ticket.get, or the connector operation implementing
 * it.
 */
export function ticketSummary(steps: Step[], kinds: Kinds | undefined): string | undefined {
  const op = 'tracker.ticket.get'
  const reads = new Set((kinds ?? empty).connectors.filter((k) => k.operations[op]).map((k) => `${k.name}.${k.operations[op]}`))
  for (const s of steps) {
    if (s.status === 'superseded' || !(s.action === op || (s.served_by && reads.has(s.served_by)))) continue
    const o = s.output as Record<string, unknown> | undefined
    if (o && typeof o.summary === 'string') return o.summary
  }
  return undefined
}

/** What served an action step, in words: "Jira: issue.get". Empty when it called the connector by name. */
export function servedWords(kinds: Kinds | undefined, step: Step): string {
  if (!step.served_by || !step.action || !interfaceOf(kinds, step.action)) return ''
  const [name, ...op] = step.served_by.split('.')
  return `${connectorLabel(kinds, name ?? '')}: ${op.join('.')}`
}
