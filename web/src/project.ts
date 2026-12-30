// The project you're working on: chosen in the sidebar's switcher, or in a
// page's own picker, and remembered in this browser. Pages about one
// project (Settings, Workflows, Agents, Connectors, Start a run) open on it
// unless their link names another (?project=). Home, Runs and Projects are
// about every project and don't follow it.
//
// Projects are named by id (prj_…) here, in links and to the API, so a
// rename changes nothing but what's shown. A link or memory from before,
// which names one by name, still finds it.
import { ref } from 'vue'
import type { Project } from './api'

// The key the chief used for its own default project: one memory, not two.
const key = 'minimill-chief-project'

function read(): string {
  try {
    return localStorage.getItem(key) ?? ''
  } catch {
    return '' // private mode: it's only a default
  }
}

export const currentProject = ref(read())

export function setCurrentProject(id: string) {
  if (!id || id === currentProject.value) return
  currentProject.value = id
  try {
    localStorage.setItem(key, id)
  } catch {
    // private mode: it's only a default
  }
}

/** The projects as last loaded (loadProjects), for showing their names. */
export const knownProjects = ref<Project[]>([])

/** Keeps the projects for projectName; pages that load them call it. */
export function rememberProjects(projects: Project[]) {
  knownProjects.value = projects
}

/** The id of the project a ref (an id, or a name from before ids) names; the ref itself if none does. */
export function projectID(ref: string, projects: Project[] = knownProjects.value): string {
  return projects.find((p) => p.id === ref || p.name === ref)?.id ?? ref
}

/** A project's name, from its id; what a run of a removed project was named by otherwise. */
export function projectName(ref: string | undefined, projects: Project[] = knownProjects.value): string {
  if (!ref) return ''
  return projects.find((p) => p.id === ref || p.name === ref)?.name ?? ref
}

/**
 * The project a page opens on: the one its link names, else the current
 * one, else the first usable. A project whose folder moved ("broken") is
 * usable only where it can be fixed (allowBroken: Settings).
 */
export function pickProject(fromLink: string, current: string, projects: Project[], allowBroken = false): string {
  const usable = projects.filter((p) => allowBroken || !p.broken)
  for (const ref of [fromLink, current]) {
    const p = usable.find((p) => ref && (p.id === ref || p.name === ref))
    if (p) return p.id
  }
  return usable[0]?.id ?? ''
}

/**
 * The project a page starts on, before it has loaded the projects: from
 * the ones known already. A link to one not known yet stays as it is.
 */
export function startProject(fromLink: unknown): string {
  const link = typeof fromLink === 'string' ? fromLink : ''
  const known = knownProjects.value
  if (!known.length || (link && !known.some((p) => p.id === link || p.name === link))) return link
  return pickProject(link, currentProject.value, known)
}

/** Pages about one project, which the switcher reloads on the project you choose. */
export const projectPages = ['/settings', '/workflows', '/workflows/edit', '/agents', '/agents/edit', '/connectors', '/start']

export function isProjectPage(path: string): boolean {
  return projectPages.includes(path) || path.startsWith('/connectors/')
}

/** Whether a list of project refs (ids, or names as connector summaries give them) holds a project. */
export function includesProject(refs: string[], project: string, projects: Project[] = knownProjects.value): boolean {
  return refs.some((r) => projectID(r, projects) === project)
}
