import { mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import DiffView from './DiffView.vue'

const file = (name: string) => `diff --git a/${name} b/${name}\n--- a/${name}\n+++ b/${name}\n@@ -1 +1 @@\n-old\n+new\n`

afterEach(() => {
  document.body.innerHTML = ''
})

it("a file in the list scrolls to it in its own diff, and leaves the page's address", () => {
  const scrolled: Element[] = []
  Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
    scrolled.push(this)
  })
  const patch = file('a.md') + file('docs/b.md')
  mount(DiffView, { props: { patch }, attachTo: document.body }) // the same files, earlier on the page
  const w = mount(DiffView, { props: { patch }, attachTo: document.body })
  const link = w.findAll('.d2h-file-list a').find((a) => a.text().includes('b.md'))!
  const click = new MouseEvent('click', { bubbles: true, cancelable: true })
  link.element.dispatchEvent(click)
  expect(click.defaultPrevented).toBe(true)
  expect(location.hash).toBe('')
  expect(scrolled).toHaveLength(1)
  expect(w.element.contains(scrolled[0]!)).toBe(true)
  expect(scrolled[0]!.textContent).toContain('b.md')
})
