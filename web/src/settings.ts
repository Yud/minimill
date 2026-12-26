// The settings page's form: a
// project's settings file turned into form fields, and back. Keys the form
// doesn't edit (agents, workflows, connectors) are kept. Connectors have
// their own forms, on the Connectors page and in setup: the same file, its
// connectors part only.
import emailSpellChecker from '@zootools/email-spell-checker'
import { lowestLimit } from './agentEdit'
import { api, type BaseRule, type BaseRuleTest, type ConnectorKind, type EffectiveSettings, type JsonSchema, type Credential, type ProjectSettings, type SettingsDoc, type TestResult } from './api'

// The connectors offered come from their manifests (kinds.ts): each
// manifest says its settings fields and how to log in, so this file names
// no vendor.

export interface ConnectorForm {
  /** This project's settings configure it. */
  enabled: boolean
  /** Its settings fields' values, by config key. */
  config: Record<string, string>
  /** The username sent with the token, for a connector that asks for one (basic auth). */
  username: string
  /** The credential reference saved, such as dotenv://…#GITHUB_TOKEN or gh://you. */
  ref: string
  /** How Minimill signs in: a token you paste, a login you have (the manifest's), or a reference you type. */
  how: SignIn
  /** A pasted token, saved on save where store says; it replaces ref. */
  token: string
  /** Where a pasted token is saved. */
  store: SecretStore
  /** The account, for a login. */
  account: string
  /** Where a token you keep yourself is: the reference's kind. */
  refStore: RefStore
}

/** Where you may keep a token yourself, as the kinds of reference Minimill reads (internal/secrets). */
export type RefStore = 'dotenv' | 'op' | 'env' | 'keychain' | 'file'

export const refStores: { value: RefStore; label: string; help: string; valid: RegExp; format: string }[] = [
  {
    value: 'dotenv', label: 'A .env file',
    help: '',
    valid: /^dotenv:\/\/(~\/|\/)[^#]+#[A-Za-z_][A-Za-z0-9_]*$/, format: 'dotenv://<path starting with ~/ or />#<NAME>',
  },
  {
    value: 'op', label: '1Password',
    help: "Copy it from the field's menu in 1Password. Needs the op CLI.",
    valid: /^op:\/\/[^/]+\/[^/]+\/.+$/, format: 'op://<vault>/<item>/<field>',
  },
  {
    value: 'env', label: 'An environment variable',
    help: 'Must be set before Minimill starts.',
    valid: /^env:\/\/[A-Za-z_][A-Za-z0-9_]*$/, format: 'env://<NAME>',
  },
  {
    value: 'keychain', label: 'Your system keychain',
    help: 'In Keychain Access, the service is the Where field.',
    valid: /^keychain:\/\/.+\/[^/]+$/, format: 'keychain://<service>/<account>',
  },
  {
    value: 'file', label: 'A file holding just the token',
    help: 'The file holds only the token and is readable only by you (chmod 600).',
    valid: /^file:\/\/(~\/|\/).+$/, format: 'file://<path starting with ~/ or />',
  },
]

/** What's wrong with a reference for the store chosen, or ''. */
export function refProblem(ref: string, store: RefStore): string {
  const r = ref.trim()
  const s = refStores.find((x) => x.value === store)!
  if (!r) return `Type where Minimill finds the token: ${s.format}.`
  const scheme = r.split('://')[0]
  const other = refStores.find((x) => x.value === scheme && x.value !== store)
  if (other) return `That's a reference to ${other.label.toLowerCase()}; choose it in Kept in, or type ${s.format}.`
  if (!s.valid.test(r)) return `Use the form ${s.format}.`
  return ''
}

export type SignIn = 'token' | 'login' | 'ref'
/** dotenv: the project's .env file in ~/.minimill; keychain: the system keychain. */
export type SecretStore = 'dotenv' | 'keychain'

const storeKey = 'minimill.secret-store'

/** Where you saved your last pasted token: the next one goes there too. */
export function preferredStore(): SecretStore {
  return globalThis.localStorage?.getItem(storeKey) === 'keychain' ? 'keychain' : 'dotenv'
}

export function rememberStore(s: SecretStore) {
  globalThis.localStorage?.setItem(storeKey, s)
}

/** The connector asks for a login: its manifest lists auth. One with no auth needs none, such as a public API. */
export function needsLogin(k: ConnectorKind | undefined): boolean {
  return !k || k.auth.length > 0
}

/** How a saved reference was made: a token Minimill saved, a login, or one you typed. */
export function signInOf(ref: string, k: ConnectorKind): { how: SignIn; store: SecretStore; account: string; refStore: RefStore } {
  const login = k.credential.login
  const scheme = ref.split('://')[0] as RefStore
  const refStore: RefStore = refStores.some((x) => x.value === scheme) ? scheme : 'dotenv'
  if (login && ref.startsWith(login.prefix)) return { how: 'login', store: preferredStore(), account: ref.slice(login.prefix.length), refStore }
  if (!ref || savedByMinimill(ref)) return { how: 'token', store: ref.startsWith('keychain://') ? 'keychain' : ref ? 'dotenv' : preferredStore(), account: '', refStore }
  return { how: 'ref', store: preferredStore(), account: '', refStore }
}

/**
 * A reference to a token Minimill saved: in a project's .env in ~/.minimill,
 * or its keychain item keychain://minimill/<project id>/<connector>. A
 * keychain://minimill/<name> you type is yours, not one Minimill saved.
 */
export function savedByMinimill(ref: string): boolean {
  return /^dotenv:\/\/.*\/\.minimill\/projects\/[^/]+\/\.env#/.test(ref) || /^keychain:\/\/minimill\/prj_[^/]+\/[^/]+$/.test(ref)
}

/** The reference the form's sign-in comes to; refs holds those of tokens just saved. */
export function credentialRef(f: ConnectorForm, k: ConnectorKind, saved?: string): string {
  switch (f.how) {
    case 'login':
      return f.account.trim() && k.credential.login ? k.credential.login.prefix + f.account.trim() : ''
    case 'ref':
      return f.ref.trim()
    default:
      return saved ?? (savedByMinimill(f.ref) ? f.ref : '')
  }
}

/** A runtime's model login for strict mode: always a reference, never the login itself. */
export interface LoginForm {
  kind: string
  ref: string
  refStore: RefStore
}

export function loginForm(login?: { kind: string; ref: string }): LoginForm {
  const ref = login?.ref ?? ''
  const scheme = ref.split('://')[0] as RefStore
  return { kind: login?.kind ?? '', ref, refStore: loginStores.some((x) => x.value === scheme) ? scheme : 'keychain' }
}

/**
 * Where a model login may be kept, the keychain first. Not in an
 * environment variable: strict mode can't hide those from agents.
 */
export const loginStores = [...refStores.filter((x) => x.value === 'keychain'), ...refStores.filter((x) => x.value !== 'keychain' && x.value !== 'env')]

/** What's wrong with a model login's reference, or ''. */
export function loginProblem(f: LoginForm): string {
  const ref = f.ref.trim()
  if (!ref) return ''
  if (ref.startsWith('env://')) return "Agents can read environment variables, even in strict mode. Keep it in your system keychain."
  return refProblem(ref, f.refStore)
}

export interface SettingsForm {
  /** Empty: the default from your settings or folder configs. */
  runtime: string
  gitName: string
  gitEmail: string
  commands: { name: string; command: string }[]
  setup: string
  base: string
  /** Empty: no limit of the project's own. */
  agentLimit: string
  /** Environment variables agents may see, separated by spaces or commas. */
  envPass: string
  /** Base branch from ticket: the ticket field, the regex and the branch template. Empty: no rule. */
  baseField: string
  baseRegex: string
  baseBranch: string
  /** Strict mode for the project's runs. */
  strict: boolean
  /** Days to keep a run's data after it ended; empty: the default. */
  keepDays: string
  /** Never delete the project's run data. */
  keepForever: boolean
  /** Model logins for strict mode, by runtime. */
  logins: Record<string, LoginForm>
}

export function formFromDoc(doc: SettingsDoc): SettingsForm {
  return {
    runtime: doc.runtime ?? '',
    gitName: doc.git?.user_name ?? '',
    gitEmail: doc.git?.user_email ?? '',
    commands: Object.entries(doc.commands ?? {}).map(([name, command]) => ({ name, command })),
    setup: doc.setup ?? '',
    base: doc.base ?? '',
    agentLimit: doc.limits?.agents ? String(doc.limits.agents) : '',
    envPass: (doc.env?.pass ?? []).join(' '),
    baseField: doc.base_from_ticket?.field ?? '',
    baseRegex: doc.base_from_ticket?.regex ?? '',
    baseBranch: doc.base_from_ticket?.branch ?? '',
    strict: doc.strict === true,
    keepDays: typeof doc.keep_run_data === 'number' ? String(doc.keep_run_data) : '',
    keepForever: doc.keep_run_data === 'forever',
    logins: Object.fromEntries(Object.entries(doc.runtimes ?? {}).map(([name, rt]) => [name, loginForm(rt?.login)])),
  }
}

/** The connector forms for a settings file, one per kind. */
export function connectorForms(doc: SettingsDoc, kinds: ConnectorKind[]): Record<string, ConnectorForm> {
  const out: Record<string, ConnectorForm> = {}
  for (const k of kinds) {
    const c = doc.connectors?.[k.name]
    out[k.name] = {
      enabled: !!c,
      config: Object.fromEntries(k.config.map((f) => [f.key, String(c?.config?.[f.key] ?? '')])),
      username: c?.credential?.username ?? '',
      ref: c?.credential?.ref ?? '',
      token: '',
      ...signInOf(c?.credential?.ref ?? '', k),
    }
  }
  return out
}

/** A JSON copy: the file may be one of Vue's reactive proxies, which structuredClone refuses. */
const copy = (doc: SettingsDoc): SettingsDoc => JSON.parse(JSON.stringify(doc))

/**
 * The settings file for a form, starting from the file as it was so keys
 * the form doesn't edit are kept.
 */
export function docFromForm(original: SettingsDoc, form: SettingsForm): SettingsDoc {
  const doc = copy(original)
  const set = <K extends string>(key: K, value: unknown) => {
    if (isEmpty(value)) delete doc[key]
    else doc[key] = value
  }

  set('runtime', form.runtime.trim())
  set('git', prune({ ...doc.git, user_name: form.gitName.trim(), user_email: form.gitEmail.trim() }))
  set('base', form.base.trim())
  set('setup', form.setup.trim())
  const commands: Record<string, string> = {}
  for (const c of form.commands) if (c.name.trim() && c.command.trim()) commands[c.name.trim()] = c.command.trim()
  set('commands', commands)
  const limit = Number(form.agentLimit)
  set('limits', prune({ ...doc.limits, agents: form.agentLimit.trim() && Number.isInteger(limit) && limit > 0 ? limit : undefined }))
  const pass = form.envPass.split(/[\s,]+/).filter(Boolean)
  set('env', prune({ ...doc.env, pass }))
  set('base_from_ticket', baseRuleOf(form))
  set('strict', form.strict || undefined)
  const days = Number(form.keepDays)
  set('keep_run_data', form.keepForever ? 'forever' : form.keepDays.trim() && Number.isInteger(days) && days > 0 ? days : undefined)
  const runtimes: NonNullable<SettingsDoc['runtimes']> = { ...doc.runtimes }
  for (const [name, f] of Object.entries(form.logins)) {
    const ref = f.ref.trim()
    runtimes[name] = { ...runtimes[name], login: ref ? { kind: f.kind, ref } : undefined }
    if (!ref) delete runtimes[name]!.login
  }
  set('runtimes', prune(runtimes))
  return doc
}

/**
 * Whether saving the form would change the settings. It compares with an
 * untouched form, not with the file: the form may write the same settings
 * with other key order, or leave out a default such as strict: false.
 */
export function formChanged(original: SettingsDoc, form: SettingsForm): boolean {
  return JSON.stringify(docFromForm(original, form)) !== JSON.stringify(docFromForm(original, formFromDoc(original)))
}

/** The form's base branch rule; undefined when it has neither a field nor a regex. */
export function baseRuleOf(form: SettingsForm): BaseRule | undefined {
  const field = form.baseField.trim()
  const regex = form.baseRegex.trim()
  const branch = form.baseBranch.trim()
  if (!field && !regex && !branch) return undefined
  return prune({ field, regex, branch }) as BaseRule
}

/**
 * The fields a base branch rule can use, from the ticket.get output schemas
 * of the project's trackers: text fields, and lists of text.
 */
export function ticketFields(schemas: (JsonSchema | undefined)[]): string[] {
  const out = new Set<string>()
  for (const s of schemas) {
    for (const [name, p] of Object.entries(s?.properties ?? {})) {
      if (hasType(p.type, 'string') || (hasType(p.type, 'array') && hasType(p.items?.type, 'string'))) out.add(name)
    }
  }
  return [...out].sort()
}

function hasType(t: unknown, want: string): boolean {
  return t === want || (Array.isArray(t) && t.includes(want))
}

/**
 * The project's trackers: the configured connectors whose kind implements
 * tracker, or only the one interfaces.tracker names, if it names one.
 */
export function projectTrackers(eff: EffectiveSettings | undefined, kinds: ConnectorKind[]): ConnectorKind[] {
  const names = Object.keys(eff?.connectors ?? {})
  const trackers = kinds.filter((k) => k.implements.includes('tracker') && names.includes(k.name))
  const chosen = trackers.find((k) => k.name === eff?.interfaces?.tracker)
  return chosen ? [chosen] : trackers
}

/** Why a base branch rule test gives no branch, in words; '' when it gives one. */
export function noBranchReason(t: BaseRuleTest): string {
  if (t.error) return t.error
  if (t.branch) return ''
  if (t.value == null || (Array.isArray(t.value) && !t.value.length)) return `The ticket has no ${t.field}.`
  if (typeof t.value !== 'string' && !(Array.isArray(t.value) && t.value.every((v) => typeof v === 'string'))) {
    return `${t.field} isn't text or a list of text.`
  }
  if (!t.matched) return `The regex matches nothing in ${t.field}.`
  return 'The rule gives an empty branch.'
}

/** A ticket field's value as text, for the Test box. */
export function fieldValueText(v: unknown): string {
  if (v == null) return 'None'
  if (Array.isArray(v)) return v.length ? v.map(String).join(', ') : 'None'
  return typeof v === 'string' ? v : JSON.stringify(v)
}

/**
 * The settings file with the connectors of kinds as their forms say: a
 * form that's off removes its connector. Other keys and connectors are
 * kept. refs holds the references of tokens just saved, by connector.
 */
export function docWithConnectors(
  original: SettingsDoc,
  forms: Record<string, ConnectorForm>,
  kinds: ConnectorKind[],
  refs: Record<string, string> = {},
): SettingsDoc {
  const doc = copy(original)
  const connectors = { ...doc.connectors }
  for (const k of kinds) {
    const f = forms[k.name]
    if (!f?.enabled) {
      delete connectors[k.name]
      continue
    }
    const before = connectors[k.name] ?? {}
    const config = { ...before.config }
    for (const field of k.config) {
      const v = f.config[field.key]?.trim()
      if (v) config[field.key] = v
      else delete config[field.key]
    }
    // A connector that needs no login saves its config only.
    const ref = needsLogin(k) ? credentialRef(f, k, refs[k.name]) : ''
    const username = k.credential.username ? f.username.trim() : ''
    const credential: Credential | undefined = ref ? (prune({ kind: username ? 'basic' : 'token', username: username || undefined, ref }) as Credential) : undefined
    connectors[k.name] = prune({ ...before, config: isEmpty(config) ? undefined : config, credential })
  }
  if (isEmpty(connectors)) delete doc.connectors
  else doc.connectors = connectors
  return doc
}

/**
 * The lowest agent limit that applies without the project's own, which is
 * the innermost, so last, when its file sets one.
 */
export function defaultAgentLimit(doc: SettingsDoc, effective?: Pick<EffectiveSettings, 'agent_limits'>): number | undefined {
  const limits = effective?.agent_limits ?? []
  return lowestLimit(doc.limits?.agents ? limits.slice(0, -1) : limits)
}

/** What's wrong with a form before saving, by field; empty when it can be saved. */
export function formProblems(form: SettingsForm): Record<string, string> {
  const out: Record<string, string> = {}
  if (form.agentLimit.trim()) {
    const n = Number(form.agentLimit)
    if (!Number.isInteger(n) || n < 1) out.agentLimit = 'A whole number, 1 or more.'
  }
  if (form.keepDays.trim() && !form.keepForever) {
    const n = Number(form.keepDays)
    if (!Number.isInteger(n) || n < 1) out.keepDays = 'A whole number of days, 1 or more.'
  }
  const email = form.gitEmail.trim()
  if (email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) out.gitEmail = 'An email address, such as you@example.com.'
  const names = form.commands.map((c) => c.name.trim()).filter(Boolean)
  if (new Set(names).size !== names.length) out.commands = 'Each command needs its own name.'
  const rule = baseRuleOf(form)
  if (rule && !rule.field) out.baseField = 'Choose a field.'
  if (rule && !rule.regex) out.baseRegex = 'Type a regex.'
  for (const [name, f] of Object.entries(form.logins)) {
    const bad = loginProblem(f)
    if (bad) out[`login.${name}`] = bad
  }
  return out
}

/** What's wrong with connector forms before saving, by field: <connector>.config.<key> or <connector>.credential. */
export function connectorProblems(forms: Record<string, ConnectorForm>, kinds: ConnectorKind[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const k of kinds) {
    const f = forms[k.name]
    if (!f?.enabled) continue
    for (const field of k.config) {
      if (field.required && !f.config[field.key]?.trim()) out[`${k.name}.config.${field.key}`] = `${k.label} needs its ${field.label.toLowerCase()}.`
    }
    if (!needsLogin(k)) continue
    const missing = {
      token: f.token.trim() || credentialRef(f, k) ? '' : `Paste a token for ${k.label}.`,
      login: f.account.trim() ? '' : `Type your ${k.credential.login?.account.label.toLowerCase() ?? 'account'}.`,
      ref: refProblem(f.ref, f.refStore),
    }[f.how]
    if (missing) out[`${k.name}.credential`] = missing
  }
  return out
}

function isEmpty(v: unknown): boolean {
  if (v === undefined || v === null || v === '') return true
  if (Array.isArray(v)) return v.length === 0
  if (typeof v === 'object') return Object.keys(v as object).length === 0
  return false
}

/** The object without its empty values. */
function prune<T extends object>(o: T): T {
  const out = {} as T
  for (const [k, v] of Object.entries(o)) if (!isEmpty(v)) (out as Record<string, unknown>)[k] = v
  return out
}

/** Saves a form as a project's settings. hash is the version the form started from. */
export async function saveForm(project: string, original: SettingsDoc, form: SettingsForm, hash?: string): Promise<ProjectSettings> {
  return (await api.saveProjectSettings(project, docFromForm(original, form), hash)).data
}

/**
 * Saves connector forms in a project's settings: pasted tokens are saved
 * first (in the project's .env file in ~/.minimill, or the keychain), and
 * the file holds their references. hash is the version the forms started
 * from.
 */
export async function saveConnectors(
  project: string,
  original: SettingsDoc,
  forms: Record<string, ConnectorForm>,
  kinds: ConnectorKind[],
  hash?: string,
): Promise<ProjectSettings> {
  const refs: Record<string, string> = {}
  for (const k of kinds) {
    const c = forms[k.name]
    if (!c?.enabled || !needsLogin(k) || c.how !== 'token' || !c.token.trim()) continue
    refs[k.name] = (await api.storeSecret(project, k.name, c.token.trim(), c.store, k.credential.env_name)).data.ref
    rememberStore(c.store)
  }
  return (await api.saveProjectSettings(project, docWithConnectors(original, forms, kinds, refs), hash)).data
}

/** A test's result, with a failed call as a failed test. */
export async function runTest(test: () => Promise<{ data: TestResult }>): Promise<TestResult> {
  try {
    return (await test()).data
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : String(e) }
  }
}

/**
 * A likely fix for a mistyped email domain (gmail.ocm → gmail.com), or ''.
 * Only a suggestion: a company's own domain may look odd and be right.
 */
export function emailSuggestion(email: string): string {
  const e = email.trim()
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(e)) return ''
  const s = emailSpellChecker.run({ email: e })
  return s && s.full !== e ? s.full : ''
}

const tilde = (path: string) => path.replace(/^\/(Users|home)\/[^/]+(?=\/|$)/, '~')

/**
 * How Minimill signs in to a connector, in words, from the credential the
 * project's settings resolve to: the login named in the connector's
 * manifest, a token Minimill saved, or where you keep one.
 */
export function credentialWords(cred: Credential | undefined, k: ConnectorKind | undefined): string {
  if (!needsLogin(k)) return 'No login needed'
  const ref = cred?.ref?.trim() ?? ''
  if (!ref) return 'No login set'
  const login = k?.credential.login
  if (login && ref.startsWith(login.prefix)) {
    const name = login.label.replace(/^use (my|your) /i, '')
    return `${name.charAt(0).toUpperCase()}${name.slice(1)} · ${ref.slice(login.prefix.length)}`
  }
  const [scheme, rest = ''] = ref.split('://')
  const user = cred?.username ? ` · ${cred.username}` : ''
  if (savedByMinimill(ref)) {
    return (scheme === 'keychain' ? 'Token in your system keychain' : `Token in this project's .env file, as ${rest.split('#')[1]}`) + user
  }
  switch (scheme) {
    case 'dotenv': {
      const [file, name] = rest.split('#')
      return `Token in ${tilde(file ?? '')}, as ${name}${user}`
    }
    case 'env':
      return `Token in the environment variable ${rest}${user}`
    case 'op':
      return `Token in 1Password, ${ref}${user}`
    case 'keychain':
      return `Token in your system keychain, ${rest}${user}`
    case 'file':
      return `Token in the file ${tilde(rest)}${user}`
    default:
      return ref + user
  }
}
