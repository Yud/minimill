// What pages last showed, kept while the app is open: coming back to a
// page shows it at once, while the page loads it again. Without this,
// every visit starts empty and fills in a moment later.
import { ref, toRaw, watch, type Ref } from 'vue'

const store = new Map<string, unknown>()

/** Forgets everything kept, for tests. */
export function forgetKept() {
  store.clear()
}

/**
 * A ref that starts with the value it had on the last visit, else with
 * `initial`. `scope` says what the value is about, such as a project's id:
 * each has its own value, and a new scope switches to that one's.
 */
export function useKept<T>(name: string, initial: T, scope: () => string = () => ''): Ref<T> {
  const key = () => JSON.stringify([name, scope()])
  const read = () => (store.has(key()) ? store.get(key()) : initial) as T
  const value = ref(read()) as Ref<T>
  watch(scope, () => (value.value = read()), { flush: 'sync' })
  watch(value, (v) => store.set(key(), toRaw(v)), { flush: 'sync' })
  return value
}
