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
import { join, resolve } from 'node:path'
import { checkFolder, previewMeta } from './lib/preview.ts'
import { waitForDaemon } from './lib/minimill.ts'

const repo = new URL('../', import.meta.url).pathname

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

async function start(arg: string | undefined) {
  if (arg) checkFolder(arg)
  const { readSeed, loadSeed } = await import('./lib/seed.ts')
  const seed = readSeed()
  const dir = arg ? resolve(arg) : mkdtempSync(join(tmpdir(), 'minimill-preview-'))
  checkFolder(dir)
  const meta = join(dir, previewMeta)
  const bin = join(meta, 'bin')
  mkdirSync(bin, { recursive: true })
  writeFileSync(join(meta, 'pid'), String(process.pid))
  symlinkSync(join(repo, 'bin/fakeagent'), join(bin, 'claude-agent-acp'))
  copyFileSync(join(repo, 'e2e/fakeagent-rules'), join(dir, '.fakeagent-rules'))

  // From here on this process, git and the daemon all see the preview's
  // home, not yours.
  Object.assign(process.env, {
    HOME: dir,
    XDG_CONFIG_HOME: join(dir, '.config'),
    PATH: `${bin}:${process.env.PATH}`,
    ...seed.env,
  })

  const logFile = join(meta, 'minimill.log')
  const log = createWriteStream(logFile)
  const proc = spawn(join(repo, 'bin/minimill'), ['start', '--no-ui', '--replace', '--addr', '127.0.0.1:0'], {
    stdio: ['ignore', 'pipe', 'pipe'],
    detached: true, // its own process group: Ctrl-C reaches it through stop below
  })
  proc.stdout!.pipe(log)
  proc.stderr!.pipe(log)

  let stopping = false
  const stop = async (code: number) => {
    if (stopping) return
    stopping = true
    await stopDaemon(proc)
    rmSync(dir, { recursive: true, force: true })
    console.log(`Stopped the preview and removed ${dir}`)
    process.exit(code)
  }
  process.on('SIGINT', () => void stop(0))
  process.on('SIGTERM', () => void stop(0))
  proc.on('exit', (c) => {
    if (stopping) return
    console.error(`The preview's Minimill exited (${c}). Its log:\n${tail(logFile)}`)
    void stop(1)
  })

  try {
    const d = await waitForDaemon(proc, join(dir, '.minimill'), 30_000, logFile)
    await loadSeed(seed, d, join(dir, 'work'), (s) => console.log(`seeded ${s}`))
    console.log(`\nMinimill preview: ${d.url}/?token=${d.token}`)
    console.log(`Folder (its HOME): ${dir}`)
    console.log(`Stop it with Ctrl-C, or: make preview-stop DIR=${dir}`)
  } catch (e) {
    console.error(`The preview didn't start: ${(e as Error).message}\nMinimill's log:\n${tail(logFile)}`)
    await stop(1)
  }
}

function tail(file: string): string {
  try {
    return readFileSync(file, 'utf8').split('\n').slice(-30).join('\n')
  } catch {
    return '(no log)'
  }
}

async function stopDaemon(proc: ChildProcess) {
  if (proc.exitCode !== null || proc.signalCode !== null) return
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
