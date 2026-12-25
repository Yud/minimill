import { describe, expect, it } from 'vitest'
import { fileSize, fileViewer, parseCSV } from './files'

describe('fileViewer', () => {
  it('shows images, videos, CSV, Markdown and text', () => {
    expect(fileViewer('image/png')).toBe('image')
    expect(fileViewer('image/webp')).toBe('image')
    expect(fileViewer('video/mp4')).toBe('video')
    expect(fileViewer('text/csv; charset=utf-8')).toBe('csv')
    expect(fileViewer('text/markdown; charset=utf-8')).toBe('markdown')
    expect(fileViewer('text/plain; charset=utf-8')).toBe('text')
    expect(fileViewer('application/json')).toBe('text')
  })
  it('only downloads HTML, SVG and anything else', () => {
    expect(fileViewer('text/html; charset=utf-8')).toBe('download')
    expect(fileViewer('image/svg+xml')).toBe('download')
    expect(fileViewer('text/xml; charset=utf-8')).toBe('download')
    expect(fileViewer('application/octet-stream')).toBe('download')
  })
})

describe('fileSize', () => {
  it('reads in the largest unit', () => {
    expect(fileSize(512)).toBe('512 B')
    expect(fileSize(1536)).toBe('1.5 KB')
    expect(fileSize(200 * 1024 * 1024)).toBe('200 MB')
  })
})

describe('parseCSV', () => {
  it('reads quoted fields', () => {
    expect(parseCSV('a,b\n"1,2","say ""hi"""\r\n"line\nbreak",\n').rows).toEqual([
      ['a', 'b'],
      ['1,2', 'say "hi"'],
      ['line\nbreak', ''],
    ])
  })
  it('stops at max rows', () => {
    expect(parseCSV('1\n2\n3\n4\n', 2)).toEqual({ rows: [['1'], ['2']], more: true })
    expect(parseCSV('1\n2', 2)).toEqual({ rows: [['1'], ['2']], more: false })
  })
})
