// A JSON schema as rows of a table: an event's payload, or an action's
// input or output, on the connector page. Objects and lists of objects
// open into their fields (failed[].name), so nothing is hidden behind a
// type name.
import type { JsonSchema } from './api'

export interface SchemaRow {
  /** Where the field is: name, parent.name, list[].name, map.*. */
  path: string
  /** How deep it sits, for indenting. */
  depth: number
  type: string
  required: boolean
  description?: string
  /** The values it may take, when the schema lists them. */
  values?: string[]
}

/** A type in words: text, number, true/false, list of text, map of text. */
export function typeWords(s: JsonSchema | undefined): string {
  if (!s) return 'value'
  switch (s.type) {
    case 'string':
      return 'text'
    case 'integer':
    case 'number':
      return 'number'
    case 'boolean':
      return 'true/false'
    case 'array':
      return `list of ${s.items?.type === 'object' ? 'objects' : typeWords(s.items)}`
    case 'object':
      return typeof s.additionalProperties === 'object' && !s.properties ? `map of ${typeWords(s.additionalProperties)}` : 'object'
    default:
      return s.type ?? 'value'
  }
}

/** A schema's fields, in its order, each followed by the fields inside it. */
export function schemaRows(schema: JsonSchema | undefined, prefix = '', depth = 0): SchemaRow[] {
  const rows: SchemaRow[] = []
  const required = new Set(schema?.required ?? [])
  for (const [name, s] of Object.entries(schema?.properties ?? {})) {
    const path = prefix + name
    const enumOf = s.enum ?? (s.type === 'array' ? s.items?.enum : undefined) ??
      (typeof s.additionalProperties === 'object' ? s.additionalProperties.enum : undefined)
    rows.push({ path, depth, type: typeWords(s), required: required.has(name), description: s.description, values: enumOf?.map(String) })
    if (s.type === 'object' && s.properties) rows.push(...schemaRows(s, `${path}.`, depth + 1))
    if (s.type === 'array' && s.items?.type === 'object') rows.push(...schemaRows(s.items, `${path}[].`, depth + 1))
  }
  return rows
}

/** A made-up value that fits the schema, for an example: the first allowed
 * value when it lists them, else "text", 0 or false; one item in a list,
 * one entry in a map. */
export function exampleFrom(s: JsonSchema | undefined): unknown {
  if (!s) return null
  if (s.enum?.length) return s.enum[0]
  switch (s.type) {
    case 'string':
      return 'text'
    case 'integer':
    case 'number':
      return 0
    case 'boolean':
      return false
    case 'array':
      return [exampleFrom(s.items)]
    case 'object': {
      if (!s.properties && typeof s.additionalProperties === 'object') return { name: exampleFrom(s.additionalProperties) }
      const out: Record<string, unknown> = {}
      for (const [k, v] of Object.entries(s.properties ?? {})) out[k] = exampleFrom(v)
      return out
    }
    default:
      return null
  }
}
