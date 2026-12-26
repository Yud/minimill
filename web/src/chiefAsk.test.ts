import { expect, it } from 'vitest'
import { askAboutWorkflow, fixWorkflowMessage, takeAsk } from './chief'

it('puts the workflow and the problem in the message', () => {
  const text = fixWorkflowMessage({ name: 'ticket-to-pr', problem: 'steps.bogus: bogus was removed. Delete bogus.' })
  expect(text).toContain('ticket-to-pr')
  expect(text).toContain('bogus was removed. Delete bogus.')
})

it('hands the message to its own workflow once', () => {
  askAboutWorkflow('app', 'fix', 'hello')
  expect(takeAsk('app', 'other')).toBeUndefined()
  expect(takeAsk('app', 'fix')).toBe('hello')
  expect(takeAsk('app', 'fix')).toBeUndefined()
})
