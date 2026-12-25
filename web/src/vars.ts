// A workflow var in a text field on the start form: text as it is (no
// JSON quotes), numbers and booleans as written, anything else as JSON.
// What you type is read back as the kind of value the default is.

/** The text a var's value shows as. */
export function varText(v: unknown): string {
  if (typeof v === 'string') return v
  if (v === undefined) return ''
  return typeof v === 'number' || typeof v === 'boolean' ? String(v) : JSON.stringify(v)
}

/** What you typed, as the kind of value the default is. */
export function varValue(text: string, def: unknown): unknown {
  if (typeof def === 'string') return text
  const t = text.trim()
  if (typeof def === 'number') {
    const n = Number(t)
    return t !== '' && Number.isFinite(n) ? n : text
  }
  if (typeof def === 'boolean') return t === 'true' ? true : t === 'false' ? false : text
  try {
    return JSON.parse(t)
  } catch {
    return text
  }
}
