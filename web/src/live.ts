// Live pages: load a snapshot, and load again when something relevant
// happens, from the event stream all tabs share (stream.ts).
import { onMounted, onUnmounted, ref } from 'vue'
import { events } from './stream'

export interface LiveOptions {
  /** Only events of this run. */
  run?: string
  /** Wait this long after an event before loading, so a burst loads once. */
  debounceMs?: number
}

/**
 * useLive calls load on mount and again after relevant events. `error`
 * holds the last load error.
 */
export function useLive(load: () => Promise<number>, opts: LiveOptions = {}) {
  const error = ref<string>()
  let timer: ReturnType<typeof setTimeout> | undefined
  let unsubscribe: (() => void) | undefined
  let unnotice: (() => void) | undefined

  async function reload(): Promise<void> {
    try {
      await load()
      error.value = undefined
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
    }
  }

  function schedule() {
    clearTimeout(timer)
    timer = setTimeout(reload, opts.debounceMs ?? 250)
  }

  onMounted(() => {
    // Listen before loading: an event while the snapshot loads loads
    // again, so nothing is missed.
    unsubscribe = events().subscribe((e) => {
      if (!opts.run || e.run === opts.run) schedule()
    })
    // The stream reopened: whatever it missed while closed, load it now.
    unnotice = events().onNotice((n) => {
      if (n.type === 'reconnect') schedule()
    })
    void reload()
  })
  onUnmounted(() => {
    clearTimeout(timer)
    unsubscribe?.()
    unnotice?.()
  })

  return { error, reload }
}
