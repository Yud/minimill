import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { InboxItem } from '../api'
import QuestionBox from './QuestionBox.vue'

let sent: { url: string; body: unknown }[]
beforeEach(() => {
  sent = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      if (!init?.method || init.method === 'GET') {
        return Response.json({ from: 'abc', patch: 'diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n' })
      }
      sent.push({ url, body: JSON.parse(String(init.body)) })
      return new Response(null, { status: 204 })
    }),
  )
})
afterEach(() => {
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

const agentItem: InboxItem = {
  id: 7,
  run: 'r1',
  kind: 'question',
  title: 'Docker?',
  status: 'open',
  body: {
    agent: true,
    question: 'Integration tests need Docker. Skip them, or wait?',
    choices: ['Skip integration tests', 'Wait'],
    handoff: { goal: 'fix tests', done: 'unit tests pass' },
  },
}

// A choice's button reads "<n> <label>"; others just their text.
const button = (w: ReturnType<typeof mount>, text: string) => {
  const b = w.findAll('button').find((x) => x.text() === text || x.find('.label').exists() && x.find('.label').text() === text)
  if (!b) throw new Error(`no button ${text}: ${w.findAll('button').map((x) => x.text())}`)
  return b
}
const flush = () => new Promise((r) => setTimeout(r))

// The confirmation dialogs render into <body>.
const dialog = () => document.body.querySelector('[role=alertdialog]') as HTMLElement | null
const dialogButton = (text: string) => {
  const b = [...(dialog()?.querySelectorAll('button') ?? [])].find((x) => x.textContent?.trim() === text)
  if (!b) throw new Error(`no dialog button ${text}`)
  return b
}

describe('QuestionBox', () => {
  it("sends one of the agent's choices", async () => {
    const w = mount(QuestionBox, { props: { item: agentItem } })
    await button(w, 'Wait').trigger('click')
    await flush()
    expect(sent).toEqual([{ url: '/api/inbox/7/answer', body: { choice: 'Wait' } }])
    expect(w.emitted('done')).toHaveLength(1)
  })

  it('sends a free-text answer with no choice', async () => {
    const w = mount(QuestionBox, { props: { item: agentItem } })
    await w.find('textarea').setValue('Docker is up now')
    await button(w, 'Send answer').trigger('click')
    await flush()
    expect(sent[0]!.body).toEqual({ choice: '', text: 'Docker is up now' })
  })

  it('asks before skipping, and says what skipping does', async () => {
    const w = mount(QuestionBox, { props: { item: agentItem }, attachTo: document.body })
    await button(w, 'Skip step…').trigger('click')
    await flush()
    expect(sent).toEqual([])
    expect(dialog()?.textContent).toContain('Its changes so far are kept and committed')
    expect(dialog()?.textContent).toContain('the repeat stops too')
    const reason = dialog()!.querySelector('textarea')!
    reason.value = 'CI runs them'
    reason.dispatchEvent(new Event('input'))
    dialogButton('Skip step').click()
    await flush()
    await flush()
    expect(sent[0]!.body).toEqual({ choice: 'skip', text: 'CI runs them' })
    expect(w.emitted('done')).toHaveLength(1)
    w.unmount()
  })

  it('can back out of aborting', async () => {
    const w = mount(QuestionBox, { props: { item: agentItem }, attachTo: document.body })
    await button(w, 'Abort run…').trigger('click')
    await flush()
    expect(dialog()?.textContent).toContain('The run ends now, as aborted')
    dialogButton('Keep waiting').click()
    await flush()
    await flush()
    expect(sent).toEqual([])
    expect(dialog()).toBeNull()
    w.unmount()
  })

  it('keeps the dialog open and shows why when the server refuses', async () => {
    vi.stubGlobal('fetch', async () => Response.json({ error: 'the run has ended' }, { status: 409 }))
    const w = mount(QuestionBox, { props: { item: agentItem }, attachTo: document.body })
    await button(w, 'Abort run…').trigger('click')
    await flush()
    dialogButton('Abort run').click()
    await flush()
    await flush()
    expect(dialog()?.textContent).toContain('the run has ended')
    expect(w.emitted('done')).toBeUndefined()
    w.unmount()
  })

  it('offers a decision its choices, with no free-text answer or skip', async () => {
    const decision: InboxItem = {
      id: 8,
      run: 'r1',
      kind: 'decision',
      title: 'Push?',
      status: 'open',
      body: { message: 'Push and open the PR?', choices: ['approve', 'reject'], show: ['diff', '6 files changed'] },
    }
    const w = mount(QuestionBox, { props: { item: decision } })
    expect(w.text()).toContain('6 files changed')
    expect(w.findAll('button').map((b) => b.text())).not.toContain('Send answer')
    expect(w.findAll('button').map((b) => b.text())).not.toContain('Skip step…')
    await w.find('input.comment').setValue('looks right')
    await button(w, 'approve').trigger('click')
    await flush()
    expect(sent[0]!.body).toEqual({ choice: 'approve', text: 'looks right' })
  })

  it("numbers the choices, and picks one with its key", async () => {
    const w = mount(QuestionBox, { props: { item: agentItem }, attachTo: document.body })
    expect(w.findAll('.choice .num').map((n) => n.text())).toEqual(['1', '2'])
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '2' }))
    await flush()
    expect(sent).toEqual([{ url: '/api/inbox/7/answer', body: { choice: 'Wait' } }])
    w.unmount()
  })

  it("doesn't take a key while you type", async () => {
    const w = mount(QuestionBox, { props: { item: agentItem }, attachTo: document.body })
    const area = w.find('textarea').element
    area.dispatchEvent(new KeyboardEvent('keydown', { key: '1', bubbles: true }))
    await flush()
    expect(sent).toEqual([])
    w.unmount()
  })

  it('shows the run\'s diff when the question asks to', async () => {
    const approve: InboxItem = {
      id: 9,
      run: 'r1',
      kind: 'decision',
      title: 'Push?',
      status: 'open',
      body: { message: 'Ready to push and open a draft PR.', choices: ['approve', 'reject'], show: ['diff', 'Added `--json`.'] },
    }
    const w = mount(QuestionBox, { props: { item: approve } })
    await flush()
    await flush()
    expect(w.text()).toContain("The run's changes so far")
    expect(w.html()).toContain('x.go')
    expect(w.find('.show code').text()).toBe('--json')
  })

  it('shows the error when the answer is refused', async () => {
    vi.stubGlobal('fetch', async () => Response.json({ error: 'already answered' }, { status: 409 }))
    const w = mount(QuestionBox, { props: { item: agentItem } })
    await button(w, 'Wait').trigger('click')
    await flush()
    expect(w.text()).toContain('already answered')
    expect(w.emitted('done')).toBeUndefined()
  })
})
