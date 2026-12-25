// Checks for `make preview`'s folder, which becomes the preview's HOME: it
// must never be your real home, nor inside your real ~/.minimill.
import { existsSync, readdirSync, realpathSync } from 'node:fs'
import { homedir, userInfo } from 'node:os'
import { join, relative, resolve, isAbsolute } from 'node:path'

/** The path with symlinks resolved, as far as it exists. */
function real(p: string): string {
  p = resolve(p)
  if (existsSync(p)) return realpathSync(p)
  const parent = resolve(p, '..')
  return parent === p ? p : join(real(parent), p.slice(parent.length + 1))
}

function within(dir: string, p: string): boolean {
  const r = relative(dir, p)
  return r === '' || (!r.startsWith('..') && !isAbsolute(r))
}

/** Your real home: $HOME, and the one your user account has. */
export function realHomes(): string[] {
  return [...new Set([homedir(), userInfo().homedir].filter(Boolean).map(real))]
}

/**
 * Throws if dir can't be a preview's home: it's your real home, it's inside
 * your real ~/.minimill, or it isn't a fresh (missing or empty) folder.
 */
export function checkFolder(dir: string) {
  const d = real(dir)
  for (const home of realHomes()) {
    if (d === home) throw new Error(`${dir} is your real home. A preview needs a folder of its own: leave DIR out to get a fresh one.`)
    if (within(join(home, '.minimill'), d)) throw new Error(`${dir} is inside your real ~/.minimill. Leave DIR out to get a fresh folder.`)
  }
  if (existsSync(d) && readdirSync(d).length > 0) throw new Error(`${dir} isn't empty. A preview starts from a fresh folder.`)
}

/** Where a preview keeps its own things: the pid of `preview.ts start`, the fake agent, the daemon's log. */
export const previewMeta = '.preview'
