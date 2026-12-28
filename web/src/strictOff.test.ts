import { describe, expect, it } from 'vitest'
import { runsStrict, strictDisabled, withStrict } from './strictOff'

describe('strict switch of a workflow', () => {
  it('is on by default when the project is strict', () => {
    expect(runsStrict({ strict: true }, 'wf_a')).toBe(true)
    expect(runsStrict({}, 'wf_a')).toBe(false)
  })

  it('lists only workflows switched off, and keeps them when the project switches strict off and on', () => {
    const off = withStrict({ strict: true }, 'wf_a', false)
    expect(off.strict_off).toEqual(['wf_a'])
    expect(runsStrict(off, 'wf_a')).toBe(false)
    expect(runsStrict(off, 'wf_b')).toBe(true)
    expect(withStrict(off, 'wf_a', false).strict_off).toEqual(['wf_a'])
    expect(withStrict(off, 'wf_a', true).strict_off).toBeUndefined()
    const again = { ...off, strict: true }
    expect(runsStrict(again, 'wf_a')).toBe(false)
  })
})

it('only allows turning strict mode off when unavailable', () => {
  const reason = 'Not available on Linux yet.'
  expect(strictDisabled(false, reason)).toBe(true)
  expect(strictDisabled(true, reason)).toBe(false)
  expect(strictDisabled(false)).toBe(false)
  expect(strictDisabled(true)).toBe(false)
})
