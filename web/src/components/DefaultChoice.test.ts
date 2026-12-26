import { mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { expect, it } from 'vitest'
import { h, nextTick, ref } from 'vue'
import DefaultChoice from './DefaultChoice.vue'

function open() {
  const mode = ref<'default' | 'custom'>('default')
  const w = mount(
    {
      render: () =>
        h(TooltipProvider, () =>
          h(
            DefaultChoice,
            { modelValue: mode.value, 'onUpdate:modelValue': (m: string) => (mode.value = m as 'default' | 'custom'), label: 'Limit', customLabel: 'Set limit', defaultValue: 2 },
            { default: () => h('input'), fields: () => h('p', 'more') },
          ),
        ),
    },
    { attachTo: document.body },
  )
  return { w, mode }
}

it('offers keeping forever as a third choice', async () => {
  const mode = ref<'default' | 'custom' | 'forever'>('default')
  const w = mount(
    {
      render: () =>
        h(TooltipProvider, () =>
          h(DefaultChoice, { modelValue: mode.value, 'onUpdate:modelValue': (m: string) => (mode.value = m as typeof mode.value), label: 'Keep', customLabel: 'Use custom', foreverLabel: 'Keep forever' }),
        ),
    },
    { attachTo: document.body },
  )
  const radios = w.findAll('[role=radio]')
  expect(radios).toHaveLength(3)
  await radios[2]!.trigger('click')
  await nextTick()
  expect(mode.value).toBe('forever')
  w.unmount()
})

it('shows the default, and the field without choosing it', () => {
  const { w, mode } = open()
  expect(w.text()).toContain('Use default: 2')
  expect(w.find('input').exists()).toBe(true)
  expect(w.text()).not.toContain('more')
  expect(mode.value).toBe('default')
  w.unmount()
})

it('chooses your own when you pick it or type in its field', async () => {
  const { w, mode } = open()
  await w.findAll('[role=radio]')[1]!.trigger('click')
  await nextTick()
  expect(mode.value).toBe('custom')
  expect(document.activeElement).toBe(w.find('input').element)
  expect(w.text()).toContain('more')
  mode.value = 'default'
  await nextTick()
  await w.find('input').setValue('3')
  expect(mode.value).toBe('custom')
  w.unmount()
})
