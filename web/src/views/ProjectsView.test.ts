import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import ProjectSwitcher from '../components/ProjectSwitcher.vue'
import { currentProject, rememberProjects } from '../project'
import ProjectsView from './ProjectsView.vue'

it('updates the sidebar as soon as the project is renamed', async () => {
  const project = { id: 'prj_app', name: 'App', path: '/work/app' }
  const previous = currentProject.value
  currentProject.value = project.id
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url === '/api/projects') return Response.json([project])
    if (url === '/api/projects/prj_app/rename') return Response.json({ ...project, name: 'Renamed' })
    if (url === '/api/triggers') return Response.json({ triggers: [] })
    return Response.json([])
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/projects', component: ProjectsView }],
  })
  await router.push('/projects')
  const w = mount({
    components: { ProjectSwitcher, ProjectsView },
    template: '<ProjectSwitcher /><ProjectsView />',
  }, { global: { plugins: [router] } })

  try {
    await flushPromises()
    expect(w.get('[aria-label="Switch project"]').text()).toBe('App')
    expect(w.get('.badge').text()).toBe('Current')
    await w.get('[aria-label="Rename App"]').trigger('click')
    await w.get('[aria-label="New name for App"]').setValue('Renamed')
    await w.get('form.rename').trigger('submit')
    await flushPromises()
    expect(w.get('[aria-label="Switch project"]').text()).toBe('Renamed')
    expect(w.get('.project .name').text()).toBe('Renamed')
  } finally {
    w.unmount()
    currentProject.value = previous
    rememberProjects([])
    vi.unstubAllGlobals()
  }
})
