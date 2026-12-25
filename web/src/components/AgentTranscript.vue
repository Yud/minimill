<script setup lang="ts">
// An agent attempt's conversation in the run chat: its messages,
// with tool calls and thoughts collapsed, the prompts Minimill sent, and
// calls to Minimill's own tools.
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { computed, toRef } from 'vue'
import { useAttemptFile } from '../attemptFile'
import { fold, parseLines, type Entry } from '../transcript'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ run: string; step: number; attempt: number; live: boolean; queued?: boolean }>()

const { lines, error } = useAttemptFile(props.run, props.step, props.attempt, 'transcript', toRef(props, 'live'))
const entries = computed(() => fold(parseLines(lines.value.join('\n'))))

type Tool = Extract<Entry, { type: 'tool' }>
type Block = { kind: 'tools'; items: Tool[] } | { kind: 'one'; entry: Exclude<Entry, Tool> }

// Tool calls in a row go in one box.
const blocks = computed<Block[]>(() => {
  const out: Block[] = []
  for (const e of entries.value) {
    const last = out[out.length - 1]
    if (e.type === 'tool') {
      if (last?.kind === 'tools') last.items.push(e)
      else out.push({ kind: 'tools', items: [e] })
    } else out.push({ kind: 'one', entry: e })
  }
  return out
})

const statusIcon: Record<string, string> = { completed: '✓', failed: '✗', in_progress: '◐', pending: '·' }
const pretty = (v: unknown) => (typeof v === 'string' ? v : JSON.stringify(v, null, 2))
const firstLine = (s: string) => s.split('\n').find((l) => l.trim())?.slice(0, 120) ?? ''
const mcpLabel: Record<string, string> = {
  ask_human: 'Asked you',
  set_output: "Set the step's output",
  report_progress: 'Progress',
}
</script>

<template>
  <div class="transcript">
    <p v-if="error" class="error">Couldn't read the transcript: {{ error }}</p>
    <p v-else-if="!blocks.length && !queued" class="faint">{{ live ? 'Starting the agent…' : 'No transcript.' }}</p>

    <template v-for="(b, i) in blocks" :key="i">
      <div v-if="b.kind === 'tools'" class="tools">
        <CollapsibleRoot v-for="t in b.items" :key="t.id" class="tool">
          <CollapsibleTrigger class="tool-head">
            <span class="chev" aria-hidden="true">▸</span>
            <span class="tool-kind">{{ t.kind || 'tool' }}</span>
            <span class="mono tool-title">{{ t.title }}</span>
            <span class="tool-status" :class="t.status">{{ statusIcon[t.status] ?? t.status }}</span>
          </CollapsibleTrigger>
          <CollapsibleContent class="tool-body">
            <pre v-if="t.input !== undefined" class="mono">{{ pretty(t.input) }}</pre>
            <pre v-if="t.output" class="mono out">{{ t.output }}</pre>
          </CollapsibleContent>
        </CollapsibleRoot>
      </div>

      <template v-else>
        <div v-if="b.entry.type === 'message'" class="message">
          <span class="who" aria-hidden="true">ag</span>
          <MarkdownText :text="b.entry.text" />
        </div>

        <CollapsibleRoot v-else-if="b.entry.type === 'thought'" class="thought">
          <CollapsibleTrigger class="link-like faint">Thinking: {{ firstLine(b.entry.text) }}…</CollapsibleTrigger>
          <CollapsibleContent><p class="thought-text">{{ b.entry.text }}</p></CollapsibleContent>
        </CollapsibleRoot>

        <CollapsibleRoot v-else-if="b.entry.type === 'prompt'" class="prompt" :default-open="b.entry.text.length < 300">
          <CollapsibleTrigger class="link-like faint">Minimill → agent: {{ firstLine(b.entry.text) }}</CollapsibleTrigger>
          <CollapsibleContent><pre class="prompt-text">{{ b.entry.text }}</pre></CollapsibleContent>
        </CollapsibleRoot>

        <div v-else-if="b.entry.type === 'mcp'" class="mcp" :class="{ error: b.entry.error }">
          <strong>{{ mcpLabel[b.entry.tool] ?? b.entry.tool }}</strong>
          <template v-if="b.entry.tool === 'ask_human'">: {{ b.entry.args.question }}</template>
          <template v-else-if="b.entry.tool === 'report_progress'">: {{ b.entry.args.note }}</template>
          <details v-else-if="b.entry.tool === 'set_output'">
            <summary class="faint">output</summary>
            <pre class="mono">{{ pretty(b.entry.args) }}</pre>
          </details>
          <span v-if="b.entry.error" class="faint"> — {{ b.entry.result }}</span>
        </div>

        <div v-else-if="b.entry.type === 'plan'" class="plan">
          <strong class="faint">Plan</strong>
          <ul>
            <li v-for="(p, j) in b.entry.items" :key="j" :class="p.status">{{ p.content }}</li>
          </ul>
        </div>

        <p v-else-if="b.entry.type === 'permission'" class="faint permission">
          {{ b.entry.decision.startsWith('allow') ? 'Allowed' : 'Refused' }}: {{ b.entry.title }}
        </p>

        <p v-else-if="b.entry.type === 'session'" class="session faint">
          Resumed in a fresh session, from the handoff
        </p>
      </template>
    </template>
  </div>
</template>

<style scoped>
.transcript {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.message {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
}
.who {
  flex: none;
  width: 22px;
  height: 22px;
  border-radius: var(--radius);
  background: var(--strong);
  color: var(--on-strong);
  font-size: var(--text-xs);
  font-weight: 600;
  display: grid;
  place-items: center;
  margin-top: 1px;
}
.tools {
  margin-left: var(--space-8);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--surface);
}
.tool + .tool {
  border-top: 1px solid var(--border);
}
.tool-head {
  all: unset;
  box-sizing: border-box;
  display: flex;
  gap: var(--space-2);
  align-items: baseline;
  width: 100%;
  padding: var(--space-2) var(--space-3);
  cursor: pointer;
  font-size: var(--text-base);
}
.tool-head:hover {
  background: var(--sidebar);
}
.chev {
  color: var(--muted);
  font-size: var(--text-xs);
  transition: transform 0.1s;
}
.tool-head[data-state='open'] .chev {
  transform: rotate(90deg);
}
.tool-kind {
  font-weight: 600;
  text-transform: capitalize;
}
.tool-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tool-status.completed {
  color: var(--ok);
}
.tool-status.failed {
  color: var(--bad);
}
.tool-status.in_progress,
.tool-status.pending {
  color: var(--live);
}
.tool-body {
  padding: 0 var(--space-3) var(--space-2) var(--space-8);
}
pre {
  margin: var(--space-2) 0 0;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: var(--text-sm);
  max-height: 320px;
  overflow: auto;
}
.out {
  background: var(--sidebar);
  padding: var(--space-2) var(--space-2);
  border-radius: var(--radius-sm);
}
.link-like {
  all: unset;
  cursor: pointer;
}
.link-like:hover {
  color: var(--text);
}
.thought,
.prompt {
  margin-left: var(--space-8);
}
.thought-text {
  font-style: italic;
  color: var(--muted);
  white-space: pre-wrap;
  margin: var(--space-1) 0 0;
}
.prompt-text {
  font-family: var(--sans);
  font-size: var(--text-base);
  background: var(--sidebar);
  border: 1px solid var(--border);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
}
.mcp,
.plan,
.permission,
.session {
  margin: 0 0 0 var(--space-8);
}
.mcp.error {
  color: var(--bad);
}
.plan ul {
  margin: 2px 0;
  padding-left: var(--space-5);
}
.plan .completed {
  text-decoration: line-through;
  color: var(--muted);
}
.session {
  border-top: 1px dashed var(--border-strong);
  padding-top: var(--space-2);
}
</style>
