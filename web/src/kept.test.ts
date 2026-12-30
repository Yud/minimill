import { mount } from '@vue/test-utils'
import { beforeEach, expect, it } from 'vitest'
import { ref, type Ref } from 'vue'
import { forgetKept, useKept } from './kept'

beforeEach(forgetKept)

/** A page's visit: its ref, and what leaving it does. */
function visit(scope: Ref<string>) {
  let value!: Ref<string[]>
  const w = mount({ setup: () => ((value = useKept<string[]>('list', [], () => scope.value)), () => null) })
  return { value, leave: () => w.unmount() }
}

it('starts with what the last visit had', () => {
  const first = visit(ref('a'))
  expect(first.value.value).toEqual([])
  first.value.value = ['one']
  first.leave()
  expect(visit(ref('a')).value.value).toEqual(['one'])
})

it('keeps a value for each scope, and follows a change of scope', () => {
  const scope = ref('a')
  const { value } = visit(scope)
  value.value = ['one']
  scope.value = 'b'
  expect(value.value).toEqual([])
  value.value = ['two']
  scope.value = 'a'
  expect(value.value).toEqual(['one'])
  expect(visit(ref('b')).value.value).toEqual(['two'])
})
