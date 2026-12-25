import { describe, expect, it } from 'vitest'
import { varText, varValue } from './vars'

describe('vars on the start form', () => {
  it('shows text without JSON quotes', () => {
    expect(varText('')).toBe('')
    expect(varText('asana')).toBe('asana')
    expect(varText(3)).toBe('3')
    expect(varText(false)).toBe('false')
    expect(varText({ a: 1 })).toBe('{"a":1}')
  })
  it("reads what you typed as the default's kind", () => {
    expect(varValue('asana', '')).toBe('asana')
    expect(varValue('42', '')).toBe('42') // a string var stays a string
    expect(varValue('5', 3)).toBe(5)
    expect(varValue('true', false)).toBe(true)
    expect(varValue('{"a":2}', { a: 1 })).toEqual({ a: 2 })
    expect(varValue('five', 3)).toBe('five') // the server says what's wrong
  })
})
