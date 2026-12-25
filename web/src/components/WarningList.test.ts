import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it } from 'vitest'
import type { Problem } from '../api'
import { hide, isHidden } from '../warnings'
import WarningList from './WarningList.vue'

const warnings: Problem[] = [
  { Message: "no case handles review ending with closed, and there's no else: the branch then does nothing", Warning: true },
  { Message: "no case handles follow ending with merged, and there's no else: the branch then does nothing", Warning: true },
]

beforeEach(() => localStorage.clear())

describe('hidden warnings', () => {
  it('stay hidden until they change', () => {
    expect(isHidden('app/w', warnings)).toBe(false)
    hide('app/w', warnings)
    expect(isHidden('app/w', [...warnings].reverse())).toBe(true)
    expect(isHidden('app/other', warnings)).toBe(false)
    expect(isHidden('app/w', warnings.slice(1))).toBe(false)
  })
})

describe('WarningList', () => {
  it('folds the warnings under a count, and hides them', async () => {
    const w = mount(WarningList, { props: { scope: 'app/w', warnings } })
    expect(w.find('.trigger').text()).toContain('2 warnings')
    expect(w.text()).not.toContain('no case handles follow')
    await w.find('.trigger').trigger('click')
    expect(w.text()).toContain('warning: no case handles follow ending with merged')
    await w.find('button.hide').trigger('click')
    expect(w.find('.warnings').exists()).toBe(false)
    expect(mount(WarningList, { props: { scope: 'app/w', warnings } }).find('.warnings').exists()).toBe(false)
  })

  it('shows nothing without warnings', () => {
    expect(mount(WarningList, { props: { scope: 'app/w', warnings: [] } }).html()).not.toContain('warning')
  })
})
