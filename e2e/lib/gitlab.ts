// GitLab's API, for checking what a run did and cleaning up after it. The
// token is E2E_GITLAB_TOKEN. The same functions as github.ts, with merge
// requests in the shape of its PRs, so a test can use either.
import type { PR } from './github.ts'
import { runTagPattern } from './stages.ts'

const api = 'https://gitlab.com/api/v4'

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const token = process.env.E2E_GITLAB_TOKEN
  if (!token) throw new Error('E2E_GITLAB_TOKEN is not set')
  const r = await fetch(api + path, {
    method,
    headers: { 'private-token': token, 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!r.ok) throw new Error(`GitLab ${method} ${path}: ${r.status} ${await r.text()}`)
  return (r.status === 204 ? undefined : await r.json()) as T
}

const project = (repo: string) => `/projects/${encodeURIComponent(repo)}`

type MR = { iid: number; title: string; draft: boolean; web_url: string; created_at: string; source_branch: string }

const asPR = (m: MR): PR => ({ number: m.iid, title: m.title, draft: m.draft, html_url: m.web_url, created_at: m.created_at, head: { ref: m.source_branch } })

async function openMRs(repo: string): Promise<PR[]> {
  return (await call<MR[]>('GET', `${project(repo)}/merge_requests?state=opened&per_page=100`)).map(asPR)
}

/** The project's open merge requests whose title contains the text. */
export async function findPRs(repo: string, text: string): Promise<PR[]> {
  return (await openMRs(repo)).filter((p) => p.title.includes(text))
}

/** The merge request's changed files, with their diffs. */
export async function prFiles(repo: string, n: number): Promise<{ filename: string; patch?: string }[]> {
  const diffs = await call<{ new_path: string; diff: string }[]>('GET', `${project(repo)}/merge_requests/${n}/diffs`)
  return diffs.map((d) => ({ filename: d.new_path, patch: d.diff }))
}

/** Closes the merge request and deletes its branch. */
export async function closePR(repo: string, pr: PR) {
  await call('PUT', `${project(repo)}/merge_requests/${pr.number}`, { state_event: 'close' })
  await call('DELETE', `${project(repo)}/repository/branches/${encodeURIComponent(pr.head.ref)}`).catch(() => {})
}

/** Closes the project's merge requests that carry a run tag and are older than maxAge. */
export async function sweep(repo: string, maxAgeMs: number): Promise<string[]> {
  const old = (await openMRs(repo)).filter((p) => runTagPattern.test(p.title) && Date.now() - Date.parse(p.created_at) > maxAgeMs)
  for (const p of old) await closePR(repo, p)
  return old.map((p) => p.title)
}
