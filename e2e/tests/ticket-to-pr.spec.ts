// The e2e flow, one stage per test, in order. Stages 6–9
// give each test app a ticket at the same time, and follow both runs.
// They need E2E_ASANA_TOKEN, E2E_GITHUB_TOKEN and E2E_GITLAB_TOKEN:
// sandbox-1 is on GitHub, sandbox-2 on GitLab, and each project gets both
// connectors, so Minimill must pick the code host from the repo's remote.
// Without them they're skipped.
import { expect, test, type BrowserContext, type Page } from '@playwright/test'
import { existsSync } from 'node:fs'
import { basename } from 'node:path'
import * as asana from '../lib/asana.ts'
import { appNames, hosting, owner, prepareApps, previewURL, type CodeHost } from '../lib/apps.ts'
import * as github from '../lib/github.ts'
import * as gitlab from '../lib/gitlab.ts'
import { keepState, minimillDir, start, stop, type Daemon } from '../lib/minimill.ts'
import { leftoverAge, runTag, timeouts } from '../lib/stages.ts'

test.describe.configure({ mode: 'serial' })

let daemon: Daemon | undefined
let page: Page
let apps: string[] = []
const errors: string[] = []

/** One ticket per app, each asking for its own colour. */
type Ticket = { app: string; host: CodeHost; repo: string; colour: string; name: string; task?: asana.Task; run?: Page }
const tickets: Ticket[] = appNames.map((app, i) => {
  const colour = ['red', 'purple'][i]!
  return { app, ...hosting[app], colour, name: `Make the main button ${colour} in ${app} [${runTag}]` }
})
/** The API helpers for a ticket's code host. */
const hostOf = (t: Ticket) => (t.host === 'gitlab' ? gitlab : github)

// The fake agent runs the lines it recognizes (internal/agents/testdata/fakeagent);
// a person reading the ticket sees what it asks for.
function notes(t: Ticket): string {
  return [
    `Make the main button ${t.colour}.`,
    '',
    `write style.css .main-button { background: ${t.colour}; color: white; border: none; border-radius: 6px; padding: 10px 20px; font-size: 16px; }`,
    `call set_output {"changed": true, "summary": "Made the main button ${t.colour}."}`,
  ].join('\n')
}

const live = !!process.env.E2E_ASANA_TOKEN && !!process.env.E2E_GITHUB_TOKEN && !!process.env.E2E_GITLAB_TOKEN && process.env.E2E_LOCAL_APPS !== '1'
const needsLive = 'needs E2E_ASANA_TOKEN, E2E_GITHUB_TOKEN, E2E_GITLAB_TOKEN and the apps from GitHub and GitLab'

/** A page whose console errors are collected and whose failed API calls are logged. */
async function watchedPage(context: BrowserContext): Promise<Page> {
  const p = await context.newPage()
  p.on('console', (m) => m.type() === 'error' && errors.push(m.text()))
  p.on('pageerror', (e) => errors.push(e.message))
  // A failed API call's answer, for the log: the trace doesn't keep bodies.
  p.on('response', async (r) => {
    if (r.url().includes('/api/') && r.status() >= 400) {
      console.log(`API ${r.request().method()} ${new URL(r.url()).pathname} → ${r.status()}: ${(await r.text().catch(() => '')).slice(0, 2000)}`)
    }
  })
  return p
}

test.beforeAll(async ({ browser }) => {
  console.log(`run tag: ${runTag}`)
  page = await watchedPage(await browser.newContext({ viewport: { width: 1280, height: 860 } }))
})

// Stage 11, cleanup: runs whatever happened before.
test.afterAll(async () => {
  keepState()
  if (daemon) stop()
  if (!live) return
  for (const t of tickets) {
    for (const pr of await hostOf(t).findPRs(t.repo, runTag)) await hostOf(t).closePR(t.repo, pr)
    if (t.task) await asana.deleteTask(t.task.gid)
  }
})

test('1. a fresh container', async () => {
  expect(existsSync(minimillDir), '~/.minimill exists before the first start').toBe(false)
  // What earlier runs that crashed left behind.
  if (live) {
    const { workspace } = await asana.me()
    for (const t of tickets) {
      const swept = [...(await asana.sweep(await asana.projectGid(workspace, t.app), leftoverAge)), ...(await hostOf(t).sweep(t.repo, leftoverAge))]
      if (swept.length) console.log(`deleted leftovers in ${t.app}: ${swept.join('; ')}`)
    }
  }
})

test('2. the test apps', () => {
  apps = prepareApps()
  expect(apps).toHaveLength(2)
})

test('3. minimill start', async () => {
  test.setTimeout(timeouts.start)
  daemon = await start()
  // A first visit goes to setup.
  await page.goto(`${daemon.url}/?token=${daemon.token}`)
  await page.waitForURL('**/setup')
  await expect(page.getByRole('heading', { name: 'Set up Minimill' })).toBeVisible()
})

/**
 * The setup wizard's agent and repo steps for a project just added: the
 * fake agent's runtime, then the commits' identity (the container's git
 * has none, so it's required) and the test command found in package.json.
 */
async function agentAndRepo(app: string) {
  await expect(page.getByText(`Which agent runtime should ${app} use?`)).toBeVisible()
  const claude = page.locator('.status-row', { hasText: 'claude-code' })
  await expect(claude.getByText('installed')).toBeVisible()
  await claude.getByRole('button', { name: 'Test' }).click()
  await expect(claude.getByText('works: it opened a session')).toBeVisible({ timeout: 20_000 })
  await page.getByRole('button', { name: 'Next' }).click()

  await expect(page.getByText(`Who should ${app}'s commits come from?`)).toBeVisible()
  await expect(page.getByText('Git has no name and email for this checkout')).toBeVisible()
  const next = page.getByRole('button', { name: 'Next' })
  await expect(next).toBeDisabled()
  await page.locator('label.field', { hasText: /^Name/ }).locator('input').fill('Minimill e2e')
  await page.locator('label.field', { hasText: /^Email/ }).locator('input').fill(`${owner || 'e2e'}@users.noreply.github.com`)
  await expect(page.locator('label.field', { hasText: 'Test command' }).locator('input')).toHaveValue('npm test')
  await next.click()
}

/** What ticket-to-pr is called in an app's project: an import ends with the project's name. */
const starter = (app: string) => `ticket-to-pr-${app}`

async function importStarterWorkflow(app: string) {
  await page.getByRole('button', { name: 'Import ticket-to-pr', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Import ticket-to-pr' })
  await expect(dialog.getByLabel('Save as')).toHaveValue(starter(app))
  await dialog.getByRole('button', { name: 'Import', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('button', { name: 'Import ticket-to-pr', exact: true })).toBeHidden()
}

test('4. setup: the first project, its agent, GitHub', async () => {
  test.setTimeout(timeouts.setup)
  const first = apps[0]!

  // Step 1: the project.
  await page.getByRole('button', { name: 'Add a project' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('textbox', { name: 'Folder', exact: true }).fill(first)
  await dialog.getByRole('button', { name: 'Add project' }).click()

  // Steps 2 and 3: the agent runtime (the fake agent, as
  // claude-agent-acp), the commits' identity and the test command.
  await agentAndRepo(basename(first))

  // Step 4: connectors. GitHub only when there's a token to test it with.
  await expect(page.getByText('Connect your tools')).toBeVisible()
  await importStarterWorkflow(basename(first))
  if (!process.env.E2E_GITHUB_TOKEN) {
    await page.getByRole('button', { name: 'Finish without connectors' }).click()
  } else {
    await page.getByRole('checkbox', { name: 'GitHub' }).check()
    // A token kept elsewhere: here, the daemon's environment. The token
    // steps are shown for the default choice.
    const card = page.locator('.connector', { hasText: 'GitHub' })
    await expect(card.getByText('How to generate a token')).toBeVisible()
    await card.getByRole('radio', { name: 'I keep the token somewhere else' }).click()
    await card.getByRole('combobox', { name: 'Kept in' }).click()
    await page.getByRole('option', { name: 'An environment variable', exact: true }).click()
    await expect(card.getByText('Format: env://<NAME>')).toBeVisible()
    await card.locator('label.field', { hasText: 'Where Minimill finds the token' }).locator('input').fill('env://E2E_GITHUB_TOKEN')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved. Test them above.')).toBeVisible()
    const github = page.locator('.connector', { hasText: 'GitHub' })
    await github.getByRole('button', { name: 'Test' }).click()
    await expect(github.getByText(/^Connected( as .+)?\.$/)).toBeVisible({ timeout: 20_000 })
    await page.getByRole('button', { name: 'Finish' }).click()
  }
  await page.waitForURL((u) => u.pathname === '/')
})

test('5. the second project, from the Projects page', async () => {
  test.setTimeout(timeouts.projects)
  const second = apps[1]!
  await page.getByRole('link', { name: 'Projects', exact: true }).click()
  await page.waitForURL('**/projects')
  await page.getByRole('button', { name: 'Add project' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('textbox', { name: 'Folder', exact: true }).fill(second)
  await dialog.getByRole('button', { name: 'Add project' }).click()
  await expect(dialog).toBeHidden()

  // A new project goes through the same setup, from its second step.
  await page.waitForURL((u) => u.pathname === '/setup')
  await expect(page.getByRole('heading', { name: `Set up ${basename(second)}` })).toBeVisible()
  await agentAndRepo(basename(second))
  await importStarterWorkflow(basename(second))
  await page.getByRole('button', { name: 'Finish without connectors' }).click()
  await page.waitForURL((u) => u.pathname === '/')

  // Both are in the sidebar's switcher.
  await page.getByRole('button', { name: 'Switch project' }).click()
  const menu = page.getByRole('menu')
  for (const a of apps) await expect(menu.getByText(basename(a), { exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
})

/** A project's Settings and connectors: what ticket-to-pr needs, and the logins it lacks. */
async function configure(app: string) {
  await page.goto(`${daemon!.url}/settings?project=${app}`)
  await expect(page.getByRole('heading', { name: /Project settings/ })).toBeVisible()
  // Setup saved the commits' identity, and the test command that came
  // from the app's package.json when it was added.
  await expect(page.locator('section#git label.field', { has: page.locator('.field-label', { hasText: /^Name$/ }) }).locator('input')).toHaveValue('Minimill e2e')
  const command = page.locator('.command:not(.head)')
  await expect(command).toHaveCount(1)
  await expect(command.locator('input').first()).toHaveValue('test')
  await expect(command.locator('input').nth(1)).toHaveValue('npm test')

  // Connectors are set up on their pages. Each token is pasted, the
  // default way: saved in the project's .env file in ~/.minimill, and the
  // settings hold its reference. Both code hosts: the repo's remote picks
  // the one a run uses. Setup may have set up GitHub already.
  const logins: [string, string, string][] = [
    ['github', 'GitHub', process.env.E2E_GITHUB_TOKEN!],
    ['gitlab', 'GitLab', process.env.E2E_GITLAB_TOKEN!],
    ['asana', 'Asana', process.env.E2E_ASANA_TOKEN!],
  ]
  for (const [slug, name, token] of logins) {
    await page.goto(`${daemon!.url}/connectors/${slug}?project=${app}`)
    const login = page.locator('.scopes')
    await expect(login.getByText('Login', { exact: true })).toBeVisible()
    const notSetUp = login.getByText(/Not set up/)
    if (await notSetUp.isVisible()) {
      // Not on for this project: the form is open already.
      const card = page.locator('.connector', { hasText: name })
      await card.getByRole('radio', { name: /Paste a token/ }).click()
      await card.locator('label.field', { hasText: /^Token/ }).locator('input').fill(token)
      await page.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(notSetUp).toBeHidden()
    }
    await expect(login.getByText('Connected', { exact: true }), `${name} in ${app}`).toBeVisible({ timeout: 20_000 })
  }
}

/** On the app's Asana page: ticket-to-pr on the app, for its Asana project's tasks. */
async function addTrigger(app: string) {
  await page.goto(`${daemon!.url}/connectors/asana?project=${app}`)
  await page.getByText('asana.task.assigned', { exact: true }).click()
  await page.locator('.event-row', { hasText: 'asana.task.assigned' }).getByRole('button', { name: 'Add trigger' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.locator('#t-project')).toHaveText(app)
  await dialog.getByRole('combobox', { name: 'Workflow', exact: true }).click()
  await page.getByRole('option', { name: starter(app), exact: true }).click()
  await dialog.getByRole('button', { name: 'Write an expression' }).click()
  await dialog.getByRole('textbox', { name: 'Filter expression' }).fill(`event.payload.project == '${app}'`)
  await expect(dialog.getByText(new RegExp(`Would start ${starter(app)}|Wouldn't start a run`))).toBeVisible({ timeout: 10_000 })
  // A dry run before saving: Asana answers, as the token's account.
  await dialog.getByRole('button', { name: 'Test', exact: true }).click()
  const fetched = dialog.locator('.trigger-test .source')
  await expect(fetched).toContainText('asana', { timeout: 20_000 })
  await expect(fetched).toContainText('Account')
  await expect(fetched).not.toContainText('Error')
  await dialog.getByRole('button', { name: 'Add trigger' }).click()

  // Added: it offers the tasks that match now. Run none of them.
  const added = page.getByRole('dialog', { name: 'Trigger added' })
  await expect(added).toBeVisible()
  await added.getByRole('button', { name: /Not now|Close/ }).click()
  await expect(page.locator('.trigger', { hasText: `on ${app}` })).toBeVisible()
}

test('6. both projects: settings, Asana, a trigger each', async () => {
  test.skip(!live, needsLive)
  test.setTimeout(timeouts.tracker)
  for (const t of tickets) await configure(t.app)

  for (const t of tickets) await addTrigger(t.app)

  // The first poll records what's there now, so only new tasks are events.
  // Each project's login polls on its own: wait for all of them, or a late
  // first poll counts stage 7's tickets as already there. The page shows
  // one project's login.
  await page.getByRole('button', { name: 'Poll now' }).click()
  for (const t of tickets) {
    await page.goto(`${daemon!.url}/connectors/asana?project=${t.app}`)
    await expect(async () => {
      await page.reload()
      await expect(page.locator('.row.scope', { hasText: /Polled .* · every/ })).toHaveCount(1, { timeout: 1_000 })
    }).toPass({ timeout: 30_000, intervals: [2_000] })
  }
})

test('7. two tickets at once', async () => {
  test.skip(!live, needsLive)
  const { user, workspace } = await asana.me()
  await Promise.all(
    tickets.map(async (t) => {
      t.task = await asana.createTask(await asana.projectGid(workspace, t.app), user, t.name, notes(t))
      console.log(`ticket for ${t.app}: ${t.task.permalink_url}`)
    }),
  )

  // Testing the trigger fetches the new task: Test on its row.
  const t = tickets[0]!
  await page.goto(`${daemon!.url}/connectors/asana?project=${t.app}`)
  await page.getByText('asana.task.assigned', { exact: true }).click()
  const row = page.locator('.trigger', { hasText: `on ${t.app}` })
  await row.getByRole('button', { name: `Test ${starter(t.app)}` }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.locator('.trigger-test .source')).toContainText(t.name, { timeout: 20_000 })
  await dialog.getByRole('button', { name: 'Cancel' }).click()
})

test('8. both runs, side by side, start to end', async () => {
  test.skip(!live, needsLive)
  test.setTimeout(timeouts.run)

  // Each ticket starts exactly one run, on the next poll. A project's Asana
  // page lists that project's events only.
  const started = (t: Ticket) => page.locator('.row.ev', { hasText: t.name }).getByRole('link')
  const hrefs = new Map<Ticket, string>()
  for (const t of tickets) {
    await page.goto(`${daemon!.url}/connectors/asana?project=${t.app}`)
    await expect(async () => {
      await page.getByRole('button', { name: 'Poll now' }).click()
      await expect(started(t)).toBeVisible({ timeout: 8_000 })
    }).toPass({ timeout: 90_000, intervals: [1_000] })
    await expect(started(t), `runs started for ${t.app}`).toHaveCount(1)
    hrefs.set(t, (await started(t).getAttribute('href'))!)
  }

  // Each run in its own tab, logged in as the first (the login is a cookie).
  for (const t of tickets) {
    const href = hrefs.get(t)
    t.run = await watchedPage(page.context())
    await t.run.goto(new URL(href!, daemon!.url).toString())
    await expect(t.run.getByText(/Started at .* by trigger/)).toBeVisible()
    const crumbs = t.run.getByRole('navigation', { name: 'Breadcrumbs' })
    await expect(crumbs.getByRole('link', { name: t.app, exact: true })).toBeVisible()
    await expect(crumbs.getByRole('link', { name: starter(t.app), exact: true })).toBeVisible()
  }

  // Both wait for approval before either is approved: they ran side by side.
  for (const t of tickets) await expect(t.run!.getByText(/waits for you/), `${t.app} waits for approval`).toBeVisible({ timeout: 180_000 })
  for (const t of tickets) {
    await t.run!.getByRole('button', { name: 'Go to question' }).click()
    await t.run!.getByRole('button', { name: 'approve', exact: true }).click()
  }
  // It opens its PR and follows it.
  for (const t of tickets) await expect(t.run!.getByText('waits for events'), `${t.app} opened its PR and follows it`).toBeVisible({ timeout: 90_000 })
})

test('9. the results on GitHub and GitLab', async () => {
  test.skip(!live, needsLive)
  test.setTimeout(timeouts.result + timeouts.preview)
  for (const t of tickets) {
    const prs = await hostOf(t).findPRs(t.repo, runTag)
    expect(prs, `one open PR in ${t.repo} titled with ${runTag}`).toHaveLength(1)
    const pr = prs[0]!
    console.log(`PR: ${pr.html_url}`)
    expect(pr.draft).toBe(true)
    expect(pr.title).toContain(t.colour)
    const css = (await hostOf(t).prFiles(t.repo, pr.number)).find((f) => f.filename === 'style.css')
    expect(css?.patch, `${t.repo}'s style.css`).toContain(`background: ${t.colour}`)
    // The run page lists the PR in its Resources tab.
    await t.run!.reload()
    await t.run!.getByRole('tab', { name: /Resources/ }).click()
    await expect(t.run!.locator('.resources a', { hasText: String(pr.number) }), `${t.app}'s run page links its PR`).toHaveAttribute('href', pr.html_url)
    // The app's CI tested the branch and deployed its preview.
    const url = previewURL(t.app, pr.number)
    if (!url) continue
    console.log(`Preview: ${url}`)
    await expect(async () => {
      const r = await fetch(new URL('style.css', url), { cache: 'no-store' })
      expect(r.status, `${url}style.css`).toBe(200)
      expect(await r.text()).toContain(`background: ${t.colour}`)
    }).toPass({ timeout: timeouts.preview, intervals: [10_000] })
  }
})

test('10. closing the PRs ends the runs', async () => {
  test.skip(!live, needsLive)
  test.setTimeout(timeouts.run)
  // Closed, not merged, so the apps' main branches stay as they are; the
  // route's after-close child ends it with closed.
  for (const t of tickets) for (const pr of await hostOf(t).findPRs(t.repo, runTag)) await hostOf(t).closePR(t.repo, pr)
  for (const t of tickets) {
    await expect(async () => {
      await page.goto(`${daemon!.url}/connectors/${t.host}?project=${t.app}`)
      await page.getByRole('button', { name: 'Poll now' }).click()
      await t.run!.reload()
      await expect(t.run!.getByText('outcome closed'), `${t.app}'s run saw its PR closed`).toBeVisible({ timeout: 5_000 })
    }).toPass({ timeout: 180_000, intervals: [5_000] })
    await expect(t.run!.locator('.chat-step .name', { hasText: /closed on .* → after-close/ })).toBeVisible()
  }
})

test('no console errors', () => {
  expect(errors).toEqual([])
})
