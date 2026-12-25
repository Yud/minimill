// An agent attempt's transcript, folded into what the run chat shows:
// message chunks joined into messages, tool calls with their updates, and
// Minimill's own entries (the prompts it sent, calls to its tools).
import type { TranscriptLine } from './api'

export type Entry =
  | { type: 'session'; session: number; at: string }
  | { type: 'prompt'; text: string; at: string }
  | { type: 'message'; text: string; at: string }
  | { type: 'thought'; text: string; at: string }
  | { type: 'tool'; id: string; title: string; kind: string; status: string; input?: unknown; output: string; at: string }
  | { type: 'mcp'; tool: string; args: Record<string, unknown>; result: string; error: boolean; at: string }
  | { type: 'permission'; title: string; decision: string; at: string }
  | { type: 'plan'; items: { content: string; status: string }[]; at: string }

const str = (v: unknown) => (typeof v === 'string' ? v : '')

/** The text of ACP tool call content: text blocks and diffs, as plain text. */
function contentText(content: unknown): string {
  if (!Array.isArray(content)) return ''
  return content
    .map((c) => {
      if (!c || typeof c !== 'object') return ''
      const o = c as Record<string, unknown>
      if (o.type === 'content') {
        const inner = o.content as Record<string, unknown> | undefined
        return str(inner?.text)
      }
      if (o.type === 'diff') return `${str(o.path)} changed`
      if (o.type === 'terminal') return '(terminal output)'
      return str(o.text)
    })
    .filter(Boolean)
    .join('\n')
}

export function fold(lines: TranscriptLine[]): Entry[] {
  const out: Entry[] = []
  const tools = new Map<string, Extract<Entry, { type: 'tool' }>>()
  let session = -1
  for (const l of lines) {
    if (l.session !== session) {
      // A new session after the first: the agent was suspended and resumed.
      if (session !== -1) out.push({ type: 'session', session: l.session, at: l.at })
      session = l.session
    }
    const last = out[out.length - 1]
    const d = l.data ?? {}
    switch (l.kind) {
      case 'agent_message_chunk':
      case 'agent_thought_chunk': {
        const type = l.kind === 'agent_message_chunk' ? 'message' : 'thought'
        if (last?.type === type) last.text += l.text ?? ''
        else out.push({ type, text: l.text ?? '', at: l.at })
        break
      }
      case 'prompt':
        out.push({ type: 'prompt', text: l.text ?? '', at: l.at })
        break
      case 'tool_call': {
        const t = {
          type: 'tool' as const,
          id: str(d.toolCallId),
          title: str(d.title) || 'Tool call',
          kind: str(d.kind),
          status: str(d.status) || 'pending',
          input: d.rawInput,
          output: contentText(d.content),
          at: l.at,
        }
        tools.set(t.id, t)
        out.push(t)
        break
      }
      case 'tool_call_update': {
        const t = tools.get(str(d.toolCallId))
        if (!t) break
        if (str(d.status)) t.status = str(d.status)
        if (str(d.title)) t.title = str(d.title)
        const text = contentText(d.content)
        if (text) t.output = text
        break
      }
      case 'mcp':
        out.push({
          type: 'mcp',
          tool: str(d.tool),
          args: (d.arguments as Record<string, unknown>) ?? {},
          result: str(d.result),
          error: d.error === true,
          at: l.at,
        })
        break
      case 'permission':
        out.push({ type: 'permission', title: str(d.title), decision: str(d.decision), at: l.at })
        break
      case 'plan': {
        const items = Array.isArray(d.entries) ? (d.entries as Record<string, unknown>[]) : []
        out.push({ type: 'plan', items: items.map((e) => ({ content: str(e.content), status: str(e.status) })), at: l.at })
        break
      }
      // usage_update, available_commands_update, user_message_chunk and
      // the rest aren't part of the conversation.
    }
  }
  return out
}

/** Parses transcript.jsonl text, skipping lines that don't parse. */
export function parseLines(text: string): TranscriptLine[] {
  const out: TranscriptLine[] = []
  for (const line of text.split('\n')) {
    if (!line.trim()) continue
    try {
      out.push(JSON.parse(line) as TranscriptLine)
    } catch {
      // a line cut off mid-write
    }
  }
  return out
}
