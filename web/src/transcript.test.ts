import { describe, expect, it } from 'vitest'
import type { TranscriptLine } from './api'
import { fold, parseLines } from './transcript'

const at = '2026-12-02T10:00:00Z'
const line = (kind: string, rest: Partial<TranscriptLine> = {}): TranscriptLine => ({ session: 1, at, kind, ...rest })

describe('fold', () => {
  it('joins chunks into messages, and keeps thoughts apart', () => {
    const e = fold([
      line('prompt', { text: 'Fix the tests' }),
      line('agent_thought_chunk', { text: 'Look at ' }),
      line('agent_thought_chunk', { text: 'the failures' }),
      line('agent_message_chunk', { text: 'The failures ' }),
      line('agent_message_chunk', { text: 'need Docker.' }),
      line('usage_update', { data: { used: 10 } }),
    ])
    expect(e.map((x) => x.type)).toEqual(['prompt', 'thought', 'message'])
    expect(e[2]).toMatchObject({ text: 'The failures need Docker.' })
  })

  it('updates a tool call in place', () => {
    const e = fold([
      line('tool_call', { data: { toolCallId: 't1', title: 'Run tests', kind: 'execute', status: 'pending', rawInput: { command: 'go test' } } }),
      line('agent_message_chunk', { text: 'Running.' }),
      line('tool_call_update', {
        data: { toolCallId: 't1', status: 'failed', content: [{ type: 'content', content: { type: 'text', text: 'exit 1' } }] },
      }),
    ])
    expect(e).toHaveLength(2)
    expect(e[0]).toMatchObject({ type: 'tool', title: 'Run tests', status: 'failed', output: 'exit 1', input: { command: 'go test' } })
  })

  it("shows Minimill's tools, permissions, and a resumed session", () => {
    const e = fold([
      line('mcp', { data: { tool: 'ask_human', arguments: { question: 'Docker?' }, result: 'suspended', error: false } }),
      line('permission', { data: { title: 'Edit a.go', decision: 'allow_once' } }),
      line('prompt', { session: 2, text: 'Your answer: skip them' }),
    ])
    expect(e.map((x) => x.type)).toEqual(['mcp', 'permission', 'session', 'prompt'])
    expect(e[0]).toMatchObject({ tool: 'ask_human', args: { question: 'Docker?' } })
  })
})

describe('parseLines', () => {
  it('skips a line cut off mid-write', () => {
    expect(parseLines('{"session":1,"kind":"prompt","at":"x"}\n{"session":1,"ki')).toHaveLength(1)
  })
})
