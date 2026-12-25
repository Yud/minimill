import { describe, expect, it } from 'vitest'
import { badPath, changed, fileLabel, isYAML, languageOf, newWorkflowYAML, placeProblems, renamed, shortWhere } from './workflowEditor'

const files = [
  { path: 'workflow.yaml', content: 'name: fix\n' },
  { path: 'prompts/fix.md', content: 'Fix it.' },
]

describe('workflow editor', () => {
  it('picks a language by extension', () => {
    expect(languageOf('workflow.yaml')).toBe('yaml')
    expect(languageOf('prompts/a.md')).toBe('markdown')
    expect(languageOf('schemas/out.json')).toBe('json')
    expect(languageOf('notes.txt')).toBe('text')
  })

  it("places problems in the folder's files, and leaves others' alone", () => {
    const placed = placeProblems(
      [
        { File: '/w/.minimill/workflows/fix/workflow.yaml', Line: 4, Message: 'a step needs an id' },
        { File: '/w/.minimill/workflows/fix/prompts/fix.md', Line: 0, Message: 'bad template' },
        { File: '/home/.minimill/workflows/test-loop/workflow.yaml', Line: 2, Message: 'in a child' },
        { Field: 'files', Message: 'needs a workflow.yaml' },
      ],
      'fix',
      files,
    )
    expect(placed.map((p) => [p.path, p.line])).toEqual([
      ['workflow.yaml', 4],
      ['prompts/fix.md', undefined],
      [undefined, undefined],
      [undefined, undefined],
    ])
    expect(shortWhere(placed[2]!.problem)).toBe('workflows/test-loop/workflow.yaml:2')
  })

  it('names a new workflow and a copy', () => {
    expect(newWorkflowYAML('hello')).toMatch(/^name: hello\n/)
    expect(renamed('# top\nname: fix\nsteps: []\n', 'fix-copy')).toBe('# top\nname: fix-copy\nsteps: []\n')
    expect(renamed('steps: []\n', 'x')).toBe('name: x\nsteps: []\n')
  })

  it('checks a new file path', () => {
    expect(badPath('prompts/new.md', files)).toBeUndefined()
    expect(badPath('', files)).toBeTruthy()
    expect(badPath('../x.md', files)).toBeTruthy()
    expect(badPath('/x.md', files)).toBeTruthy()
    expect(badPath('prompts/fix.md', files)).toMatch(/already/)
    expect(badPath('prompts', files)).toMatch(/clashes/)
    expect(badPath('workflow.yaml/x', files)).toMatch(/clashes/)
  })

  it('tells changed files', () => {
    expect(changed(files, files.map((f) => ({ ...f })))).toBe(false)
    expect(changed(files, [files[0]!, { ...files[1]!, content: 'x' }])).toBe(true)
    expect(changed(files, [files[0]!])).toBe(true)
  })
})

describe('isYAML', () => {
  it('keeps YAML files, not prompts or schemas', () => {
    expect(['workflow.yaml', 'steps.yml', 'prompts/implement.md', 'implement.json'].filter(isYAML)).toEqual(['workflow.yaml', 'steps.yml'])
  })
})

describe('fileLabel', () => {
  it('shows the full path, home as ~ and a long middle cut', () => {
    expect(fileLabel('/Users/someone/work/app/.minimill/workflows/ship', 'workflow.yaml')).toBe('~/…/workflows/ship/workflow.yaml')
    expect(fileLabel('/home/someone/x/ship', 'workflow.yaml')).toBe('~/x/ship/workflow.yaml')
    expect(fileLabel('/opt/a/b/c/workflows/ship', 'workflow.yaml')).toBe('/…/workflows/ship/workflow.yaml')
  })
  it('is the path in the folder before it is saved', () => {
    expect(fileLabel('', 'workflow.yaml')).toBe('workflow.yaml')
  })
})
