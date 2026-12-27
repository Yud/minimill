// Searches a folder for the real tokens, plain and base64-encoded. The
// tokens come from the environment, never from the command line.
// Usage: node lib/leakcheck.ts <dir>
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

export const tokenVars = ['E2E_GITHUB_TOKEN', 'E2E_GITLAB_TOKEN', 'E2E_ASANA_TOKEN']

/**
 * The strings a token can show up as: itself, and its base64 forms. Base64
 * of a longer text holds the token in one of three shapes, by where the token
 * starts in its 3-byte group, so all three are made. The characters that
 * depend on the bytes around the token are cut off.
 */
export function forms(token: string): string[] {
  const out = new Set([token])
  const len = Buffer.byteLength(token)
  for (let pad = 0; pad < 3; pad++) {
    const enc = Buffer.from(' '.repeat(pad) + token).toString('base64').replace(/=+$/, '')
    const start = [0, 2, 3][pad]!
    const end = (pad + len) % 3 === 0 ? enc.length : enc.length - 1
    if (end - start < 8) continue
    const core = enc.slice(start, end)
    out.add(core)
    out.add(core.replaceAll('+', '-').replaceAll('/', '_'))
  }
  return [...out]
}

function* files(dir: string): Generator<string> {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name)
    if (e.isDirectory()) yield* files(p)
    else if (e.isFile()) yield p
  }
}

/** The files under dir that hold a token. Returns names only, never tokens. */
export function findLeaks(dir: string, tokens: string[]): string[] {
  const needles = tokens.filter(Boolean).flatMap(forms).map((s) => Buffer.from(s))
  const hits: string[] = []
  for (const f of files(dir)) {
    const data = readFileSync(f)
    if (needles.some((n) => data.includes(n))) hits.push(f)
  }
  return hits
}

if (import.meta.main) {
  const dir = process.argv[2]
  if (!dir) {
    console.error('usage: leakcheck.ts <dir>')
    process.exit(2)
  }
  const hits = findLeaks(dir, tokenVars.map((v) => process.env[v] ?? ''))
  if (hits.length) {
    console.error(`A real token is in ${hits.length} file(s) under ${dir}:\n${hits.join('\n')}`)
    process.exit(1)
  }
  console.log(`No real token in ${dir}.`)
}
