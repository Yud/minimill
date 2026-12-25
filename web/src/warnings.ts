// Warnings you chose to hide. They are remembered per scope (a project's
// workflow, say) together with their text, so a new or changed warning
// shows again.
import type { Problem } from './api'

const key = 'minimill.warnings.hidden'

type Store = Pick<Storage, 'getItem' | 'setItem'>

/** The text of the warnings, one string, in a stable order. */
export function signature(warnings: Problem[]): string {
  return warnings
    .map((p) => `${p.Field ?? ''}: ${p.Message}`)
    .sort()
    .join('\n')
}

function read(store: Store): Record<string, string> {
  try {
    const v = JSON.parse(store.getItem(key) ?? '{}')
    return v && typeof v === 'object' ? v : {}
  } catch {
    return {}
  }
}

/** Whether you hid exactly these warnings in this scope. */
export function isHidden(scope: string, warnings: Problem[], store: Store = localStorage): boolean {
  return warnings.length > 0 && read(store)[scope] === signature(warnings)
}

/** Hides these warnings in this scope until they change. */
export function hide(scope: string, warnings: Problem[], store: Store = localStorage) {
  const all = read(store)
  all[scope] = signature(warnings)
  store.setItem(key, JSON.stringify(all))
}
