// `make preview`: a separate Minimill with its own home and port, loaded
// with the seed (e2e/seed/seed.yaml), for agents and people to open in a
// browser. It never touches your real ~/.minimill or its daemon.
//
//   node e2e/preview.ts check [dir]   refuse a folder that can't be a preview's home
//   node e2e/preview.ts start [dir]   start, seed, and run until Ctrl-C (dir: a fresh temp folder)
//   node e2e/preview.ts stop <dir>    stop that preview and remove its folder
//
// The folder is the preview's HOME. It holds ~/.minimill, the projects in
// ~/work, and .preview/: the fake agent as claude-agent-acp, the daemon's
// log, and `pid`, the pid of `start`.
import { spawn, type ChildProcess } from 'node:child_process'
import { copyFileSync, createWriteStream, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { join, resolve } from 'node:path'
import { checkFolder, previewMeta } from './lib/preview.ts'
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
  run: (daemon: Daemon, dir: string) => Promise<T>,
  logSeed?: (message: string) => void,
): Promise<T> {
  if (arg) checkFolder(arg)
  const { readSeed, loadSeed } = await import('./lib/seed.ts')
  const seed = readSeed()
  const dir = arg ? resolve(arg) : mkdtempSync(join(tmpdir(), 'minimill-preview-'))
  checkFolder(dir)
  mkdirSync(dir, { recursive: true })
  const meta = join(dir, previewMeta)
  // Claim the folder before installing handlers that can remove it.
  mkdirSync(meta)
  let proc: ChildProcess | undefined
  let log: ReturnType<typeof createWriteStream> | undefined
  let stopping: Promise<void> | undefined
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
      await loadSeed(seed, d, join(dir, 'work'), logSeed ?? (() => {}))
    } finally {
      for (const [key, value] of Object.entries(previous)) {
        if (value === undefined) delete process.env[key]
        else process.env[key] = value
      }
    }
    return await run(d, dir)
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
  await withPreview(arg, async (d, dir) => {
    console.log(`\nMinimill preview: ${d.url}/?token=${d.token}`)
    console.log(`Folder (its HOME): ${dir}`)
    console.log(`Stop it with Ctrl-C, or: make preview-stop DIR=${dir}`)
    await new Promise<void>((resolve) => d.proc.once('exit', () => resolve()))
    throw new Error('The preview stopped unexpectedly.')
  }, (s) => console.log(`seeded ${s}`))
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
