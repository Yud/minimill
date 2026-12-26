import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import type { Step } from '../api'
import StepDetails from './StepDetails.vue'

let asked: string[]
beforeEach(() => {
  asked = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url.endsWith('/diff')) {
        asked.push(url)
        return Response.json({ from: 'abc', patch: 'diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n' })
      }
      return Response.json([])
    }),
  )
})
afterEach(() => {
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

async function openDiff(extra: Partial<Step>) {
  const step: Step = { id: 7, workflow: 'w', step_id: 'ticket', kind: 'action', status: 'succeeded', attempts: 1, ...extra }
  const w = mount({ render: () => h(TooltipProvider, () => h(StepDetails, { run: 'r1', step, canRetry: false })) }, { attachTo: document.body })
  await flushPromises()
  await w.findAll('[role=tab]').find((t) => t.text() === 'Diff')!.trigger('mousedown', { button: 0 })
  await flushPromises()
  return w
}

it('a step from before the workspace has no changes, and the whole run still has a diff', async () => {
  const w = await openDiff({})
  expect(w.text()).toContain('No changes.')
  expect(asked).toEqual([])
  await w.findAll('button').find((b) => b.text() === 'Whole run')!.trigger('click')
  await flushPromises()
  expect(asked).toEqual(['/api/runs/r1/diff'])
  expect(w.text()).toContain('x.go')
  w.unmount()
})

it("shows a step's diff when it has a starting commit", async () => {
  const w = await openDiff({ head: 'abc' })
  expect(asked).toEqual(['/api/runs/r1/steps/7/diff'])
  expect(w.text()).toContain('x.go')
  w.unmount()
})

it('offers Skip step while an agent step runs', async () => {
  const skipped: number[] = []
  const show = (extra: Partial<Step>) => {
    const step: Step = { id: 7, workflow: 'w', step_id: 'shots', kind: 'agent', status: 'running', attempts: 1, ...extra }
    return mount({ render: () => h(TooltipProvider, () => h(StepDetails, { run: 'r1', step, canRetry: false, onSkip: (id: number) => skipped.push(id) })) }, { attachTo: document.body })
  }
  const w = show({})
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === 'Skip step')!.trigger('click')
  expect(skipped).toEqual([7])
  w.unmount()
  const done = show({ status: 'succeeded' })
  await flushPromises()
  expect(done.text()).not.toContain('Skip step')
  done.unmount()
})
