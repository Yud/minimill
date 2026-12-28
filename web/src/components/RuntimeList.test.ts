import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import RuntimeList from './RuntimeList.vue'

afterEach(() => vi.unstubAllGlobals())

const missing = (name: string, command: string) => ({ name, error: `runtime ${name}: ${command} isn't installed or isn't on PATH` })

describe('RuntimeList', () => {
  it('shows and copies the install command of a missing adapter', async () => {
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const install = 'npm install -g some-acp'
    const w = mount(RuntimeList, { props: { runtimes: [{ ...missing('codex', 'codex-acp'), install_command: install }] } })
    expect(w.text()).toContain('needs codex-acp on your PATH')
    expect(w.find('code').text()).toBe(install)
    await w.find('button[aria-label="Copy the install command for codex"]').trigger('click')
    expect(writeText).toHaveBeenCalledWith(install)
  })

  it('shows no install command for a runtime without an adapter, or one that is installed', () => {
    const w = mount(RuntimeList, { props: { runtimes: [missing('grok', 'grok'), { name: 'claude-code' }] } })
    expect(w.text()).toContain('needs grok on your PATH')
    expect(w.text()).not.toContain('Install:')
    expect(w.text()).toContain('Installed')
  })
})
