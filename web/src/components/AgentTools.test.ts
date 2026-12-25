import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { AgentToolGroup } from '../api'
import AgentTools from './AgentTools.vue'

const groups: AgentToolGroup[] = [
  { id: 'linear', label: 'Linear', tools: ['linear_issue_get'] },
  { id: 'notion', label: 'Notion', parts: [{ id: 'read', label: 'Read', tools: ['notion_page_get'] }, { id: 'write', label: 'Write', tools: ['notion_page_update'] }] },
]
function show(disabled: string[] = []) {
  const w = mount(AgentTools, {
    props: { groups, externalHelp: '', external: true, disabled, 'onUpdate:disabled': (v: string[]) => w.setProps({ disabled: v }) },
  })
  return w
}

describe('AgentTools', () => {
  it('starts closed, and opens when the name is clicked', async () => {
    const w = show()
    expect(w.text()).not.toContain('linear_issue_get')
    await w.findAll('.trigger')[0]!.trigger('click')
    expect(w.text()).toContain('linear_issue_get')
    expect(w.props('disabled')).toEqual([])
  })
  it('opens when turned on, closes when turned off', async () => {
    const w = show(['notion'])
    await w.find('[aria-label="Notion"]').trigger('click')
    expect(w.props('disabled')).toEqual([])
    expect(w.text()).toContain('notion_page_update')
    await w.find('[aria-label="Notion"]').trigger('click')
    expect(w.props('disabled')).toEqual(['notion'])
    expect(w.text()).not.toContain('notion_page_update')
  })
  it('turns one part off and says so on the closed row', async () => {
    const w = show()
    await w.findAll('.trigger')[1]!.trigger('click')
    await w.find('[aria-label="Notion: Write"]').trigger('click')
    expect(w.props('disabled')).toEqual(['notion.write'])
    expect(w.findAll('.trigger')[1]!.text()).toContain('1 of 2 on')
  })
})
