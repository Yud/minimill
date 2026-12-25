// GitHub's API, for checking what a run did and cleaning up after it. The
// token is E2E_GITHUB_TOKEN.
import { runTagPattern } from './stages.ts'

const api = 'https://api.github.com'

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const token = process.env.E2E_GITHUB_TOKEN
  if (!token) throw new Error('E2E_GITHUB_TOKEN is not set')
  const r = await fetch(api + path, {
    method,
    headers: { authorization: `Bearer ${token}`, accept: 'application/vnd.github+json', 'x-github-api-version': '2022-11-28' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!r.ok) throw new Error(`GitHub ${method} ${path}: ${r.status} ${await r.text()}`)
  return (r.status === 204 ? undefined : await r.json()) as T
}

export type PR = { number: number; title: string; draft: boolean; html_url: string; created_at: string; head: { ref: string } }

/** The repo's open PRs whose title contains the text. */
export async function findPRs(repo: string, text: string): Promise<PR[]> {
  const prs = await call<PR[]>('GET', `/repos/${repo}/pulls?state=open&per_page=100`)
  return prs.filter((p) => p.title.includes(text))
}

/** The PR's changed files, with their patches. */
export async function prFiles(repo: string, n: number): Promise<{ filename: string; patch?: string }[]> {
  return call('GET', `/repos/${repo}/pulls/${n}/files`)
}

/** Closes the PR and deletes its branch. */
export async function closePR(repo: string, pr: PR) {
  await call('PATCH', `/repos/${repo}/pulls/${pr.number}`, { state: 'closed' })
  await call('DELETE', `/repos/${repo}/git/refs/heads/${encodeURIComponent(pr.head.ref)}`).catch(() => {})
}

/** Closes the repo's PRs that carry a run tag and are older than maxAge. */
export async function sweep(repo: string, maxAgeMs: number): Promise<string[]> {
  const prs = await call<PR[]>('GET', `/repos/${repo}/pulls?state=open&per_page=100`)
  const old = prs.filter((p) => runTagPattern.test(p.title) && Date.now() - Date.parse(p.created_at) > maxAgeMs)
  for (const p of old) await closePR(repo, p)
  return old.map((p) => p.title)
}
