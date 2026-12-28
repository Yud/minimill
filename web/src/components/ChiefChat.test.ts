import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import ChiefChat from './ChiefChat.vue'

vi.mock('../stream', () => ({ events: () => ({ onNotice: () => () => {} }) }))

const topic = 'workflow:wf_a'
type Message = { id: string; role: string; text: string }
let messages: Message[]
let sent: string[]

beforeEach(() => {
  Element.prototype.scrollTo = () => {} // jsdom has none
  messages = []
  sent = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === 'POST') {
        const { text } = JSON.parse(String(init.body)) as { text: string }
        sent.push(text)
        messages = [...messages, { id: `u${sent.length}`, role: 'user', text }, { id: `a${sent.length}`, role: 'assistant', text: 'Import kid.' }]
      }
      // The daemon answers with the project's id, however the link names it.
      return Response.json({ project: 'prj_a', topic, busy: false, messages })
    }),
  )
})
afterEach(() => vi.unstubAllGlobals())

async function chat(project: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:rest(.*)*', component: { template: '<div />' } }] })
  await router.push('/')
  const w = mount(ChiefChat, { props: { project, topic }, global: { plugins: [router] } })
  await flushPromises()
  return w
}

it.each(['prj_a', 'app'])('shows the answer when the link names the project %s', async (project) => {
  const w = await chat(project)
  await w.vm.say('Fix it.')
  await flushPromises()
  expect(sent).toEqual(['Fix it.'])
  expect(w.text()).toContain('Import kid.')
  expect(w.find('textarea').element.value).toBe('')
})

it("doesn't send the same message again once it's answered", async () => {
  const w = await chat('prj_a')
  await w.vm.say('Fix it.')
  await w.vm.say('Fix it.')
  expect(sent).toEqual(['Fix it.'])
  messages = [...messages, { id: 'e', role: 'error', text: 'Stopped.' }]
  await w.vm.say('Fix it.')
  expect(sent).toEqual(['Fix it.', 'Fix it.'])
})
