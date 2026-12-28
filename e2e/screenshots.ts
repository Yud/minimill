import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import type { Page } from '@playwright/test'
import { withPreview } from './preview.ts'
import { parseList, writeResults, writeUnique, type Result, type Screenshot, type Step } from './lib/screenshots.ts'

const out = fileURLToPath(new URL('./out/screenshots/', import.meta.url))
const timeout = 5_000

async function act(page: Page, step: Step) {
  const { target } = step
  const locator = 'label' in target
    ? page.getByLabel(target.label, { exact: true })
    : page.getByRole(target.role, { name: target.name, exact: true })
  switch (step.action) {
    case 'click':
      await locator.click()
      break
    case 'wait':
      await locator.waitFor({ state: 'visible' })
      break
    case 'fill':
      await locator.fill(step.value)
      break
    case 'select': {
      const deadline = Date.now() + timeout
      const remaining = () => Math.max(1, deadline - Date.now())
      const native = await locator.evaluate((element) => element.tagName === 'SELECT', undefined, { timeout })
      if (native) {
        await locator.selectOption({ label: step.value }, { timeout: remaining() })
      } else {
        await locator.click({ timeout: remaining() })
        await page.getByRole('option', { name: step.value, exact: true }).click({ timeout: remaining() })
      }
      break
    }
  }
}

async function capture(page: Page, url: string, entry: Screenshot): Promise<Result> {
  const save = async (title: string) => writeUnique(out, title, 'png',
    await page.screenshot({ fullPage: true, animations: 'disabled', timeout }))

  let error = `Could not open ${entry.path}`
  try {
    const response = await page.goto(url + entry.path, { waitUntil: 'domcontentloaded' })
    if (!response?.ok()) throw new Error()
    for (const [index, step] of entry.steps.entries()) {
      const target = 'label' in step.target ? `label ${JSON.stringify(step.target.label)}`
        : `${step.target.role} named ${JSON.stringify(step.target.name)}`
      error = step.action === 'select'
        ? `Step ${index + 1} could not select option ${JSON.stringify(step.value)} in ${target}`
        : `Step ${index + 1} could not ${step.action} ${target}`
      await act(page, step)
    }
    error = 'Could not save the screenshot'
    return { title: entry.title, status: 'passed', file: await save(entry.title) }
  } catch {
    const file = await save(`${entry.title} failed`).catch(() => undefined)
    const snapshot = await page.locator('body').ariaSnapshot({ timeout }).catch(() => '')
    const controls = Array.from(snapshot.matchAll(
      /^\s*- ((?:button|textbox|searchbox|combobox|listbox|checkbox|radio|spinbutton|switch|slider|option)(?: "(?:\\.|[^"\\])*")?)(?=\s|:|$)/gm,
    ), (match) => match[1]!)
    return { title: entry.title, status: 'failed', error, controls: [...new Set(controls)], file }
  }
}

async function main() {
  const list = process.argv[2]
  if (!list) throw new Error('Usage: make screenshots LIST=<file>')
  const entries = parseList(readFileSync(list, 'utf8'))
  execFileSync('make', ['--no-print-directory', 'preview-build'], {
    cwd: fileURLToPath(new URL('../', import.meta.url)),
    stdio: 'inherit',
  })
  // Protocol debug logs can include the authentication cookie.
  delete process.env.DEBUG
  delete process.env.PWDEBUG
  const { chromium } = await import('@playwright/test')
  mkdirSync(out, { recursive: true })
  const results: Result[] = []
  const browser = await chromium.launch({
    timeout,
    handleSIGINT: false,
    handleSIGTERM: false,
    handleSIGHUP: false,
  })
  try {
    await withPreview(undefined, async ({ url, token }) => {
      for (const entry of entries) {
        const context = await browser.newContext({ viewport: { width: 1440, height: 900 } })
        try {
          await context.addCookies([{ name: 'minimill_token', value: token, url, httpOnly: true, sameSite: 'Strict' }])
          const page = await context.newPage()
          page.setDefaultTimeout(timeout)
          const result = await capture(page, url, entry)
          // Keep the preview credential out of all textual output.
          results.push(JSON.parse(JSON.stringify(result).replaceAll(token, '[redacted]')) as Result)
        } finally {
          await context.close()
        }
      }
    })
  } catch {
    throw new Error('Could not start or finish the screenshot preview.')
  } finally {
    await browser.close()
    if (results.length) {
      for (const result of results) {
        const title = JSON.stringify(result.title).replace(/[\u007f-\u009f\u2028\u2029]/g,
          (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, '0')}`)
        if (result.status === 'passed') console.log(`PASS ${title}: ${result.file}`)
        else {
          console.error(`FAIL ${title}: ${result.error}`)
          console.error(`  Buttons and fields: ${result.controls.join(', ') || '(none found)'}`)
          console.error(`  Screenshot: ${result.file ?? '(could not save)'}`)
        }
      }
      const passed = results.filter(({ status }) => status === 'passed').length
      console.log(`${passed} passed, ${results.length - passed} failed. Results: ${out}${writeResults(out, results)}`)
      if (passed !== results.length) process.exitCode = 1
    }
  }
}

try {
  await main()
} catch (error) {
  console.error((error as Error).message)
  process.exitCode = 1
}
