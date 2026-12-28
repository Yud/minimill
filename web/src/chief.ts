// The chief of staff drawer, "Ask Minimill":
// which project it talks about, and how a proposal opens in an editor.
import { currentProject, pickProject, setCurrentProject } from './project'
import { onUnmounted, ref, shallowRef, watchEffect } from 'vue'
import type { AgentEdit, ChiefMessage, ChiefPage, Project, Proposal, WorkflowEdit, WorkflowFile, WorkflowNotice } from './api'

/** What the page on screen shows, sent with each message so "this workflow" means something. */
export const pageContext = shallowRef<Omit<ChiefPage, 'path'>>({})

/**
 * usePageContext keeps pageContext up to date with what the page shows,
 * until the page goes.
 */
export function usePageContext(get: () => Omit<ChiefPage, 'path'>) {
  let mine: Omit<ChiefPage, 'path'> | undefined
  const stop = watchEffect(() => (pageContext.value = mine = get()))
  onUnmounted(() => {
    stop()
    // Unless the next page already set its own.
    if (pageContext.value === mine) pageContext.value = {}
  })
}

/** The message that asks the chief to fix a workflow an update broke. */
export function fixWorkflowMessage(n: Pick<WorkflowNotice, 'name' | 'problem'>): string {
  return `The workflow ${n.name} no longer loads since the last update. Minimill says:\n\n${n.problem}\n\nPlease propose a change that fixes it.`
}

// A message for the workflow's chat to start with, carried across the
// navigation to the editor, which takes it once.
let pendingAsk: { project: string; name: string; text: string } | undefined

/** Leaves a message for the chat in a workflow's editor, which sends it when it opens. */
export function askAboutWorkflow(project: string, name: string, text: string) {
  pendingAsk = { project, name, text }
}

/** The message left for this workflow's chat, if any; it's taken once. */
export function takeAsk(project: string, name: string): string | undefined {
  const a = pendingAsk
  if (!a || a.project !== project || a.name !== name) return undefined
  pendingAsk = undefined
  return a.text
}

/** Counts proposals applied in this tab: pages that list what they change watch it and reload. */
export const applied = ref(0)

/**
 * The project the drawer talks about: the page's (its ?project=, or the
 * run's), else the one you last chose, else the first that works.
 */
export function chiefProject(pageProject: string | undefined, remembered: string | null, projects: Project[]): string {
  return pickProject(pageProject ?? '', remembered ?? '', projects)
}

// The chief remembers the same project the sidebar's switcher does.
export function rememberedProject(): string | null {
  return currentProject.value || null
}

export function rememberProject(project: string) {
  setCurrentProject(project)
}

/** A proposal to open in its editor as an unsaved draft. */
export type Draft =
  | { kind: 'workflow'; project: string; name: string; origin: 'project' | 'shared'; files: WorkflowFile[] }
  | { kind: 'agent'; project: string; name: string; agent: AgentEdit }

// Carried across the navigation to the editor, which takes it once.
let pending: Draft | undefined

// It changes something that was there: its diff has an old side. (A
// customized copy of a built-in has no hash of its own to start from.)
const existed = (p: Proposal) => p.diff.split('\n').some((l) => l.startsWith('--- a/'))

/** A workflow proposal's own folder: the change set's first change, or the old single folder. */
export function proposedWorkflow(p: Proposal): WorkflowEdit | undefined {
  const c = p.changes?.[0]
  if (c?.files) return { origin: c.origin, files: c.files, hash: c.hash }
  return p.workflow
}

/** Where Open in editor goes for a proposal, leaving its content for the editor to take. */
export function openInEditor(project: string, p: Proposal): { path: string; query: Record<string, string> } {
  pending = undefined
  const wf = proposedWorkflow(p)
  if (p.kind === 'workflow' && wf) {
    pending = { kind: 'workflow', project, name: p.name, origin: wf.origin ?? 'project', files: wf.files }
    // A new workflow has nothing to edit yet.
    return existed(p)
      ? { path: '/workflows/edit', query: { project, name: p.name } }
      : { path: '/workflows/new', query: { project } }
  }
  if (p.kind === 'agent' && p.agent) {
    pending = { kind: 'agent', project, name: p.name, agent: p.agent }
    return existed(p)
      ? { path: '/agents/edit', query: { project, name: p.name } }
      : { path: '/agents/new', query: { project } }
  }
  return { path: '/settings', query: { project } }
}

/** The draft left for this editor, if it's for this project and name; it's taken once. */
export function takeDraft<K extends Draft['kind']>(kind: K, project: string, name?: string): Extract<Draft, { kind: K }> | undefined {
  const d = pending
  if (!d || d.kind !== kind || d.project !== project || (name !== undefined && d.name !== name)) return undefined
  pending = undefined
  return d as Extract<Draft, { kind: K }>
}

/** What the drawer says the agent is doing, while it answers. */
export function activity(messages: ChiefMessage[], busy: boolean): string {
  if (!busy) return ''
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]!
    if (m.role === 'user') break
    if (m.activity) return m.activity
    if (m.role === 'assistant' && m.text) return ''
  }
  return 'Thinking'
}

/** Messages worth a bubble: an assistant message still empty shows as the activity line instead. */
export function shownMessages(messages: ChiefMessage[]): ChiefMessage[] {
  return messages.filter((m) => m.role !== 'assistant' || !!m.text?.trim())
}

export const kindLabel: Record<Proposal['kind'], string> = { workflow: 'Workflow', agent: 'Agent', settings: 'Settings', trigger: 'Trigger', import: 'Import' }

/**
 * The conversation for a workflow being created in this tab: new:<id>,
 * kept for the tab's life so a reload finds it, until the workflow exists
 * (forgetNewChat). from is the workflow being duplicated, if any.
 */
export function newChatTopic(project: string, from = '', store: Pick<Storage, 'getItem' | 'setItem'> | undefined = session()): string {
  const key = `minimill-new-chat:${project}:${from}`
  let id = store?.getItem(key)
  if (!id || !/^[a-z0-9]{1,32}$/.test(id)) {
    id = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => (b % 36).toString(36)).join('')
    store?.setItem(key, id)
  }
  return `new:${id}`
}

export function forgetNewChat(project: string, from = '', store: Pick<Storage, 'removeItem'> | undefined = session()) {
  store?.removeItem(`minimill-new-chat:${project}:${from}`)
}

function session(): Storage | undefined {
  try {
    return sessionStorage
  } catch {
    return undefined
  }
}

/** The newest open workflow proposal in a conversation: the one the editor's diagram shows. */
export function latestOpenWorkflow(messages: ChiefMessage[]): ChiefMessage | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]!
    if (m.proposal?.kind === 'workflow' && m.proposal.status === 'open') return m
  }
  return undefined
}
