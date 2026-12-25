import { describe, expect, it } from 'vitest'
import type { RunEvent } from './api'
import { SharedStream, type Notice, type StreamDeps, type StreamHandlers } from './stream'

// A fake clock: timers fire when the test moves time on.
function clock() {
  let now = 0
  let timers: { at: number; fn: () => void }[] = []
  return {
    wait: (ms: number, fn: () => void) => {
      const t = { at: now + ms, fn }
      timers.push(t)
      return () => (timers = timers.filter((x) => x !== t))
    },
    advance(ms: number) {
      const end = now + ms
      for (;;) {
        const due = timers.filter((t) => t.at <= end).sort((a, b) => a.at - b.at)[0]
        if (!due) break
        timers = timers.filter((t) => t !== due)
        now = due.at
        due.fn()
      }
      now = end
    },
  }
}

interface Opened {
  tab: number
  url: string
  on: StreamHandlers
  open: boolean
  push: (e: Partial<RunEvent>) => void
  notice: (n: Notice) => void
}

// Fakes for tabs: a broadcast bus (a message reaches every other tab) and
// one lock, handed to the next tab in line when its holder lets go.
function world() {
  const time = clock()
  const tabs: { on?: (m: unknown) => void; closed: boolean; frozen: boolean }[] = []
  type Request = { tab: number; lead: () => void; lost: () => void }
  let queue: Request[] = []
  const opened: Opened[] = []
  let holder: Request | undefined
  const grant = () => {
    while (!holder && queue.length) {
      const next = queue.shift()!
      if (tabs[next.tab]!.closed) continue
      holder = next
      next.lead()
    }
  }
  function tab() {
    const i = tabs.length
    const channel: NonNullable<StreamDeps['channel']> = {
      listen: (on) => (tabs[i]!.on = on),
      post: (m) => tabs.forEach((t, j) => j !== i && !t.closed && !t.frozen && t.on?.(m)),
    }
    tabs.push({ closed: false, frozen: false })
    const live = () => !tabs[i]!.closed && !tabs[i]!.frozen
    const s = new SharedStream({
      channel,
      // A frozen or closed tab's timers don't run.
      wait: (ms, fn) => time.wait(ms, () => live() && fn()),
      lock: (lead, lost, steal) => {
        const r: Request = { tab: i, lead, lost }
        if (steal) {
          const old = holder
          holder = r
          old?.lost()
          lead()
        } else {
          queue.push(r)
          grant()
        }
        return () => {
          queue = queue.filter((x) => x !== r)
          if (holder === r) {
            holder = undefined
            grant()
          }
        }
      },
      open: (url, on) => {
        const o: Opened = {
          tab: i,
          url,
          on,
          open: true,
          push: (e) => o.open && live() && on.event(JSON.stringify(e)),
          notice: (n) => o.open && live() && on.notice(JSON.stringify(n)),
        }
        opened.push(o)
        return () => (o.open = false)
      },
    })
    const seen: number[] = []
    const notices: Notice[] = []
    s.subscribe((e) => seen.push(e.id))
    s.onNotice((n) => notices.push(n))
    return {
      seen,
      notices,
      freeze: () => (tabs[i]!.frozen = true),
      unfreeze: () => (tabs[i]!.frozen = false),
      close: () => {
        tabs[i]!.closed = true
        if (holder?.tab === i) {
          holder = undefined
          grant()
        }
      },
    }
  }
  const streams = () => opened.filter((o) => o.open)
  return { tab, opened, streams, time }
}

describe('SharedStream', () => {
  it('opens one stream for all tabs and hands it over when its tab closes', () => {
    const w = world()
    const a = w.tab()
    const b = w.tab()
    const c = w.tab()
    expect(w.opened.map((o) => o.tab)).toEqual([0])
    w.opened[0]!.push({ id: 5, run: 'r1' })
    w.opened[0]!.push({ id: 6, run: 'r2' })
    expect([a.seen, b.seen, c.seen]).toEqual([
      [5, 6],
      [5, 6],
      [5, 6],
    ])

    // The leader closes: the next tab opens the stream after event 6.
    a.close()
    expect(w.opened.map((o) => [o.tab, o.url])).toEqual([
      [0, '/api/events'],
      [1, '/api/events?after=6'],
    ])
    w.opened[1]!.push({ id: 6, run: 'r2' }) // sent again: not delivered twice
    w.opened[1]!.push({ id: 7, run: 'r1' })
    expect([b.seen, c.seen]).toEqual([
      [5, 6, 7],
      [5, 6, 7],
    ])
  })

  it('passes notices to every tab', () => {
    const w = world()
    const a = w.tab()
    const b = w.tab()
    w.opened[0]!.notice({ type: 'chief', project: 'shop' })
    w.opened[0]!.push({ id: 1, run: 'r' })
    w.opened[0]!.notice({ type: 'chief', project: 'shop' }) // no ids: not deduplicated
    expect(a.notices).toEqual([
      { type: 'chief', project: 'shop' },
      { type: 'chief', project: 'shop' },
    ])
    expect(b.notices).toEqual(a.notices)
    expect(b.seen).toEqual([1])
  })

  it('opens a stream of its own without locks', () => {
    const opened: string[] = []
    const s = new SharedStream({
      open: (url, on) => {
        opened.push(url)
        on.event('{"id":1,"run":"r"}')
        return () => {}
      },
      wait: () => () => {},
    })
    const seen: number[] = []
    s.subscribe((e) => seen.push(e.id))
    s.subscribe(() => {})
    expect(opened).toEqual(['/api/events'])
    expect(seen).toEqual([1])
  })

  it('reopens a stream the browser gave up on, from the last event, waiting longer each time', () => {
    const w = world()
    const a = w.tab()
    w.opened[0]!.push({ id: 7, run: 'r' })

    // The daemon restarts behind the dev server: an error status closes it.
    w.opened[0]!.on.closed()
    w.time.advance(999)
    expect(w.opened).toHaveLength(1)
    w.time.advance(1)
    expect(w.opened[1]!.url).toBe('/api/events?after=7')
    w.opened[1]!.on.closed() // still down
    w.time.advance(1999)
    expect(w.opened).toHaveLength(2)
    w.time.advance(1)
    expect(w.opened).toHaveLength(3)

    // Open again: pages hear it and reload; the next wait starts over.
    w.opened[2]!.notice({ type: 'reconnect' })
    w.opened[2]!.push({ id: 8, run: 'r' })
    expect(a.notices).toEqual([{ type: 'reconnect' }])
    expect(a.seen).toEqual([7, 8])
    w.opened[2]!.on.closed()
    w.time.advance(1000)
    expect(w.opened).toHaveLength(4)
  })

  it('reopens a stream that has gone quiet', () => {
    const w = world()
    const a = w.tab()
    w.tab()
    // Pings and events keep it open.
    for (let i = 0; i < 4; i++) {
      w.time.advance(15_000)
      w.opened[0]!.on.ping()
    }
    w.opened[0]!.push({ id: 3, run: 'r' })
    w.time.advance(44_999)
    expect(w.opened).toHaveLength(1)

    // Nothing for 45 s: closed and opened again, from the last event.
    w.time.advance(1)
    expect(w.opened.map((o) => [o.tab, o.url, o.open])).toEqual([
      [0, '/api/events', false],
      [0, '/api/events?after=3', true],
    ])
    w.opened[1]!.push({ id: 4, run: 'r' })
    expect(a.seen).toEqual([3, 4])
  })

  it('takes the lock from a leader that has stopped, which then follows', () => {
    const w = world()
    const a = w.tab()
    const b = w.tab()
    const c = w.tab()
    w.opened[0]!.push({ id: 2, run: 'r' })

    // A live leader says so: the others wait, however long it's quiet.
    w.time.advance(300_000)
    w.opened[0]!.on.ping()
    expect(w.streams().map((o) => o.tab)).toEqual([0])

    // Its tab freezes: within 90 s another tab takes the lock, opens the
    // stream from the last event, and passes events on to the rest. The
    // old leader hears it lost the lock and closes its stream.
    a.freeze()
    w.time.advance(90_000)
    expect(w.streams().map((o) => [o.tab, o.url])).toEqual([[1, '/api/events?after=2']])
    expect(w.opened.filter((o) => o.tab === 2)).toEqual([]) // only one took it
    w.streams()[0]!.push({ id: 3, run: 'r' })
    expect([b.seen, c.seen]).toEqual([
      [2, 3],
      [2, 3],
    ])

    // The old leader wakes and follows.
    a.unfreeze()
    w.streams()[0]!.push({ id: 4, run: 'r' })
    expect(a.seen).toEqual([2, 4])
    w.time.advance(600_000)
    expect(w.streams().map((o) => o.tab)).toEqual([1])
  })
})
