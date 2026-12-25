// An attempt's file (transcript or output log): polled for new lines while
// the step runs, read once when it has ended. Polling, not a stream: a
// stream holds one of the six connections the browser allows to the
// daemon for as long as it's open (see stream.ts).
import { onUnmounted, ref, watch, type Ref } from 'vue'
import { api, type AttemptFile } from './api'

const pollMs = 1000

export function useAttemptFile(run: string, step: number, attempt: number, file: AttemptFile, live: Ref<boolean>) {
  const lines = ref<string[]>([])
  const error = ref<string>()
  let timer: ReturnType<typeof setTimeout> | undefined
  let offset = 0
  // Bumped on every change of mode, so a late answer is dropped.
  let generation = 0

  function stop() {
    clearTimeout(timer)
    generation++
  }

  async function readAll() {
    stop()
    const gen = generation
    try {
      const text = await api.file(run, step, attempt, file)
      if (gen !== generation) return
      lines.value = text.split('\n').filter((l) => l.length > 0)
      error.value = undefined
    } catch (e) {
      if (gen === generation) error.value = e instanceof Error ? e.message : String(e)
    }
  }

  function follow() {
    stop()
    const gen = generation
    lines.value = []
    offset = 0
    const poll = async () => {
      try {
        const r = await api.fileFrom(run, step, attempt, file, offset)
        if (gen !== generation) return
        offset = r.next
        if (r.text) lines.value.push(...r.text.split('\n').filter((l) => l.length > 0))
        error.value = undefined
      } catch (e) {
        if (gen !== generation) return
        error.value = e instanceof Error ? e.message : String(e)
      }
      timer = setTimeout(poll, pollMs)
    }
    void poll()
  }

  // When the step ends, read the whole file once.
  watch(live, (now) => (now ? follow() : readAll()), { immediate: true })
  onUnmounted(stop)

  return { lines, error }
}
