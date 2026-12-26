import { describe, expect, it } from 'vitest'
import type { ConnectorKind, SettingsDoc } from './api'
import {
  baseRuleOf,
  connectorForms,
  connectorProblems,
  credentialWords,
  defaultAgentLimit,
  docFromForm,
  docWithConnectors,
  emailSuggestion,
  fieldValueText,
  formChanged,
  formFromDoc,
  formProblems,
  loginForm,
  loginProblem,
  loginStores,
  noBranchReason,
  projectTrackers,
  refProblem,
  signInOf,
  ticketFields,
} from './settings'

// Made-up connectors: the form is built from what their manifests say.
const kinds: ConnectorKind[] = [
  {
    name: 'issues', label: 'Issues', auth: ['basic', 'token'], implements: ['tracker'], nouns: {}, events: {}, operations: {},
    config: [{ key: 'base_url', label: 'Site', required: true }],
    credential: { help: 'A token.', username: { key: 'username', label: 'Account email' } },
  },
  {
    name: 'hub', label: 'Hub', auth: ['token'], implements: ['code_host'], nouns: {}, events: {}, operations: {}, config: [],
    credential: { help: 'A token.', login: { label: 'Use my hub CLI login', prefix: 'hub://', account: { key: 'account', label: 'Hub account' } } },
  },
]

const doc: SettingsDoc = {
  runtime: 'codex',
  git: { user_name: 'Ada' },
  connectors: {
    issues: {
      config: { base_url: 'https://a.example', api_version: 2 },
      credential: { kind: 'basic', username: 'i@a.com', ref: 'keychain://minimill/api/issues' },
    },
  },
  commands: { test: 'make test' },
  limits: { agents: 2 },
  agents: { implementer: { model: 'gpt-5' } },
}

describe('settings form', () => {
  it('round-trips a file without changing it', () => {
    expect(docFromForm(doc, formFromDoc(doc))).toEqual(doc)
  })

  it('keeps keys it does not edit, and drops emptied ones', () => {
    const f = formFromDoc(doc)
    f.runtime = ''
    f.gitName = ''
    f.agentLimit = ''
    f.commands = []
    const out = docFromForm(doc, f)
    expect(out).toEqual({ connectors: doc.connectors, agents: { implementer: { model: 'gpt-5' } } })
  })

  it('says what is missing', () => {
    const f = formFromDoc({})
    f.agentLimit = '0'
    f.commands = [
      { name: 'test', command: 'a' },
      { name: 'test', command: 'b' },
    ]
    expect(Object.keys(formProblems(f)).sort()).toEqual(['agentLimit', 'commands'])
    expect(formProblems(formFromDoc(doc))).toEqual({})
  })
})

describe('connector forms', () => {
  it('round-trip a file without changing it', () => {
    expect(docWithConnectors(doc, connectorForms(doc, kinds), kinds)).toEqual(doc)
  })

  it('build connectors, with a token just saved', () => {
    const f = connectorForms({}, kinds)
    f.hub = { enabled: true, config: {}, username: '', ref: '', token: 'tok', how: 'token', store: 'dotenv', account: '', refStore: 'op' }
    f.issues = { enabled: true, config: { base_url: 'https://b.example' }, username: '', ref: 'op://v/issues/t', token: '', how: 'ref', store: 'dotenv', account: '', refStore: 'op' }
    const env = 'dotenv:///h/.minimill/projects/prj_x/.env#HUB_TOKEN'
    const out = docWithConnectors({}, f, kinds, { hub: env })
    expect(out.connectors).toEqual({
      hub: { credential: { kind: 'token', ref: env } },
      issues: { config: { base_url: 'https://b.example' }, credential: { kind: 'token', ref: 'op://v/issues/t' } },
    })
  })

  it('change only the kinds given', () => {
    const f = connectorForms(doc, kinds)
    f.hub = { ...f.hub!, enabled: true, how: 'login', account: 'me' }
    f.issues!.enabled = false
    expect(docWithConnectors(doc, f, [kinds[1]!])).toEqual({ ...doc, connectors: { ...doc.connectors, hub: { credential: { kind: 'token', ref: 'hub://me' } } } })
  })

  it('send a username only to a connector that asks for one', () => {
    const f = connectorForms({}, kinds)
    f.hub = { enabled: true, config: {}, username: 'stray', ref: 'op://v/hub', token: '', how: 'ref', store: 'dotenv', account: '', refStore: 'op' }
    expect(docWithConnectors({}, f, kinds).connectors?.hub).toEqual({ credential: { kind: 'token', ref: 'op://v/hub' } })
  })

  it('keep a connector config key the form does not show', () => {
    const f = connectorForms(doc, kinds)
    f.issues!.config.base_url = 'https://c.example'
    expect(docWithConnectors(doc, f, kinds).connectors?.issues?.config).toEqual({ base_url: 'https://c.example', api_version: 2 })
  })

  it('remove a connector the project no longer configures', () => {
    const f = connectorForms(doc, kinds)
    f.issues!.enabled = false
    expect(docWithConnectors(doc, f, kinds).connectors).toBeUndefined()
  })

  it('say what is missing', () => {
    const f = connectorForms({}, kinds)
    f.issues!.enabled = true
    expect(Object.keys(connectorProblems(f, kinds)).sort()).toEqual(['issues.config.base_url', 'issues.credential'])
    expect(connectorProblems(connectorForms(doc, kinds), kinds)).toEqual({})
  })

  it('tells how a saved reference was made', () => {
    const hub = kinds[1]!
    expect(signInOf('hub://me', hub)).toMatchObject({ how: 'login', account: 'me' })
    expect(signInOf('dotenv:///h/.minimill/projects/prj_x/.env#HUB_TOKEN', hub)).toMatchObject({ how: 'token', store: 'dotenv' })
    expect(signInOf('keychain://minimill/prj_x/hub', hub)).toMatchObject({ how: 'token', store: 'keychain' })
    expect(signInOf('keychain://minimill/hub', hub)).toMatchObject({ how: 'ref', refStore: 'keychain' })
    expect(signInOf('op://v/hub/t', hub)).toMatchObject({ how: 'ref' })
    expect(signInOf('dotenv:///work/app/.env#HUB', hub)).toMatchObject({ how: 'ref' })
    expect(signInOf('', hub)).toMatchObject({ how: 'token' })
  })

  it('builds a login reference from the account', () => {
    const f = connectorForms({}, kinds)
    f.hub = { ...f.hub!, enabled: true, how: 'login', account: 'me' }
    expect(docWithConnectors({}, f, kinds).connectors?.hub).toEqual({ credential: { kind: 'token', ref: 'hub://me' } })
    f.hub.account = ''
    expect(connectorProblems(f, kinds)['hub.credential']).toBe('Type your hub account.')
  })

  it('save only the config of a connector that needs no login', () => {
    const open: ConnectorKind = { ...kinds[1]!, name: 'open', label: 'Open', auth: [], credential: { help: '' } }
    const f = connectorForms({}, [open])
    f.open!.enabled = true
    expect(connectorProblems(f, [open])).toEqual({})
    expect(docWithConnectors({}, f, [open]).connectors).toEqual({ open: {} })
  })

  it('checks a reference against the store chosen', () => {
    expect(refProblem('op://v/item/field', 'op')).toBe('')
    expect(refProblem('op://v/item', 'op')).toBe('Use the form op://<vault>/<item>/<field>.')
    expect(refProblem('env://GH', 'op')).toContain("That's a reference to an environment variable")
    expect(refProblem('', 'env')).toBe('Type where Minimill finds the token: env://<NAME>.')
    expect(refProblem('dotenv://~/app/.env#GITHUB_TOKEN', 'dotenv')).toBe('')
    expect(refProblem('dotenv://app/.env#GITHUB_TOKEN', 'dotenv')).toContain('Use the form')
    expect(refProblem('keychain://svc/acct', 'keychain')).toBe('')
    expect(refProblem('file:///etc/tok', 'file')).toBe('')
    expect(signInOf('op://v/hub/t', kinds[1]!)).toMatchObject({ how: 'ref', refStore: 'op' })
  })
})

describe('git email', () => {
  it('refuses what is not an address', () => {
    const form = formFromDoc({})
    for (const bad of ['dev', 'dev@gmail', 'a b@c.com']) {
      form.gitEmail = bad
      expect(formProblems(form).gitEmail, bad).toBeTruthy()
    }
    form.gitEmail = 'dev@gmail.com'
    expect(formProblems(form).gitEmail).toBeUndefined()
  })

  it('suggests a fix for a mistyped domain, and leaves others alone', () => {
    expect(emailSuggestion('dev@gmail.ocm')).toBe('dev@gmail.com')
    expect(emailSuggestion('me@gmial.com')).toBe('me@gmail.com')
    expect(emailSuggestion('dev@gmail.com')).toBe('')
    expect(emailSuggestion('dev@example.com')).toBe('')
    expect(emailSuggestion('not an email')).toBe('')
  })
})

describe('credentialWords', () => {
  const hub = kinds[1]
  const issues = kinds[0]
  it('names the login from the manifest', () => {
    expect(credentialWords({ kind: 'token', ref: 'hub://me' }, hub)).toBe('Hub CLI login · me')
  })
  it('names a token Minimill saved', () => {
    expect(credentialWords({ kind: 'token', ref: 'dotenv:///Users/x/.minimill/projects/prj_a/.env#HUB_TOKEN' }, hub)).toBe(
      "Token in this project's .env file, as HUB_TOKEN",
    )
    expect(credentialWords({ kind: 'basic', username: 'i@a.com', ref: 'keychain://minimill/prj_a/issues' }, issues)).toBe(
      'Token in your system keychain · i@a.com',
    )
  })
  it('names where you keep one', () => {
    expect(credentialWords({ kind: 'token', ref: 'env://HUB_TOKEN' }, hub)).toBe('Token in the environment variable HUB_TOKEN')
    expect(credentialWords({ kind: 'token', ref: 'dotenv:///Users/x/work/app/.env#T' }, hub)).toBe('Token in ~/work/app/.env, as T')
    expect(credentialWords({ kind: 'token', ref: 'op://v/hub/t' }, hub)).toBe('Token in 1Password, op://v/hub/t')
    expect(credentialWords({ kind: 'token', ref: 'file:///Users/x/.tokens/hub' }, hub)).toBe('Token in the file ~/.tokens/hub')
  })
  it('says when there is none', () => {
    expect(credentialWords(undefined, hub)).toBe('No login set')
  })
  it('tells a connector that needs no login apart', () => {
    expect(credentialWords(undefined, { ...hub!, auth: [] })).toBe('No login needed')
  })
})

describe('formChanged', () => {
  it('is false for an untouched form, whatever the key order or written defaults', () => {
    const saved: SettingsDoc = { ...doc, strict: false, base_from_ticket: { branch: 'release/$1', field: 'project', regex: 'Release (.+)' } }
    expect(formChanged(saved, formFromDoc(saved))).toBe(false)
  })

  it('is true once strict mode is switched, and false when switched back', () => {
    const f = formFromDoc(doc)
    f.strict = true
    expect(formChanged(doc, f)).toBe(true)
    f.strict = false
    expect(formChanged(doc, f)).toBe(false)
  })
})

describe('model logins', () => {
  const ref = 'keychain://minimill/agentx'
  const saved: SettingsDoc = { ...doc, strict: true, runtimes: { agentx: { login: { kind: 'api_key', ref } } } }

  it('round-trips, and an empty one writes nothing', () => {
    expect(docFromForm(saved, formFromDoc(saved))).toEqual(saved)
    const f = formFromDoc(doc)
    f.logins.agentx = { ...loginForm(), kind: 'api_key' }
    expect(docFromForm(doc, f)).toEqual(doc)
    expect(formChanged(doc, f)).toBe(false)
  })

  it('checks the reference for where it is kept, and an emptied one removes the login', () => {
    const f = formFromDoc(saved)
    expect(formProblems(f)).toEqual({})
    f.logins.agentx!.refStore = 'op'
    expect(formProblems(f)['login.agentx']).toBeTruthy()
    f.logins.agentx!.ref = ''
    expect(formProblems(f)).toEqual({})
    expect(docFromForm(saved, f).runtimes).toBeUndefined()
  })

  it("doesn't take an environment variable, which strict agents can read", () => {
    expect(loginStores.map((x) => x.value)).toEqual(['keychain', 'dotenv', 'op', 'file'])
    const f = loginForm({ kind: 'api_key', ref: 'env://API_KEY' })
    expect(f.refStore).toBe('keychain')
    expect(loginProblem(f)).toContain('environment variables')
  })
})

describe('strict mode', () => {
  it('is off by default, and written only when on', () => {
    const f = formFromDoc(doc)
    expect(f.strict).toBe(false)
    expect(docFromForm(doc, f).strict).toBeUndefined()
    f.strict = true
    const on = docFromForm(doc, f)
    expect(on.strict).toBe(true)
    expect(formFromDoc(on).strict).toBe(true)
    expect(docFromForm(on, { ...formFromDoc(on), strict: false }).strict).toBeUndefined()
  })
})

describe('keep run data', () => {
  it('uses the default when unset, and writes days or forever', () => {
    const f = formFromDoc(doc)
    expect(f.keepDays).toBe('')
    expect(f.keepForever).toBe(false)
    expect(docFromForm(doc, f).keep_run_data).toBeUndefined()
    const days = docFromForm(doc, { ...f, keepDays: '10' })
    expect(days.keep_run_data).toBe(10)
    expect(formFromDoc(days).keepDays).toBe('10')
    const forever = docFromForm(doc, { ...f, keepForever: true })
    expect(forever.keep_run_data).toBe('forever')
    expect(formFromDoc(forever).keepForever).toBe(true)
  })

  it('wants a whole number of days, 1 or more', () => {
    const f = formFromDoc(doc)
    for (const bad of ['0', '-2', '1.5', 'x']) expect(formProblems({ ...f, keepDays: bad }).keepDays).toBeTruthy()
    expect(formProblems({ ...f, keepDays: '3' }).keepDays).toBeUndefined()
  })
})

describe('base branch from ticket', () => {
  const ruled: SettingsDoc = { ...doc, base_from_ticket: { field: 'project', regex: 'Release (\\d+)', branch: 'release/$1' } }

  it('round-trips the rule', () => {
    expect(docFromForm(ruled, formFromDoc(ruled))).toEqual(ruled)
  })

  it('drops an emptied rule and an empty template', () => {
    const f = formFromDoc(ruled)
    f.baseBranch = ' '
    expect(docFromForm(ruled, f).base_from_ticket).toEqual({ field: 'project', regex: 'Release (\\d+)' })
    f.baseField = ''
    f.baseRegex = ''
    expect(docFromForm(ruled, f).base_from_ticket).toBeUndefined()
    expect(baseRuleOf(f)).toBeUndefined()
  })

  it('needs both a field and a regex', () => {
    const f = formFromDoc(doc)
    f.baseRegex = 'base:(.+)'
    expect(formProblems(f)).toEqual({ baseField: 'Choose a field.' })
    f.baseRegex = ''
    f.baseField = 'labels'
    expect(formProblems(f)).toEqual({ baseRegex: 'Type a regex.' })
  })

  it('lists text fields and lists of text from the schemas', () => {
    expect(
      ticketFields([
        {
          properties: {
            key: { type: 'string' },
            labels: { type: 'array', items: { type: 'string' } },
            comments: { type: 'array', items: { type: 'object' } },
            done: { type: 'boolean' },
          },
        },
        { properties: { project: { type: 'string' }, key: { type: 'string' } } },
        undefined,
      ]),
    ).toEqual(['key', 'labels', 'project'])
  })

  it('uses the tracker the settings name, else every configured one', () => {
    const more: ConnectorKind[] = [...kinds, { ...kinds[0]!, name: 'other', label: 'Other' }]
    const connectors = { issues: { name: 'issues', scope: '/' }, hub: { name: 'hub', scope: '/' }, other: { name: 'other', scope: '/' } }
    const eff = { path: '/w', runtime: 'codex', git: {}, env: {}, repo: {}, connectors }
    expect(projectTrackers(eff, more).map((k) => k.name)).toEqual(['issues', 'other'])
    expect(projectTrackers({ ...eff, interfaces: { tracker: 'other' } }, more).map((k) => k.name)).toEqual(['other'])
    expect(projectTrackers(undefined, more)).toEqual([])
  })

  it('says why a test gives no branch', () => {
    expect(noBranchReason({ field: 'labels', value: ['a'], matched: 'a', branch: 'a' })).toBe('')
    expect(noBranchReason({ field: 'labels', value: [] })).toBe('The ticket has no labels.')
    expect(noBranchReason({ field: 'project', value: null })).toBe('The ticket has no project.')
    expect(noBranchReason({ field: 'project', value: 'Q3' })).toBe('The regex matches nothing in project.')
    expect(noBranchReason({ field: 'size', value: 3 })).toBe("size isn't text or a list of text.")
    expect(noBranchReason({ error: 'not found' })).toBe('not found')
    expect(fieldValueText(['a', 'b'])).toBe('a, b')
    expect(fieldValueText(null)).toBe('None')
  })
})

it("defaultAgentLimit leaves out the project's own limit", () => {
  const everywhere = { scope: '/', max: 2 }
  expect(defaultAgentLimit({}, { agent_limits: [everywhere] })).toBe(2)
  expect(defaultAgentLimit({}, { agent_limits: [everywhere, { scope: '/work', max: 1 }] })).toBe(1)
  expect(defaultAgentLimit({ limits: { agents: 1 } }, { agent_limits: [everywhere, { scope: '/work/app', max: 1 }] })).toBe(2)
  expect(defaultAgentLimit({}, undefined)).toBeUndefined()
})
