// One event stream for every open tab. Browsers allow only six
// connections to a host over plain HTTP, shared by all its tabs, and a
// stream holds one for as long as it's open: a stream per page and per tab
// used them all up, and then nothing else loaded. So one tab, the leader,
// chosen with a Web Lock, holds the stream, and passes events to the
// others over a BroadcastChannel. When it closes, its lock goes to another
// tab, which opens the stream from the last event it saw.
//
// The stream also carries notices: changes outside the runs' event log,
// such as a chief of staff conversation.
// They have no id, so one missed while reconnecting is gone: each time the
// stream (re)opens, listeners get a `reconnect` notice and reload.
//
// Two watchdogs keep it from going quiet for good:
// - The leader's stream: the server sends a ping on a quiet stream every
//   15 s. If the leader hears nothing for longer, it reopens the stream.
//   The browser also gives up on a stream by itself after an error status
//   (the dev server's proxy while the daemon restarts, say); then the
//   leader reopens it after a wait that grows.
// - The leader itself: it tells the other tabs it is alive every 15 s. If
//   a tab hears nothing from it for longer, the leader's tab has stopped
//   (frozen, say), and that tab takes the lock from it.
import type { RunEvent } from './api'

type Listener = (e: RunEvent) => void

/** Something outside the event log changed. */
export interface Notice {
  type: 'chief' | 'reconnect'
  project?: string
  /** Which of the project's chief conversations: empty for the project's own. */
  topic?: string
}

type NoticeListener = (n: Notice) => void

/** What an open stream passes on: each takes the message's data. */
export interface StreamHandlers {
  event: (data: string) => void
  /** A notice; a reconnect notice each time the stream (re)opens. */
  notice: (data: string) => void
  /** The server's heartbeat on a quiet stream. */
  ping: () => void
  /** The browser gave up on the stream. */
  closed: () => void
}

/** What the shared stream needs from the browser, so tests can fake it. */
export interface StreamDeps {
  /** Opens the stream; returns how to close it. */
  open: (url: string, on: StreamHandlers) => () => void
  /** Calls fn after ms; returns how to cancel it. setTimeout, or a fake in tests. */
  wait?: (ms: number, fn: () => void) => () => void
  channel?: { post: (m: unknown) => void; listen: (on: (m: unknown) => void) => void }
  /**
   * Asks for the lock: lead is called once this tab holds it; lost if it
   * is taken from this tab. steal takes it from the tab holding it.
   * Returns how to give it up, or stop waiting for it.
   */
  lock?: (lead: () => void, lost: () => void, steal: boolean) => () => void
}

export class SharedStream {
  private listeners = new Set<Listener>()
  private noticeListeners = new Set<NoticeListener>()
  private lastId = 0
  private started = false
  /** How long to wait before reopening a closed stream; doubles each time, up to 30 s. */
  private retryMs = retryFirstMs
  private leading = false
  /** Counts lock requests, so callbacks of one given up do nothing. */
  private request = 0
  private unlock?: () => void
  private closeSource?: () => void
  // Each cancels a pending timer.
  /** As a follower: steal the lock. As the leader: say it's alive. */
  private stopLeaderTimer = () => {}
  /** As the leader: reopen the stream, now or after a wait. */
  private stopStreamTimer = () => {}

  constructor(private deps: StreamDeps) {}

  /** Calls listener with every event from now on; returns how to stop. */
  subscribe(listener: Listener): () => void {
    this.listeners.add(listener)
    this.start()
    return () => this.listeners.delete(listener)
  }

  /** Calls listener with every notice from now on; returns how to stop. */
  onNotice(listener: NoticeListener): () => void {
    this.noticeListeners.add(listener)
    this.start()
    return () => this.noticeListeners.delete(listener)
  }

  private deliverNotice(n: Notice) {
    for (const l of this.noticeListeners) l(n)
  }

  private deliver(e: RunEvent) {
    // Ids only grow: one seen already came twice (a reconnect, a new leader).
    if (e.id <= this.lastId) return
    this.lastId = e.id
    for (const l of this.listeners) l(e)
  }

  private start() {
    if (this.started) return
    this.started = true
    const { channel, lock } = this.deps
    if (!lock || !channel) {
      // No locks or channels: a stream of its own.
      this.leading = true
      this.open()
      return
    }
    // Notices travel wrapped, events as they are; alive says the leader is.
    channel.listen((m) => {
      if (this.leading) return // another tab thinks it leads: it lost the lock to this one
      this.watchLeader()
      if ((m as { alive?: boolean }).alive) return
      const n = (m as { notice?: Notice }).notice
      if (n) this.deliverNotice(n)
      else this.deliver(m as RunEvent)
    })
    this.ask(false)
  }

  private wait(ms: number, fn: () => void): () => void {
    return (this.deps.wait ?? browserWait)(ms, fn)
  }

  /** Asks for the lock, stealing it when the leader has gone quiet. */
  private ask(steal: boolean) {
    this.unlock?.()
    const request = ++this.request
    this.unlock = this.deps.lock!(
      () => request === this.request && this.lead(),
      () => request === this.request && this.lose(),
      steal,
    )
    this.watchLeader()
  }

  /** As a follower: take the lock if the leader says nothing for too long. */
  private watchLeader() {
    if (this.leading) return // the lock may come at once, inside ask
    this.stopLeaderTimer()
    this.stopLeaderTimer = this.wait(leaderQuietMs, () => this.ask(true))
  }

  private lead() {
    this.leading = true
    this.stopLeaderTimer()
    this.open()
    this.sayAlive()
  }

  /** The lock was taken from this tab: follow, and wait for it again. */
  private lose() {
    this.leading = false
    this.closeSource?.()
    this.closeSource = undefined
    this.stopStreamTimer()
    this.ask(false)
  }

  private sayAlive() {
    this.deps.channel?.post({ alive: true })
    this.stopLeaderTimer = this.wait(aliveMs, () => this.sayAlive())
  }

  private open() {
    const url = this.lastId ? `/api/events?after=${this.lastId}` : '/api/events'
    const channel = this.deps.channel
    this.closeSource = this.deps.open(url, {
      event: (data) => {
        this.heard()
        const e = JSON.parse(data) as RunEvent
        this.deliver(e)
        channel?.post(e)
      },
      notice: (data) => {
        this.heard()
        const n = JSON.parse(data) as Notice
        if (n.type === 'reconnect') this.retryMs = retryFirstMs
        this.deliverNotice(n)
        channel?.post({ notice: n })
      },
      ping: () => this.heard(),
      closed: () => {
        this.closeSource = undefined
        this.stopStreamTimer()
        this.stopStreamTimer = this.wait(this.retryMs, () => this.open())
        this.retryMs = Math.min(this.retryMs * 2, retryMaxMs)
      },
    })
    this.heard()
  }

  /** As the leader: reopen the stream if the server says nothing for too long. */
  private heard() {
    this.stopStreamTimer()
    this.stopStreamTimer = this.wait(streamQuietMs, () => {
      this.closeSource?.()
      this.closeSource = undefined
      this.open()
    })
  }
}

const retryFirstMs = 1000
const retryMaxMs = 30_000
/** The server pings a quiet stream every 15 s: three missed, it's gone. */
const streamQuietMs = 45_000
/** How often the leader tells the other tabs it's alive. */
const aliveMs = 15_000
/**
 * How long the other tabs wait to hear from the leader before taking the
 * lock. Browsers run a hidden tab's timers as rarely as once a minute, so
 * a leader in a hidden tab can be a minute late.
 */
const leaderQuietMs = 90_000

// The lock and channel's name. Change it whenever this file changes how
// tabs share the stream: a tab still open with an older build would
// otherwise hold the lock and keep the new tabs from the stream.
const streamName = 'minimill-events-3'

function browserWait(ms: number, fn: () => void) {
  const t = setTimeout(fn, ms)
  return () => clearTimeout(t)
}

function browserDeps(): StreamDeps {
  const bc = typeof BroadcastChannel === 'undefined' ? undefined : new BroadcastChannel(streamName)
  const channel: StreamDeps['channel'] = bc && {
    post: (m) => bc.postMessage(m),
    listen: (on) => (bc.onmessage = (m) => on(m.data)),
  }
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  return {
    // EventSource reconnects by itself after a network error, resuming
    // with Last-Event-ID.
    open: (url, on) => {
      const source = new EventSource(url)
      source.onmessage = (m) => on.event(m.data)
      source.addEventListener('notice', (m) => on.notice((m as MessageEvent<string>).data))
      source.addEventListener('ping', () => on.ping())
      source.onopen = () => on.notice('{"type":"reconnect"}')
      // While CONNECTING the browser retries by itself; CLOSED is final.
      source.onerror = () => {
        if (source.readyState === EventSource.CLOSED) on.closed()
      }
      return () => source.close()
    },
    channel,
    lock: locks
      ? (lead, lost, steal) => {
          // The lock is held until held settles: until it's given up, or
          // the tab closes.
          let release = () => {}
          const held = new Promise<void>((r) => (release = r))
          const stop = new AbortController()
          // A steal can't be stopped while waiting: it doesn't wait.
          const options: LockOptions = steal ? { steal: true } : { signal: stop.signal }
          locks
            .request(streamName, options, () => {
              lead()
              return held
            })
            // Rejected: taken by another tab, or given up while waiting
            // (then lost does nothing).
            .catch(() => lost())
          return () => {
            stop.abort()
            release()
          }
        }
      : undefined,
  }
}

let shared: SharedStream | undefined

/** The app's shared stream of every run's events. */
export function events(): SharedStream {
  shared ??= new SharedStream(browserDeps())
  return shared
}

// When this file changes in development, Vite would load it again beside
// the old copy, which keeps the lock: the new one would wait for it
// forever. Reload the page instead.
if (import.meta.hot) import.meta.hot.accept(() => location.reload())
