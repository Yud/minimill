// Files a run created, such as screenshots or a report:
// which viewer shows each type.

/** How the GUI shows a file. download: it has no viewer, only a download link. */
export type FileViewer = 'image' | 'video' | 'csv' | 'markdown' | 'text' | 'download'

const viewers: Record<string, FileViewer> = {
  'image/png': 'image',
  'image/jpeg': 'image',
  'image/gif': 'image',
  'image/webp': 'image',
  'video/mp4': 'video',
  'video/webm': 'video',
  'text/csv': 'csv',
  'text/markdown': 'markdown',
  'text/plain': 'text',
  'application/json': 'text',
}

/** The viewer for a MIME type. Anything else, HTML and SVG included, only downloads. */
export function fileViewer(type: string): FileViewer {
  return viewers[(type.split(';')[0] ?? '').trim().toLowerCase()] ?? 'download'
}

/** A size in bytes, readable: "512 B", "1.5 KB", "12.3 MB". */
export function fileSize(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

/** The most rows the CSV viewer shows; the rest is in the download. */
export const csvMaxRows = 1000

/**
 * Parses CSV (RFC 4180: quoted fields, "" for a quote, line breaks in
 * quotes) into rows, up to max. more says rows were left out.
 */
export function parseCSV(text: string, max = csvMaxRows): { rows: string[][]; more: boolean } {
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let quoted = false
  let i = 0
  const endRow = () => {
    row.push(field)
    rows.push(row)
    row = []
    field = ''
  }
  while (i < text.length) {
    const c = text[i]
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') {
        field += '"'
        i += 2
        continue
      }
      if (c === '"') quoted = false
      else field += c
      i++
      continue
    }
    if (c === '"' && field === '') quoted = true
    else if (c === ',') {
      row.push(field)
      field = ''
    } else if (c === '\n' || c === '\r') {
      if (c === '\r' && text[i + 1] === '\n') i++
      endRow()
      if (rows.length > max) return { rows: rows.slice(0, max), more: true }
    } else field += c
    i++
  }
  if (field !== '' || row.length) endRow()
  return { rows: rows.slice(0, max), more: rows.length > max }
}
