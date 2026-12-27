import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { checkLogin, forgetLogin, lastLogin } from './loginCheck'

const answers = (r: object, status = 200) => vi.stubGlobal('fetch', vi.fn(async () => Response.json(r, { status })))

beforeEach(() => localStorage.clear())
afterEach(() => vi.unstubAllGlobals())

it('remembers a login that worked, for that project and connector only', async () => {
  answers({ ok: true, account: 'you' })
  expect((await checkLogin('prj_1', 'vault')).ok).toBe(true)
  expect(lastLogin('prj_1', 'vault')).toEqual({ ok: true })
  expect(lastLogin('prj_2', 'vault')).toBeUndefined()
  expect(lastLogin('prj_1', 'board')).toBeUndefined()
})

it('forgets it when a check fails or the settings change', async () => {
  answers({ ok: true })
  await checkLogin('prj_1', 'vault')
  await checkLogin('prj_1', 'board')
  forgetLogin('prj_1', 'board')
  expect(lastLogin('prj_1', 'board')).toBeUndefined()
  answers({ error: 'down' }, 500)
  expect((await checkLogin('prj_1', 'vault')).ok).toBe(false)
  expect(lastLogin('prj_1', 'vault')).toBeUndefined()
})

it('reads a broken memory as none', () => {
  localStorage.setItem('minimill.logins.ok', '{oops')
  expect(lastLogin('prj_1', 'vault')).toBeUndefined()
})

it('shares a running check, but not one from before the settings changed', async () => {
  answers({ ok: true })
  const first = checkLogin('prj_1', 'vault')
  expect(checkLogin('prj_1', 'vault')).toBe(first)
  forgetLogin('prj_1', 'vault')
  await first
  expect(lastLogin('prj_1', 'vault')).toBeUndefined()
  await checkLogin('prj_1', 'vault')
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(lastLogin('prj_1', 'vault')).toEqual({ ok: true })
})
