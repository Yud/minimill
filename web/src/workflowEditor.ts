// The workflow editor's logic, apart from the page.
import type { Problem, WorkflowFile } from './api'

export type Language = 'yaml' | 'markdown' | 'json' | 'text'

export function languageOf(path: string): Language {
  if (/\.ya?ml$/.test(path)) return 'yaml'
  if (/\.(md|markdown)$/.test(path)) return 'markdown'
  if (/\.json$/.test(path)) return 'json'
  return 'text'
}

/** A problem placed in one of the folder's files, or in none (folder-wide, or another workflow's). */
export interface Placed {
  problem: Problem
  /** The file's path in the folder, when the problem is in one. */
  path?: string
  line?: number
}

/**
 * Places problems in the files of workflow name's folder. A problem's File
 * is an absolute path ending in workflows/<name>/<path>; problems in child
 * workflows, shared steps or agents stay unplaced.
 */
export function placeProblems(problems: Problem[], name: string, files: WorkflowFile[]): Placed[] {
  const marker = `/workflows/${name}/`
  return problems.map((problem) => {
    const f = problem.File ?? ''
    const i = f.lastIndexOf(marker)
    if (i >= 0) {
      const path = f.slice(i + marker.length)
      if (files.some((x) => x.path === path)) return { problem, path, line: problem.Line || undefined }
    }
    return { problem }
  })
}

/** Where an unplaced problem is, for the list: its file's last parts and line. */
export function shortWhere(p: Problem): string {
  if (!p.File) return ''
  const parts = p.File.split('/')
  const tail = parts.slice(-3).join('/')
  return p.Line ? `${tail}:${p.Line}` : tail
}

/** The first file of a new workflow. */
export function newWorkflowYAML(name: string): string {
  return `name: ${name}
description: What it does, in a line.

# Where its runs work: a new branch of the project's checkout.
# Leave it out for a workflow that only runs inside another.
workspace: { source: new_branch }

inputs:
  task: { type: string, required: true, description: What to do }

steps:
  - id: work
    agent: implementer
    prompt: |
      {{ inputs.task }}

  - id: approve
    ask_human:
      message: Push the branch?
      choices: [push]

  - id: push
    action: git.push
`
}

/** A copy's workflow.yaml, with its name changed to the copy's. */
export function renamed(yaml: string, name: string): string {
  return /^name:.*$/m.test(yaml) ? yaml.replace(/^name:.*$/m, `name: ${name}`) : `name: ${name}\n${yaml}`
}

/** Why a new file's path can't be added, or undefined if it can. */
export function badPath(path: string, files: WorkflowFile[]): string | undefined {
  if (!path) return 'Give it a path, such as prompts/review.md.'
  if (path.startsWith('/') || path.split('/').some((p) => p === '' || p === '.' || p === '..'))
    return 'A relative path inside the folder, such as prompts/review.md.'
  if (files.some((f) => f.path === path)) return `${path} is already there.`
  if (files.some((f) => f.path.startsWith(path + '/') || path.startsWith(f.path + '/'))) return `${path} clashes with a file or folder.`
  return undefined
}

/** Files differ from the ones opened. */
export function changed(a: WorkflowFile[], b: WorkflowFile[]): boolean {
  if (a.length !== b.length) return true
  return a.some((f, i) => f.path !== b[i]!.path || f.content !== b[i]!.content)
}

/** A workflow just created: the edit page that takes over says it's saved. */
export const justCreated = { name: '' }

/** Whether the YAML tab shows a file: the folder's YAML files only, not its prompts or schemas. */
export const isYAML = (path: string) => languageOf(path) === 'yaml'

/**
 * A file's full path, for its tab: the home folder as ~, and the middle cut
 * to … when it's long, such as ~/…/workflows/fix-ci/workflow.yaml. Without
 * a folder (not saved yet), the path in the folder.
 */
export function fileLabel(folder: string, path: string): string {
  if (!folder) return path
  const full = `${folder.replace(/\/+$/, '')}/${path}`.replace(/^\/(Users|home)\/[^/]+(?=\/|$)/, '~')
  const parts = full.split('/')
  const tail = path.split('/').length + 2
  return parts.length > tail + 2 ? [parts[0] || '', '…', ...parts.slice(-tail)].join('/') : full
}
