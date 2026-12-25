import { describe, expect, it } from 'vitest'
import { exampleFrom, schemaRows, typeWords } from './schema'

describe('schemaRows', () => {
  it('lists fields with their type, whether required, and their values', () => {
    const rows = schemaRows({
      type: 'object',
      required: ['repo'],
      properties: {
        repo: { type: 'string', description: 'owner/name' },
        number: { type: 'integer' },
        state: { type: 'string', enum: ['open', 'merged', 'closed'] },
        draft: { type: 'boolean' },
      },
    })
    expect(rows).toEqual([
      { path: 'repo', depth: 0, type: 'text', required: true, description: 'owner/name', values: undefined },
      { path: 'number', depth: 0, type: 'number', required: false, description: undefined, values: undefined },
      { path: 'state', depth: 0, type: 'text', required: false, description: undefined, values: ['open', 'merged', 'closed'] },
      { path: 'draft', depth: 0, type: 'true/false', required: false, description: undefined, values: undefined },
    ])
  })

  it('opens lists of objects and nested objects', () => {
    const rows = schemaRows({
      type: 'object',
      properties: {
        failed: {
          type: 'array',
          items: { type: 'object', required: ['name'], properties: { name: { type: 'string' }, url: { type: 'string' } } },
        },
        author: { type: 'object', properties: { login: { type: 'string' } } },
      },
    })
    expect(rows.map((r) => [r.path, r.depth, r.type, r.required])).toEqual([
      ['failed', 0, 'list of objects', false],
      ['failed[].name', 1, 'text', true],
      ['failed[].url', 1, 'text', false],
      ['author', 0, 'object', false],
      ['author.login', 1, 'text', false],
    ])
  })

  it('names maps and the values of lists and maps', () => {
    const rows = schemaRows({
      type: 'object',
      properties: {
        reviews: { type: 'object', additionalProperties: { type: 'string', enum: ['approved', 'commented'] } },
        labels: { type: 'array', items: { type: 'string' } },
      },
    })
    expect(rows.map((r) => [r.type, r.values])).toEqual([
      ['map of text', ['approved', 'commented']],
      ['list of text', undefined],
    ])
  })

  it('is empty without a schema', () => {
    expect(schemaRows(undefined)).toEqual([])
    expect(typeWords(undefined)).toBe('value')
  })
})

describe('exampleFrom', () => {
  it('fills each field with a value of its type', () => {
    expect(
      exampleFrom({
        type: 'object',
        properties: {
          repo: { type: 'string' },
          number: { type: 'integer' },
          draft: { type: 'boolean' },
          state: { type: 'string', enum: ['open', 'closed'] },
          failed: { type: 'array', items: { type: 'string' } },
          reviews: { type: 'object', additionalProperties: { type: 'string', enum: ['approved'] } },
        },
      }),
    ).toEqual({ repo: 'text', number: 0, draft: false, state: 'open', failed: ['text'], reviews: { name: 'approved' } })
  })
})
