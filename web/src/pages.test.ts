import { describe, expect, it } from 'vitest'
import { pageFrom, pageOf, pageSize } from './pages'

describe('pageOf', () => {
  const items = Array.from({ length: pageSize * 2 + 3 }, (_, i) => i)
  it('slices a page', () => {
    expect(pageOf(items, 2)).toEqual({ page: 2, items: items.slice(pageSize, pageSize * 2) })
    expect(pageOf(items, 3).items).toEqual(items.slice(pageSize * 2))
  })
  it('shows the last page for one past the end, and page 1 of nothing', () => {
    expect(pageOf(items, 9).page).toBe(3)
    expect(pageOf([], 4)).toEqual({ page: 1, items: [] })
  })
})

it('pageFrom reads a page number, and page 1 from anything else', () => {
  expect(pageFrom('3')).toBe(3)
  expect([undefined, '', '0', '-1', '1.5', 'x'].map(pageFrom)).toEqual([1, 1, 1, 1, 1, 1])
})
