import { describe, expect, it } from 'vitest'
import { includesProject, isProjectPage, pickProject, projectID, projectName } from './project'

const projects = [
  { id: 'prj_api', name: 'api', path: '/w/api' },
  { id: 'prj_web', name: 'web', path: '/w/web' },
  { id: 'prj_gone', name: 'gone', path: '/w/gone', broken: 'the folder is gone' },
]

describe('pickProject', () => {
  it('takes the project the link names, by id', () => {
    expect(pickProject('prj_web', 'prj_api', projects)).toBe('prj_web')
  })
  it('finds one a link or memory from before ids names by name', () => {
    expect(pickProject('web', '', projects)).toBe('prj_web')
    expect(pickProject('', 'web', projects)).toBe('prj_web')
  })
  it('falls back to the current project, then the first usable one', () => {
    expect(pickProject('', 'prj_web', projects)).toBe('prj_web')
    expect(pickProject('nope', 'also-nope', projects)).toBe('prj_api')
    expect(pickProject('', '', [])).toBe('')
  })
  it('skips a project whose folder moved, except where it can be fixed', () => {
    expect(pickProject('prj_gone', 'prj_web', projects)).toBe('prj_web')
    expect(pickProject('prj_gone', 'prj_web', projects, true)).toBe('prj_gone')
  })
})

describe('projectName and projectID', () => {
  it('shows a project by its name', () => {
    expect(projectName('prj_web', projects)).toBe('web')
    expect(projectID('web', projects)).toBe('prj_web')
  })
  it('keeps what a removed project was named by', () => {
    expect(projectName('old-name', projects)).toBe('old-name')
    expect(projectName(undefined, projects)).toBe('')
    expect(projectID('old-name', projects)).toBe('old-name')
  })
})

describe('isProjectPage', () => {
  it('is the pages about one project', () => {
    expect(isProjectPage('/settings')).toBe(true)
    expect(isProjectPage('/workflows')).toBe(true)
    expect(isProjectPage('/runs')).toBe(false)
    expect(isProjectPage('/workflows/edit')).toBe(true)
    expect(isProjectPage('/agents/edit')).toBe(true)
    expect(isProjectPage('/connectors')).toBe(true)
    expect(isProjectPage('/connectors/github')).toBe(true)
    expect(isProjectPage('/')).toBe(false)
    expect(isProjectPage('/projects')).toBe(false)
  })
})

describe('includesProject', () => {
  it('finds a project in refs by name or id', () => {
    expect(includesProject(['web'], 'prj_web', projects)).toBe(true)
    expect(includesProject(['prj_web'], 'prj_web', projects)).toBe(true)
    expect(includesProject(['api', 'gone'], 'prj_web', projects)).toBe(false)
    expect(includesProject([], 'prj_web', projects)).toBe(false)
  })
})
