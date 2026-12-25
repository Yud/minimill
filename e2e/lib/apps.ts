// The test apps: public repos, sandbox-1 on GitHub and
// sandbox-2 on GitLab, so one run covers both code hosts. Stage 2 clones
// them; with E2E_LOCAL_APPS=1 it makes them from the
// seed copies in e2e/apps/ instead, each with a local bare repo as origin
// (no network, nothing pushed anywhere). The accounts that own the repos
// come from E2E_GITHUB_OWNER and E2E_GITLAB_OWNER.
import { execFileSync } from 'node:child_process'
import { cpSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { home } from './minimill.ts'

/** sandbox-1: one page, one button. sandbox-2: a counter. */
export const appNames = ['sandbox-1', 'sandbox-2'] as const
export const owner = process.env.E2E_GITHUB_OWNER || ''
const gitlabOwner = process.env.E2E_GITLAB_OWNER || ''

export type CodeHost = 'github' | 'gitlab'

/** Where each app is hosted, and its path there. */
export const hosting: Record<(typeof appNames)[number], { host: CodeHost; repo: string; url: string }> = {
  'sandbox-1': { host: 'github', repo: `${owner}/sandbox-1`, url: `https://github.com/${owner}/sandbox-1.git` },
  'sandbox-2': { host: 'gitlab', repo: `${gitlabOwner}/sandbox-2`, url: `https://gitlab.com/${gitlabOwner}/sandbox-2.git` },
}
/**
 * The Cloudflare preview of a PR, for apps whose CI deploys one (only
 * sandbox-1: sandbox-2's GitLab CI isn't set up), on the workers.dev
 * subdomain in E2E_CF_SUBDOMAIN. Without it, previews aren't checked.
 */
export function previewURL(app: string, pr: number): string | undefined {
  const sub = process.env.E2E_CF_SUBDOMAIN
  if (app !== 'sandbox-1' || !sub) return undefined
  return `https://pr-${pr}-${app}.${sub}.workers.dev/`
}

export const workDir = join(home, 'work')
const seeds = new URL('../apps/', import.meta.url).pathname

function git(cwd: string, ...args: string[]) {
  execFileSync('git', args, { cwd, stdio: 'pipe' })
}

/** Puts each test app's checkout at ~/work/<name> and returns the paths. */
export function prepareApps(): string[] {
  mkdirSync(workDir, { recursive: true })
  const local = process.env.E2E_LOCAL_APPS === '1'
  if (!local && (!owner || !gitlabOwner)) {
    throw new Error('Set E2E_GITHUB_OWNER and E2E_GITLAB_OWNER to the accounts that own the test apps, or E2E_LOCAL_APPS=1 to use local copies')
  }
  return appNames.map((name) => {
    const dir = join(workDir, name)
    if (!local) {
      git(workDir, 'clone', '-q', hosting[name].url, dir)
      return dir
    }
    localApp(workDir, name, dir)
    return dir
  })
}

/**
 * Makes dir a git checkout of the app's seed copy in e2e/apps, with a bare
 * repo next to it (<name>-origin.git) as its origin. extra, if given, is
 * copied into it first, as files of the first commit.
 */
export function localApp(parent: string, name: string, dir: string, extra?: { from: string; to: string }) {
  const origin = join(parent, `${name}-origin.git`)
  cpSync(join(seeds, name), dir, { recursive: true })
  if (extra) cpSync(extra.from, join(dir, extra.to), { recursive: true })
  git(dir, 'init', '-q', '-b', 'main')
  git(dir, 'add', '.')
  git(dir, '-c', 'user.name=e2e', '-c', 'user.email=e2e@example.invalid', 'commit', '-q', '-m', 'Seed')
  git(parent, 'init', '-q', '--bare', '-b', 'main', origin)
  git(dir, 'remote', 'add', 'origin', origin)
  git(dir, 'push', '-q', '-u', 'origin', 'main')
}
