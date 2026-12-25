// Starting and stopping Minimill as a new user would: `minimill start`,
// then the GUI at the address it writes to ~/.minimill/daemon.json.
import { spawn, execFileSync, type ChildProcess } from 'node:child_process'
import { cpSync, createWriteStream, existsSync, mkdirSync, readFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { join } from 'node:path'

export const home = homedir()
export const minimillDir = join(home, '.minimill')
export const outDir = new URL('../out/', import.meta.url).pathname

export type Daemon = { url: string; token: string; proc: ChildProcess }

/** Starts Minimill and waits until its GUI answers. Its output goes to out/minimill.log. */
export async function start(timeout = 30_000): Promise<Daemon> {
  mkdirSync(outDir, { recursive: true })
  const log = createWriteStream(join(outDir, 'minimill.log'))
  const proc = spawn('minimill', ['start', '--no-ui'], { stdio: ['ignore', 'pipe', 'pipe'] })
  proc.stdout!.pipe(log)
  proc.stderr!.pipe(log)
  return waitForDaemon(proc, minimillDir, timeout, 'out/minimill.log')
}

/**
 * Waits until the daemon started as proc writes daemon.json in dir (a
 * ~/.minimill) and its GUI answers. log says where its output goes, for
 * the error.
 */
export async function waitForDaemon(proc: ChildProcess, dir: string, timeout: number, log: string): Promise<Daemon> {
  const info = join(dir, 'daemon.json')
  const deadline = Date.now() + timeout
  while (Date.now() < deadline) {
    if (proc.exitCode !== null) throw new Error(`minimill start exited with ${proc.exitCode}: see ${log}`)
    if (existsSync(info)) {
      try {
        const d = JSON.parse(readFileSync(info, 'utf8')) as { url: string; token: string }
        const r = await fetch(d.url)
        if (r.status < 500) return { url: d.url, token: d.token, proc }
      } catch {
        // Not listening yet, or daemon.json half written.
      }
    }
    await new Promise((r) => setTimeout(r, 250))
  }
  proc.kill()
  throw new Error(`Minimill didn't answer within ${timeout / 1000}s: see ${log}`)
}

/** Stops Minimill with `minimill stop`. */
export function stop() {
  execFileSync('minimill', ['stop'], { stdio: 'inherit', timeout: 30_000 })
}

/**
 * Copies ~/.minimill to out/minimill-home for a look after the run. Secrets
 * in it are references (env://…), not values.
 */
export function keepState() {
  if (existsSync(minimillDir)) cpSync(minimillDir, join(outDir, 'minimill-home'), { recursive: true })
}
