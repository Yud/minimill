import { describe, expect, it } from 'vitest'
import { initialTheme } from './theme'

describe('theme', () => {
  it('starts with the theme you chose', () => {
    expect(initialTheme('dark', false)).toBe('dark')
    expect(initialTheme('light', true)).toBe('light')
  })
  it("starts with the system's when you haven't chosen", () => {
    expect(initialTheme(null, true)).toBe('dark')
    expect(initialTheme(null, false)).toBe('light')
    expect(initialTheme('system', true)).toBe('dark')
  })
})
