import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import DeleteWorkflowDialog from './DeleteWorkflowDialog.vue'

afterEach(() => vi.unstubAllGlobals())

it("has no Delete button for a workflow that's still used", async () => {
  vi.stubGlobal('fetch', vi.fn(async (url: string) =>
    Response.json(url.endsWith('/workflows') ? [] : { name: 'check', files: [], hash: 'v1', used_by: ['fix', 'review'] })))
  const w = mount(DeleteWorkflowDialog, { props: { project: 'app' }, global: { stubs: { AlertDialogPortal: { template: '<slot />' } } } })
  await w.vm.ask('check')
  await flushPromises()
  expect(w.get('.dialog .title').text()).toBe("check can't be deleted")
  expect(w.get('.dialog').text()).toContain('Used by fix, review. Change those workflows first.')
  expect(w.findAll('.dialog .actions button').map((b) => b.text())).toEqual(['Close'])
  w.unmount()
})
