// Asana's API, for what the test does outside the GUI: create the ticket,
// and delete what runs left behind. The token is E2E_ASANA_TOKEN.
import { runTagPattern } from './stages.ts'

const api = 'https://app.asana.com/api/1.0'

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const token = process.env.E2E_ASANA_TOKEN
  if (!token) throw new Error('E2E_ASANA_TOKEN is not set')
  const r = await fetch(api + path, {
    method,
    headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify({ data: body }),
  })
  if (!r.ok) throw new Error(`Asana ${method} ${path}: ${r.status} ${await r.text()}`)
  return ((await r.json()) as { data: T }).data
}

export type Task = { gid: string; name: string; permalink_url: string; created_at: string }

/** The token's user and its first workspace. */
export async function me(): Promise<{ user: string; workspace: string }> {
  const u = await call<{ gid: string; workspaces: { gid: string }[] }>('GET', '/users/me?opt_fields=gid,workspaces.gid')
  return { user: u.gid, workspace: u.workspaces[0]!.gid }
}

/** The project's gid, by its name. */
export async function projectGid(workspace: string, name: string): Promise<string> {
  const ps = await call<{ gid: string; name: string }[]>('GET', `/projects?workspace=${workspace}&archived=false&opt_fields=name`)
  const p = ps.find((x) => x.name === name)
  if (!p) throw new Error(`no Asana project named ${name}`)
  return p.gid
}

/** Creates a task in the project, assigned to the token's user. */
export async function createTask(project: string, assignee: string, name: string, notes: string): Promise<Task> {
  return call<Task>('POST', '/tasks?opt_fields=name,permalink_url,created_at', { projects: [project], assignee, name, notes })
}

export async function deleteTask(gid: string) {
  await call('DELETE', `/tasks/${gid}`)
}

/** Deletes the project's tasks that carry a run tag and are older than maxAge. */
export async function sweep(project: string, maxAgeMs: number): Promise<string[]> {
  const tasks = await call<Task[]>('GET', `/tasks?project=${project}&opt_fields=name,created_at&limit=100`)
  const old = tasks.filter((t) => runTagPattern.test(t.name) && Date.now() - Date.parse(t.created_at) > maxAgeMs)
  for (const t of old) await deleteTask(t.gid)
  return old.map((t) => t.name)
}
