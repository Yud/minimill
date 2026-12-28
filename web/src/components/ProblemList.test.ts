import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import ProblemList from './ProblemList.vue'

it('folds several problems under a count', async () => {
  const w = mount(ProblemList, { props: { problems: ['no agent dev', 'no workflow kid'] } })
  expect(w.text()).toBe('2 problems')
  await w.find('button').trigger('click')
  expect(w.findAll('li').map((li) => li.text())).toEqual(['no agent dev', 'no workflow kid'])
})

it('shows one problem as it is, and nothing without any', () => {
  expect(mount(ProblemList, { props: { problems: ['no agent dev'] } }).text()).toBe('no agent dev')
  expect(mount(ProblemList, { props: { problems: [] } }).text()).toBe('')
})
