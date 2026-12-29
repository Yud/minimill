import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { api, type EventInfo, type Trigger } from '../api'
import { newTrigger } from '../triggers'
import TriggerDialog from './TriggerDialog.vue'

// Exercise the form's options and selection without opening a popup.
const selectStub = {
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: `<select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
    <option value=""></option>
    <option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option>
  </select>`,
}

function open(event: EventInfo, trigger: Trigger = newTrigger(event.type, event.resource, event.no_key)) {
  return mount({
    render: () => h(TooltipProvider, () => h(TriggerDialog, {
      connector: 'example',
      event,
      trigger: { ...trigger, project: 'app' },
      projects: [{ id: 'app', name: 'App' }],
      version: 'v1',
      open: true,
    })),
  }, {
    attachTo: document.body,
    global: { stubs: { DialogPortal: { template: '<div><slot /></div>' }, SelectBox: selectStub } },
  })
}

function workflows() {
  vi.spyOn(api, 'connectorKinds').mockResolvedValue({
    lastEvent: 0,
    data: {
      connectors: [],
      interfaces: [{ name: 'code_host', noun: 'PR', label: 'Code host', description: '', question: '', events: [] }],
    },
  })
  const source = { origin: 'project' as const, path: '/app' }
  return vi.spyOn(api, 'workflows').mockResolvedValue({
    lastEvent: 0,
    data: [
      { name: 'Zulu', source, startable: true },
      { name: 'child', source, startable: false },
      { name: 'Alpha', source, startable: true },
    ],
  })
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it.each([
  { label: 'a ticket', event: { type: 'example.a', query: 'items' }, question: 'ticket', repeat: 'never' },
  { label: 'any PR in the repo', event: { type: 'code_host.example', query: 'reviews' }, question: 'PR', repeat: 'never' },
  { label: 'a linked PR', event: { type: 'example.b', resource: 'pr', no_key: true }, question: 'ticket', repeat: 'always' },
  { label: 'a branch update', event: { type: 'example.c', query: 'changes', no_key: true }, question: '', repeat: undefined },
])('fits the repeat controls to $label', async ({ event, question, repeat }) => {
  workflows()
  const w = open(event)
  await flushPromises()
  const select = w.find<HTMLSelectElement>('#t-repeat')
  expect(select.exists() ? select.element.value : undefined).toBe(repeat)
  if (question) {
    expect(select.attributes('aria-label')).toBe(`If this workflow already ran for this ${question}`)
    expect(select.findAll('option[value]:not([value=""])').map((option) => option.text())).toEqual(['Skip', 'Only if earlier runs failed', 'Run again'])
  }
  expect(w.text().includes('PRs that a Minimill run did not open are skipped.')).toBe(!!event.resource)
  expect(w.find('#t-key').exists()).toBe(false)
  expect(w.find('#t-when').exists()).toBe(false)
  w.unmount()
})

it('offers sorted top-level workflows and checks only after one is selected', async () => {
  vi.useFakeTimers()
  workflows()
  const check = vi.spyOn(api, 'checkTrigger').mockRejectedValue(new Error('Check failed'))
  const w = open({ type: 'example.a', query: 'items' })
  await flushPromises()
  await vi.advanceTimersByTimeAsync(500)
  expect(check).not.toHaveBeenCalled()
  expect(w.find('.tried').exists()).toBe(false)
  const select = w.get<HTMLSelectElement>('#t-workflow')
  expect(select.findAll('option[value]:not([value=""])').map((option) => option.text())).toEqual(['Alpha', 'Zulu'])
  await select.setValue('Alpha')
  await vi.advanceTimersByTimeAsync(500)
  expect(check).toHaveBeenCalledOnce()
  expect(w.get('.tried').text()).toBe('Check failed')
  w.unmount()
})

it('shows and saves a trigger’s existing work item key and condition', async () => {
  workflows()
  const event = { type: 'example.c', query: 'changes', no_key: true }
  const trigger = {
    ...newTrigger(event.type, undefined, event.no_key),
    id: 'trg_1', workflow: 'Alpha', when: "work_item.status != 'closed'", work_item: { key: '{{ event.payload.branch }}' },
  }
  const save = vi.spyOn(api, 'saveTrigger').mockResolvedValue({ data: { trigger, version: 'v2' }, lastEvent: 0 })
  const w = open(event, trigger)
  await flushPromises()
  expect((w.get('#t-key').element as HTMLInputElement).value).toBe(trigger.work_item.key)
  expect((w.get('#t-when').element as HTMLInputElement).value).toBe(trigger.when)
  await w.get('button.positive').trigger('click')
  expect(save).toHaveBeenCalledWith(expect.objectContaining({ when: trigger.when, work_item: trigger.work_item }), 'v1')
  w.unmount()
})
