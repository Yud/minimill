// Long lists, a page at a time (components/Pager.vue).
export const pageSize = 25

/**
 * One page of a list's items. A page past the end (the list got shorter:
 * a delete, or files removed on disk) shows the last page.
 */
export function pageOf<T>(items: T[], page: number): { page: number; items: T[] } {
  const last = Math.max(1, Math.ceil(items.length / pageSize))
  const p = Math.min(Math.max(1, page), last)
  return { page: p, items: items.slice((p - 1) * pageSize, p * pageSize) }
}

/** The page a link's `page` names, from 1. */
export function pageFrom(value: unknown): number {
  const n = Number(value)
  return Number.isInteger(n) && n >= 1 ? n : 1
}
