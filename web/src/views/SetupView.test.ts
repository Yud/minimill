import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { currentProject, rememberProjects } from '../project'
import AddProjectDialog from '../components/AddProjectDialog.vue'
import SetupView from './SetupView.vue'

it('replaces the project you just added when you choose a different one', async () => {
  const wrong = { id: 'prj_wrong', name: 'wrong', path: '/work/wrong' }
  const right = { id: 'prj_right', name: 'right', path: '/work/right' }
  const previous = currentProject.value
  let projects: (typeof wrong)[] = []
  const removed: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === 'DELETE') {
      removed.push(url)
      projects = projects.filter((p) => url !== `/api/projects/${p.id}`)
      return new Response(null, { status: 204 })
    }
    if (url === '/api/projects') return Response.json(projects)
    if (url === '/api/setup') return Response.json({ runtimes: [{ name: 'claude-code' }], runtime: 'claude-code', projects: projects.length, ready: false })
    if (url === '/api/pick-folder') return Response.json({ available: false })
    if (url.endsWith('/settings')) return Response.json({ settings: {}, hash: '' })
    if (url === '/api/connector-kinds') return Response.json({ connectors: [], interfaces: [] })
    return Response.json([])
  }))
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/setup', component: SetupView }, { path: '/', component: { template: '<p />' } }] })
  await router.push('/setup')
  const w = mount(SetupView, { global: { plugins: [router] } })
  const button = (text: string) => w.findAll('button').find((b) => b.text() === text)
  const add = async (p: typeof wrong) => {
    projects = [...projects, p]
    w.getComponent(AddProjectDialog).vm.$emit('added', p)
    await flushPromises()
  }

  try {
    await flushPromises()
    expect(button('Add a project')).toBeTruthy()
    await add(wrong)
    await button('Back')!.trigger('click')
    expect(w.get('.picked').text()).toContain('/work/wrong')
    expect(w.find('[role="radio"]').exists()).toBe(false)
    expect(button('Add a project')).toBeUndefined()
    expect(button('Choose a different project')).toBeTruthy()

    await add(right)
    expect(removed).toEqual(['/api/projects/prj_wrong'])
    await button('Back')!.trigger('click')
    expect(w.get('.picked').text()).toContain('/work/right')
  } finally {
    w.unmount()
    currentProject.value = previous
    rememberProjects([])
    vi.unstubAllGlobals()
  }
})
