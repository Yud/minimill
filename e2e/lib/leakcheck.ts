// Searches a folder for the real tokens, plain and base64-encoded, also inside
// zip files (Playwright's traces) and the zip its HTML report embeds. The
// tokens come from the environment, never from the command line.
// Usage: node lib/leakcheck.ts <dir>
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { inflateRawSync } from 'node:zlib'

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

const bad = (why: string) => new Error(`can't read the zip: ${why}`)

/**
 * The files in a zip, unpacked. Read from the list at its end, because the
 * headers before each file may leave the sizes out. Throws on a zip it can't
 * read in full, so that nothing goes unchecked.
 */
function* unzip(zip: Buffer): Generator<Buffer> {
  const eocd = zip.lastIndexOf(Buffer.from('PK\x05\x06', 'latin1'))
  if (eocd < 0) throw bad('it has no list of files')
  const count = zip.readUInt16LE(eocd + 10)
  let at = zip.readUInt32LE(eocd + 16)
  if (count === 0xffff || at === 0xffffffff) throw bad('zip64')
  for (let i = 0; i < count; i++) {
    if (zip.readUInt32LE(at) !== 0x02014b50) throw bad('its list of files is damaged')
    if (zip.readUInt16LE(at + 8) & 1) throw bad('it is encrypted')
    const method = zip.readUInt16LE(at + 10)
    const size = zip.readUInt32LE(at + 20)
    const local = zip.readUInt32LE(at + 42)
    const start = local + 30 + zip.readUInt16LE(local + 26) + zip.readUInt16LE(local + 28)
    const data = zip.subarray(start, start + size)
    if (method === 0) yield data
    else if (method === 8) yield inflateRawSync(data)
    else throw bad(`compression method ${method}`)
    at += 46 + zip.readUInt16LE(at + 28) + zip.readUInt16LE(at + 30) + zip.readUInt16LE(at + 32)
  }
}

const zipStart = Buffer.from('PK\x03\x04', 'latin1')
const zipUrl = Buffer.from('data:application/zip;base64,')

/** Whether data holds one of the needles, also inside zips. */
function holds(data: Buffer, needles: Buffer[]): boolean {
  if (needles.some((n) => data.includes(n))) return true
  if (data.subarray(0, 4).equals(zipStart)) {
    for (const inner of unzip(data)) if (holds(inner, needles)) return true
  }
  for (let at = data.indexOf(zipUrl); at >= 0; at = data.indexOf(zipUrl, at + 1)) {
    const text = data.subarray(at + zipUrl.length).toString('latin1')
    const zip = Buffer.from(/^[A-Za-z0-9+/=]*/.exec(text)![0], 'base64')
    if (zip.subarray(0, 4).equals(zipStart) && holds(zip, needles)) return true
  }
  return false
}

/** The files under dir that hold a token. Returns names only, never tokens. */
export function findLeaks(dir: string, tokens: string[]): string[] {
  const needles = tokens.filter(Boolean).flatMap(forms).map((s) => Buffer.from(s))
  const hits: string[] = []
  for (const f of files(dir)) {
    try {
      if (holds(readFileSync(f), needles)) hits.push(f)
    } catch (e) {
      throw new Error(`${f}: ${(e as Error).message}`)
    }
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
