// `make preview`: a separate Minimill with its own home and port, loaded
// with the seed (e2e/seed/seed.yaml), for agents and people to open in a
// browser. It never touches your real ~/.minimill or its daemon.
//
//   node e2e/preview.ts check [dir]   refuse a folder that can't be a preview's home
//   node e2e/preview.ts start [dir]   start, seed, and run until Ctrl-C (dir: a fresh temp folder)
//                                     STILL=1: without the live loop (lib/live.ts)
//   node e2e/preview.ts stop <dir>    stop that preview and remove its folder
//
// The folder is the preview's HOME. It holds ~/.minimill, the projects in
// ~/work, and .preview/: the fake agent as claude-agent-acp, the daemon's
// log, and `pid`, the pid of `start`. `start` serves the GUI from web/src
// with Vite, so a change shows at once.
import { spawn, type ChildProcess } from 'node:child_process'
import { copyFileSync, createWriteStream, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { createServer, type AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'
import { join, resolve } from 'node:path'
import { checkFolder, previewMeta } from './lib/preview.ts'
import type { Live } from './lib/live.ts'
import { waitForDaemon, type Daemon } from './lib/minimill.ts'

const repo = fileURLToPath(new URL('../', import.meta.url))

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

async function waitGone(pid: number, ms: number): Promise<boolean> {
  const deadline = Date.now() + ms
  while (alive(pid)) {
    if (Date.now() > deadline) return false
    await new Promise((r) => setTimeout(r, 200))
  }
  return true
}

export async function withPreview<T>(
  arg: string | undefined,
  run: (daemon: Daemon, dir: string, ids: Record<string, string>, live?: Live) => Promise<T>,
  logSeed?: (message: string) => void,
  still = true,
): Promise<T> {
  if (arg) checkFolder(arg)
  const { readSeed, loadSeed } = await import('./lib/seed.ts')
  const seed = readSeed()
  const live = still ? undefined : seed.live
  const dir = arg ? resolve(arg) : mkdtempSync(join(tmpdir(), 'minimill-preview-'))
  checkFolder(dir)
  mkdirSync(dir, { recursive: true })
  const meta = join(dir, previewMeta)
  // Claim the folder before installing handlers that can remove it.
  mkdirSync(meta)
  let proc: ChildProcess | undefined
  let log: ReturnType<typeof createWriteStream> | undefined
  let stopping: Promise<void> | undefined
  let ids: Record<string, string>
  const stop = () => stopping ??= (async () => {
    if (proc) await stopDaemon(proc)
    log?.end()
    rmSync(dir, { recursive: true, force: true })
  })()
  const interrupt = () => void stop().then(() => {
    if (logSeed) console.log(`Stopped the preview and removed ${dir}`)
    process.exit(logSeed ? 0 : 130)
  })
  process.once('SIGINT', interrupt)
  process.once('SIGTERM', interrupt)
  process.once('SIGHUP', interrupt)

  const env = {
    HOME: dir,
    XDG_CONFIG_HOME: join(dir, '.config'),
    PATH: `${join(dir, previewMeta, 'bin')}:${process.env.PATH}`,
    ...seed.env,
  }
  const previous = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]))
  try {
    mkdirSync(join(meta, 'bin'))
    writeFileSync(join(meta, 'pid'), String(process.pid))
    symlinkSync(join(repo, 'bin/fakeagent'), join(meta, 'bin/claude-agent-acp'))
    copyFileSync(join(repo, 'e2e/fakeagent-rules'), join(dir, '.fakeagent-rules'))

    if (live) {
      // The default limit is two agents at once: too few for the loop.
      mkdirSync(join(dir, '.minimill'), { mode: 0o700 })
      writeFileSync(join(dir, '.minimill', 'config.yaml'), `version: 1\nlimits:\n  agents: ${live.agents}\n`)
    }

    const logFile = join(meta, 'minimill.log')
    log = createWriteStream(logFile)
    proc = spawn(join(repo, 'bin/minimill'), ['start', '--no-ui', '--replace', '--addr', '127.0.0.1:0'], {
      env: { ...process.env, ...env },
      stdio: ['ignore', 'pipe', 'pipe'],
      detached: true,
    })
    proc.stdout!.pipe(log, { end: false })
    proc.stderr!.pipe(log, { end: false })
    const failure = new Promise<never>((_, reject) => {
      proc!.once('error', reject)
      log!.once('error', reject)
      proc!.once('exit', (code) => reject(new Error(`The preview exited (${code}). Its log:\n${tail(logFile)}`)))
    })
    const d = await Promise.race([waitForDaemon(proc, join(dir, '.minimill'), 30_000, logFile), failure])

    // Seed's git commands use the preview's home and config.
    Object.assign(process.env, env)
    try {
      ids = await loadSeed(seed, d, join(dir, 'work'), logSeed ?? (() => {}))
    } finally {
      for (const [key, value] of Object.entries(previous)) {
        if (value === undefined) delete process.env[key]
        else process.env[key] = value
      }
    }
    return await run(d, dir, ids, live)
  } finally {
    try {
      await stop()
    } finally {
      process.removeListener('SIGINT', interrupt)
      process.removeListener('SIGTERM', interrupt)
      process.removeListener('SIGHUP', interrupt)
    }
  }
}

async function start(arg: string | undefined) {
  await withPreview(arg, async (d, dir, ids, live) => {
    const stop = new AbortController()
    const vite = await startVite(dir)
    // withPreview's signal handlers exit the process without coming back here.
    process.once('exit', () => vite.proc.kill())
    try {
      console.log(`\nMinimill preview: ${vite.url}`)
      console.log('It shows changes in web/src at once.')
      console.log(`Folder (its HOME): ${dir}`)
      console.log(`Stop it with Ctrl-C, or: make preview-stop DIR=${dir}`)
      if (live) {
        const { client } = await import('./lib/seed.ts')
        const { runLive } = await import('./lib/live.ts')
        console.log('Runs keep starting. For a preview that stays still: make preview STILL=1')
        void runLive(live, client(d.url, d.token), { ids, log: console.log, signal: stop.signal, more: () => enter(live.max_runs) })
      }
      await new Promise<void>((resolve) => {
        d.proc.once('exit', () => resolve())
        vite.proc.once('exit', () => resolve())
      })
    } finally {
      stop.abort()
      vite.proc.kill()
    }
    throw new Error('The preview stopped unexpectedly.')
  }, (s) => console.log(`seeded ${s}`), !!process.env.STILL)
}

/** Waits for Enter, so a preview left open doesn't start runs forever. */
function enter(runs: number): Promise<void> {
  console.log(`The live loop paused after ${runs} runs. Press Enter for more.`)
  return new Promise((resolve) => {
    const input = createInterface({ input: process.stdin })
    input.once('line', () => {
      input.close()
      resolve()
    })
  })
}

/** Serves web/src with hot reload on a free port, talking to the preview's daemon in dir. */
async function startVite(dir: string): Promise<{ url: string; proc: ChildProcess }> {
  const port = await freePort()
  const url = `http://127.0.0.1:${port}/`
  const proc = spawn(join(repo, 'web/node_modules/.bin/vite'), ['--host', '127.0.0.1', '--port', String(port)], {
    cwd: join(repo, 'web'),
    env: {
      ...process.env,
      MINIMILL_DAEMON_FILE: join(dir, '.minimill', 'daemon.json'),
      MINIMILL_VITE_CACHE: join(dir, previewMeta, 'vite'),
    },
    stdio: ['ignore', 'ignore', 'inherit'],
  })
  let failed: Error | undefined
  proc.once('error', (e) => (failed = e))
  const deadline = Date.now() + 30_000
  while (!failed && proc.exitCode === null && Date.now() < deadline) {
    const r = await fetch(url).catch(() => undefined)
    if (r?.ok) return { url, proc }
    await new Promise((r) => setTimeout(r, 200))
  }
  proc.kill()
  throw new Error(`Vite didn't start${failed ? `: ${failed.message}` : ''}`)
}

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const s = createServer()
    s.once('error', reject)
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address() as AddressInfo
      s.close(() => resolve(port))
    })
  })
}

function tail(file: string): string {
  try {
    return readFileSync(file, 'utf8').split('\n').slice(-30).join('\n')
  } catch {
    return '(no log)'
  }
}

async function stopDaemon(proc: ChildProcess) {
  if (!proc.pid || proc.exitCode !== null || proc.signalCode !== null) return
  const exited = new Promise((r) => proc.once('exit', r))
  proc.kill('SIGTERM')
  const force = setTimeout(() => proc.kill('SIGKILL'), 15_000)
  await exited
  clearTimeout(force)
}

/** Stops the preview in dir: asks its `start` to stop, or, if that's gone, stops its daemon and removes the folder. */
async function stopPreview(arg: string | undefined) {
  if (!arg) throw new Error('Which preview? make preview-stop DIR=<its folder>')
  const dir = resolve(arg)
  const pidFile = join(dir, previewMeta, 'pid')
  if (!existsSync(pidFile)) throw new Error(`${dir} isn't a preview's folder (it has no ${previewMeta}/pid)`)
  const pid = Number(readFileSync(pidFile, 'utf8'))
  if (pid && alive(pid)) {
    process.kill(pid, 'SIGTERM')
    if (await waitGone(pid, 30_000)) return
    throw new Error(`The preview (pid ${pid}) didn't stop within 30s`)
  }
  // `start` died without cleaning up: stop its daemon, then remove the folder.
  const info = join(dir, '.minimill', 'daemon.json')
  if (existsSync(info)) {
    const d = JSON.parse(readFileSync(info, 'utf8')) as { pid: number }
    if (d.pid && alive(d.pid)) {
      process.kill(d.pid, 'SIGTERM')
      if (!(await waitGone(d.pid, 15_000))) process.kill(d.pid, 'SIGKILL')
    }
  }
  rmSync(dir, { recursive: true, force: true })
  console.log(`Stopped the preview and removed ${dir}`)
}

if (import.meta.main) {
  const [cmd, arg] = process.argv.slice(2)
  try {
    if (cmd === 'check') {
      if (arg) checkFolder(arg)
    } else if (cmd === 'start') {
      await start(arg)
    } else if (cmd === 'stop') {
      await stopPreview(arg)
    } else {
      throw new Error('usage: node e2e/preview.ts check|start|stop [dir]')
    }
  } catch (e) {
    console.error((e as Error).message)
    process.exit(1)
  }
}
