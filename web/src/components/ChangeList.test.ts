import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import type { Change } from '../api'
import ChangeList from './ChangeList.vue'

const change = (name: string, broken = false): Change => ({
  kind: 'agent', name, origin: 'project', path: `/w/${name}.md`, state: 'modified', current: name,
  problems: broken ? [{ Message: 'unknown runtime' }] : undefined,
})
const button = (...changes: Change[]) => mount(ChangeList, { props: { project: 'app', changes } }).find('.all button')

it('offers to accept all only when there is more than one to accept', () => {
  expect(button(change('a')).exists()).toBe(false)
  expect(button(change('a'), change('b', true)).exists()).toBe(false)
  expect(button(change('a'), change('b')).text()).toBe('Accept all 2')
  expect(button(change('a'), change('b'), change('c', true)).text()).toBe('Accept 2, skip 1 with problems')
})
