// The daemon's API. Same origin: the cookie set by
// `minimill ui` authenticates every call.
import { ref } from 'vue'
import { rememberProjects } from './project'

export type RunStatus = 'queued' | 'running' | 'waiting' | 'succeeded' | 'failed' | 'aborted' | 'cancelled'

export interface Run {
  id: string
  /** The project's id (a run of a project removed before ids has its name). */
  project: string
  /** The project's name now; empty if it's removed. */
  project_name?: string
  workflow: string
  status: RunStatus
  outcome?: string
  failed_step?: number
  error?: string
  inputs?: Record<string, unknown>
  /** The work item it works on, such as a ticket's key. */
  work_item?: string
  /** The trigger that started it; empty for a start by hand. */
  trigger?: string
  created_at?: string
  started_at?: string
  ended_at?: string
  /** For a queued run, the run on its work item it waits for: runs on one work item go one at a time. */
  waiting_for?: { run: string; workflow: string; status: RunStatus }
  /** The resources it created, such as the PR it opened. */
  resources?: Resource[]
  /** The files its steps created, such as screenshots or a report. */
  files?: RunFile[]
  /** For a running or waiting run, in the runs list: the step it's on. */
  current_step?: string
  /** Set while it waits for events and not for you: its status is "waiting" in both cases. */
  route_wait?: RouteWait
}

/** A resource a run created. */
export interface Resource {
  /** Its reference, such as github:acme/app#7; none for one only a URL names. */
  ref?: string
  title: string
  url: string
  /** The step that made it. */
  step: number
  /** The run that made it, on a work item's resources. */
  run?: string
}

/** A file a run created. */
export interface RunFile {
  id: number
  title: string
  /** Its file name, for downloads. */
  name: string
  /** Its MIME type, such as image/png. */
  type: string
  size: number
  /** The step that made it, and the attempt. */
  step: number
  attempt: number
}

/** Where a run's file is served. With download, always as an attachment. */
export const runFileUrl = (run: string, file: number, download = false) =>
  `/api/runs/${encodeURIComponent(run)}/files/${file}${download ? '?download=1' : ''}`

/** An open work item: a ticket and the PR a run opened for it. */
export interface WorkItem {
  key: string
  links?: string[]
  /** Its PR's branch; empty until a run opens a PR. */
  branch?: string
  /** The run whose end closes it; none for one no run owns (a PR a person opened), which you close by hand. */
  owner_run?: string
  status: string
  created_at?: string
  /** The resources its runs created. */
  resources?: Resource[]
}

export interface Step {
  skipped_waits?: string[]
  id: number
  parent?: number
  round?: number
  workflow: string
  step_id: string
  kind: string
  status: string
  attempts: number
  next_try_at?: string
  output?: unknown
  error?: string
  started_at?: string
  ended_at?: string
  head?: string
  /** What an action step called, as its workflow wrote it: tracker.ticket.get. */
  action?: string
  /** The connector's operation that served it: jira.issue.get. */
  served_by?: string
}

export interface Attempt {
  step: number
  attempt: number
  status: string
  error?: string
  usage?: unknown
  started_at?: string
  ended_at?: string
  commit?: string
}

/** notice: something to know that needs no answer, such as a route step's child that failed while the route keeps waiting. */
export type InboxKind = 'question' | 'decision' | 'failed' | 'interrupted' | 'notice' | 'cleanup'

/** What an inbox item's body holds, by kind. */
export interface ItemBody {
  /** An agent's question: free text, Skip step and Abort besides the choices. */
  agent?: boolean
  question?: string
  message?: string
  choices?: string[]
  show?: string[]
  handoff?: unknown
  /** The raw error, word for word: a failed run's, or a failed child's. */
  error?: string
  failed_step?: number
  /** A route step's item: its timeout question, or a notice about a child. */
  route?: boolean
  /** A notice about a failed child that Retry can run again. */
  retry?: boolean
  /** A notice's details, in Markdown, and the link a step's notice (notify:) opens. */
  body?: string
  link?: string
}

/** A workflow that loaded before an update and doesn't now. */
export interface WorkflowNotice {
  /** The project's name. */
  project: string
  id: string
  name: string
  /** What's wrong, with the changelog's explanation. */
  problem: string
  created_at: string
}

export interface InboxItem {
  id: number
  run: string
  step?: number
  attempt?: number
  kind: InboxKind
  title: string
  body?: ItemBody
  status: 'open' | 'answered' | 'dismissed'
  answer?: { choice?: string; text?: string }
  created_at?: string
  answered_at?: string
}

export interface RunDetail {
  run: Run
  steps: Step[]
  inbox: InboxItem[]
  definition?: unknown
  versions?: Record<string, string>
  /** The agent usage of all the run's attempts, summed, as the runtimes report it. */
  usage?: unknown
  /** The trigger and event that started it; the event is gone once trimmed. */
  started_by?: { trigger: string; event?: ConnectorEvent }
  /** What its route step waits for, while it waits. */
  route_wait?: RouteWait
}

/** A route step waiting for events on its work item. */
export interface RouteWait {
  step: number
  work_item: string
  links?: string[]
  /** The event types its cases name. */
  events: string[]
  /** What an agent waits for, when its wait_for paused the run. */
  reason?: string
  /** An agent's conditions: an event and the resources it is about. */
  conditions?: { event: string; on: string[]; if?: string }[]
  since?: string
}

export interface RunEvent {
  id: number
  run: string
  seq: number
  at: string
  type: string
  step?: number
  attempt?: number
  data?: unknown
}

export interface Project {
  /** Stable: a rename changes only the name. The API and links name projects by it. */
  id: string
  name: string
  path: string
  broken?: string
}

export interface Problem {
  File?: string
  Line?: number
  Field?: string
  Message: string
  Warning?: boolean
}

export interface Input {
  name: string
  type: 'string' | 'number' | 'boolean' | 'enum' | 'object'
  required?: boolean
  description?: string
  values?: string[]
  options?: Record<string, { label?: string; description?: string }>
  label?: string
  has_default?: boolean
  default?: unknown
}

export type Origin = 'project' | 'shared' | 'builtin'

/** A workflow, custom connector, shared step, agent or prompt that differs from the version you accepted. */
export interface Change {
  kind: 'workflow' | 'connector' | 'step' | 'agent' | 'prompt'
  name: string
  origin: Origin
  path: string
  state: 'new' | 'modified' | 'deleted'
  /** Content hashes: accept the one you looked at. */
  current?: string
  accepted?: string
  problems?: Problem[]
}

/** One text file of a workflow's folder, such as workflow.yaml or prompts/implement.md. */
export interface WorkflowFile {
  path: string
  content: string
}

export interface ImportRequest {
  source: string
  kind: 'workflow' | 'agent'
  name: string
  targets?: Record<string, string>
  overwrite?: Record<string, string>
  /** Ends names without a target with the project's: implementer-citadel. */
  project_names?: boolean
  source_hashes?: Record<string, string>
}

export interface ImportItem {
  kind: 'workflow' | 'agent' | 'step' | 'prompt'
  name: string
  target: string
  reuse: boolean
  clash_hash?: string
  source_hash: string
  users?: string[]
}

export interface ImportPreview {
  agents?: Pick<AgentInfo, 'name' | 'description' | 'model' | 'problems'>[]
  workflows?: WorkflowInfo[]
  problems?: Problem[]
  names?: string[]
  files?: WorkflowFile[]
  items: ImportItem[] | null
  vars?: Record<string, string[]>
  agent_overrides?: string[]
}

/** A step of a parsed workflow, as the diagram draws it. */
export interface WorkflowStep {
  id: string
  kind: 'agent' | 'shell' | 'action' | 'ask_human' | 'branch' | 'uses' | 'route' | 'end' | ''
  name?: string
  agent?: { agent: string; prompt_file?: string; output_schema_file?: string }
  shell?: { command: string; allow_failure?: boolean }
  action?: { name: string }
  ask_human?: { message: string; choices?: { name: string; end?: string }[] }
  branch?: { name?: string; when?: string; else?: boolean; step?: WorkflowStep; end?: string }[]
  uses?: { workflow: string; repeat?: { until: string; max: unknown } }
  /** Waits for events on the run's work item, running a child for each, until a child's outcome is in done_when. */
  route?: { on: { event?: string; every?: string; if?: string; run: string }[]; done_when: string[]; timeout?: string }
  end?: string
  shared?: { name: string }
  pos: { File: string; Line: number; Column: number }
}

/** A workflow as parsed. */
export interface WorkflowDef {
  name: string
  description?: string
  inputs?: Input[]
  workspace?: string
  /** The step the workspace is prepared before, unless a parent workflow already prepared it; absent when no step needs it. */
  prepares_at?: string
  outcomes?: Record<string, string>
  steps: WorkflowStep[]
  source: { origin: Origin; path: string }
}

/** What checking a workflow finds: the workflow and its children as far as they parse, and problems. */
export interface WorkflowCheck {
  workflows: Record<string, WorkflowDef>
  problems?: Problem[]
}

/** A workflow's folder as the editor opens it. */
export interface WorkflowDoc extends WorkflowCheck {
  name: string
  /** Its identity, which renaming it doesn't change; empty until Minimill first saves it. */
  id?: string
  source: { origin: Origin; path: string }
  /** The folder's version: pass it back to save or delete it. */
  hash: string
  files: WorkflowFile[]
  /** Files that aren't text, which saving keeps. */
  other?: string[]
  used_by: string[]
}

/** A workflow's folder as you save it; hash is the version you edited, empty to create one. */
export interface WorkflowEdit {
  origin?: 'project' | 'shared'
  files: WorkflowFile[]
  hash?: string
}

/** One folder of a change set: a workflow written or deleted with others, all or nothing. */
export interface WorkflowChange {
  name: string
  origin: 'project' | 'shared'
  files?: WorkflowFile[]
  delete?: boolean
  /** The version it starts from; empty for a new one. */
  hash?: string
}

/** What applying a change replaced, to undo it. */
export interface AppliedChange {
  name: string
  origin: 'project' | 'shared'
  hash?: string
  existed: boolean
  before?: WorkflowFile[]
}

/** A switch below a tool group's: Minimill's optional tools, or a connector's reads and writes. */
export interface AgentToolPart {
  id: string
  label: string
  tools: string[]
}

/** A source of tools an agent can have in a project: Minimill's own, or a connector's. */
export interface AgentToolGroup {
  id: string
  label: string
  /** Its tools, when it has no parts. */
  tools?: string[]
  parts?: AgentToolPart[]
}

/** An agent as the agents page shows it. */
export interface AgentInfo {
  name: string
  description?: string
  /** The runtime its file names; empty for the project's default. */
  runtime?: string
  /** The runtime it runs on in this project, after defaults and overrides. */
  runs_on: string
  model?: string
  max_running?: number
  permissions?: Record<string, unknown>
  /** The tools it turns off, such as linear, notion.write or minimill.ask_human; empty for none. */
  disable_tools?: string[]
  /** Keeps it from the MCP servers set up in its runtime: only Minimill's tools. */
  disable_external_mcps?: boolean
  instructions: string
  source: { origin: Origin; path: string }
  /** The file's version: pass it back to edit or delete this version. */
  hash: string
  /** The agent of the same name this one hides, such as a built-in. */
  used_by: string[]
  problems?: Problem[]
  /** Why its runtime can't start (not installed), or empty. */
  runtime_error?: string
}

/** An agent as you save it; hash is the version you edited, empty to create one. */
export interface AgentEdit {
  origin: 'project' | 'shared'
  description?: string
  /** Empty for the project's default. */
  runtime?: string
  model?: string
  instructions: string
  /** How many of it may run at once; empty for no limit of its own. */
  max_running?: number
  /** The tools it turns off; empty for none. */
  disable_tools?: string[]
  /** Keeps it from the MCP servers set up in its runtime. */
  disable_external_mcps?: boolean
  hash?: string
}

export interface WorkflowInfo {
  name: string
  runs?: number
  used_by?: string[]
  id?: string
  description?: string
  source: { origin: Origin; path: string }
  startable: boolean
  /** It continues a work item's PR branch: starting it needs the work item. */
  continues_work_item?: boolean
  inputs?: Input[]
  vars?: { name: string; default: unknown; label?: string; description?: string }[]
  problems?: Problem[]
  changes?: Change[]
}

export interface Diff {
  from: string
  /** Empty: the working tree, while the step runs or when nothing ran after it. */
  to?: string
  patch: string
}

/** One line of an agent attempt's transcript.jsonl. */
export interface TranscriptLine {
  session: number
  at: string
  /** ACP's session update kind, or Minimill's: prompt, mcp, permission. */
  kind: string
  text?: string
  data?: Record<string, unknown>
}

/** An agent session on a run, as the daemon prepared it. */
export interface Session {
  workspace: string
  branch: string
  /** The workspace had been deleted: it's a new clone of the pushed branch, or of the base. */
  recreated?: boolean
  /** The run is still going: its next step needs the workspace clean. */
  active?: boolean
  brief: string
  mcp_config: string
  command: string
  script: string
}

/** What first-run setup needs (GET /api/setup). */
/** A kind of model login a runtime takes in strict mode. */
export interface LoginKind {
  kind: string
  label: string
  /** How to get one, in a sentence. */
  help: string
}

export interface Setup {
  /** `install_command` is the command that installs a missing adapter, if it has one. */
  runtimes: { name: string; error?: string; install_command?: string; logins?: LoginKind[] }[]
  /** The default runtime in your settings. */
  runtime: string
  projects: number
  /** There's a project and the default runtime can start. */
  ready: boolean
}

export interface Credential {
  kind: 'token' | 'basic'
  username?: string
  ref: string
}

/** Settings as a settings file holds them: every key optional. */
export interface SettingsDoc {
  runtime?: string
  git?: { user_name?: string; user_email?: string }
  connectors?: Record<string, { config?: Record<string, unknown>; credential?: Credential }>
  env?: { pass?: string[] }
  limits?: { agents?: number }
  base?: string
  commands?: Record<string, string>
  setup?: string
  /** The rule that finds a run's base branch in a ticket field. */
  base_from_ticket?: BaseRule
  /** Settings for agent runtimes, by name: the model login strict mode uses. */
  runtimes?: Record<string, { login?: RuntimeLogin }>
  /** Strict mode for the project's runs. Default: off. */
  strict?: boolean
  /** Ids (wf_…) of workflows that don't run in strict mode while the project's is on. */
  strict_off?: string[]
  /** Days to keep a run's data after it ended, or "forever". Default: 28 days. */
  keep_run_data?: number | 'forever'
  /** Keys the settings page doesn't edit (agents, workflows) are kept as they are. */
  [key: string]: unknown
}

/** A runtime's model login: a secret reference, never a value. */
export interface RuntimeLogin {
  kind: string
  ref: string
}

/** The layered settings that apply to a project. */
export interface EffectiveSettings {
  path: string
  /** The files applied, outermost first. */
  sources?: string[]
  runtime: string
  connectors?: Record<string, { name: string; scope: string; config?: Record<string, unknown>; credential?: Credential }>
  /** The connector that serves an interface, by interface: tracker → linear. */
  interfaces?: Record<string, string>
  git: { user_name?: string; user_email?: string }
  env: { pass?: string[] }
  repo: { base?: string; commands?: Record<string, string>; setup?: string }
  runtimes?: Record<string, { login?: RuntimeLogin }>
  strict?: boolean
  agent_limits?: { scope: string; max: number }[]
}

/** A project's own settings file and what applies to the project. */
export interface ProjectSettings {
  strict_notices?: Record<string, string>
  strict_unavailable?: string
  project: string
  file: string
  /** The file's version; empty while there's no file. */
  hash?: string
  settings: SettingsDoc
  yaml: string
  effective?: EffectiveSettings
  problems?: Problem[]
  /** Commands the checkout's own files suggest that nothing sets yet, such as test: make test. */
  detected?: Record<string, string>
  /** The identity git gives in the checkout: what commits use when the settings set none. */
  checkout_git?: { user_name?: string; user_email?: string }
}

/** Where a project's tickets name their base branch. */
export interface BaseRule {
  /** A text field or list of text in the tracker's tickets. */
  field: string
  /** Go regex syntax. */
  regex: string
  /** A template with $1, $2… for the regex's groups. */
  branch?: string
}

/** What a base branch rule gives for a ticket; error when the ticket can't be read. */
export interface BaseRuleTest {
  ticket?: string
  field?: string
  /** The field's value as the ticket has it; null if it has none. */
  value?: unknown
  /** The text the regex matched in; missing if nothing matched. */
  matched?: string
  /** Missing when the rule gives no branch. */
  branch?: string
  error?: string
}

/** A runtime or connector test: a failed test is an answer, not an error. */
export interface TestResult {
  ok: boolean
  error?: string
  /** A connector's: the name or login its credential belongs to. */
  account?: string
}

/** The models a runtime offers, as its session lists them; error says why there's no list. */
export interface RuntimeModels {
  /** The runtime's default. */
  current?: string
  models: { value: string; name: string; description?: string }[]
  error?: string
}

/** A change the chief of staff proposes, applied only when you say so. */
export interface Proposal {
  kind: 'workflow' | 'agent' | 'settings' | 'trigger' | 'import'
  import_items?: ImportItem[]
  name: string
  summary: string
  /** A unified diff from what was there when it proposed it to what applying saves. */
  diff: string
  status: 'open' | 'applied' | 'discarded' | 'undone'
  /** Why applying (or undoing) it failed. */
  error?: string
  /** A workflow proposal: the workflow first, then the child workflows it creates, changes or deletes. */
  changes?: WorkflowChange[]
  applied?: AppliedChange[]
  /** A workflow proposal from before change sets. */
  workflow?: WorkflowEdit
  agent?: AgentEdit & { name: string }
  settings?: SettingsDoc
  settings_hash?: string
  /** A trigger proposal: the trigger as it would be saved (none for a delete), as it was when proposed (none for a new one), and as applying saved it. */
  trigger?: Trigger
  trigger_before?: Trigger
  trigger_saved?: Trigger
}

export interface ChiefMessage {
  id: string
  at: string
  role: 'user' | 'assistant' | 'proposal' | 'error'
  text?: string
  /** What the agent is doing while it answers: its last tool call. */
  activity?: string
  proposal?: Proposal
}

/** A chat with the chief of staff: a project's, or one about a workflow (its topic). */
export interface Conversation {
  project: string
  /** Empty for the project's; workflow:<name>, or new:<id> for a workflow being created. */
  topic?: string
  messages: ChiefMessage[]
  /** The agent is answering. */
  busy: boolean
}

/** Where you are in the GUI when you send a message. */
export interface ChiefPage {
  path?: string
  workflow?: string
  draft?: WorkflowFile[]
  run?: string
  /** The name you gave the workflow you're creating. */
  name?: string
}

/** How polling a connector scope is going. */
export interface PollStatus {
  scope: string
  connector: string
  every_seconds: number
  watches: string[]
  last_poll?: string
  last_error?: string
  failures?: number
  next_poll: string
  /** Events the last poll dropped, and why: they broke their interface's schema. */
  rejected?: string[]
}

/** One connector in one scope: the folder whose config gives it. */
export interface ConnectorSummary {
  name: string
  scope: string
  projects: string[]
  triggers: number
  events_last_day: number
  /** Missing when no trigger needs it polled. */
  poll?: PollStatus
}

/** A connector a project can use, and where it comes from. */
export interface ProjectConnector {
  name: string
  /** builtin, the project's own folder, or the global one (~/.minimill/connectors/). */
  origin: 'builtin' | 'project' | 'global'
  /** A custom connector's folder. */
  path?: string
  /** A project connector that was also shared with all projects. */
  also_global?: boolean
  /** Empty when it's accepted as it is; else the change waiting for approval. */
  state?: 'new' | 'modified' | 'deleted'
  current?: string
  accepted?: string
  /** Why it can't run now; empty if it can. */
  unavailable?: string
  problems?: Problem[]
}

/** An event a connector reported. */
export interface ConnectorEvent {
  scope: string
  id: string
  type: string
  resource: string
  occurred_at?: string
  received_at?: string
  links?: string[]
  payload: Record<string, unknown>
  watches?: string[]
}

/** A JSON schema, as much of it as the page reads. */
export interface JsonSchema {
  type?: string
  description?: string
  required?: string[]
  properties?: Record<string, JsonSchema>
  items?: JsonSchema
  enum?: unknown[]
  /** A map's values: an object keyed by anything, such as reviews by login. */
  additionalProperties?: JsonSchema | boolean
}

/** An event type a connector reports. */
export interface EventInfo {
  type: string
  /** The event is about no item, such as a branch update. */
  no_key?: boolean
  description?: string
  /** Empty when triggers can't use it yet, unless it has a resource. */
  query?: string
  /** The kind of resource it's about, such as pr: a trigger on it finds its work item by the link a run made. */
  resource?: string
  /** The interface event it implements, such as code_host.checks.completed: a trigger can name either. */
  interface?: string
  /** What a trigger on the interface event gives in on.with. */
  interface_input?: JsonSchema
  query_input?: JsonSchema
  payload_schema?: JsonSchema
  example?: Record<string, unknown>
  latest?: ConnectorEvent
}

/** A setting of a connector, as a form field: from its manifest. */
export interface ConfigField {
  key: string
  label: string
  help?: string
  required?: boolean
  /** Folded away under "More options": most people leave it empty. */
  advanced?: boolean
}

/** A connector that can be configured, as its manifest describes it. */
/** How to get a connector's credential, from its manifest. */
export interface CredentialHelp {
  /** What kind of token, in one line. */
  help: string
  /** The page where you make one. */
  token_url?: string
  /** Exactly how, in order. */
  steps?: string[]
  /** The variable a pasted token is kept under in the project's .env. */
  env_name?: string
  /** A login you may already have, instead of a token: its reference is prefix + account. */
  login?: { label: string; help?: string; prefix: string; account: ConfigField }
  ref_hint?: string
  username?: ConfigField
}

export interface ConnectorKind {
  name: string
  label: string
  config: ConfigField[]
  credential: CredentialHelp
  auth: string[]
  /** The interfaces it implements: tracker, code_host. */
  implements: string[]
  /** What it calls its resources, by resource: task → task/tasks. */
  nouns: Record<string, { noun: string; plural: string }>
  /** Its event types: the resource each is about, and the interface event it implements. no_key: it's about no item, such as a branch's update. */
  events: Record<string, { resource?: string; interface?: string; no_key?: boolean }>
  /** The interface operations it implements, to its own: tracker.ticket.get → task.get. */
  operations: Record<string, string>
  /** Its own reads and actions, by name. */
  reads?: string[]
  actions?: string[]
}

/** An interface: a contract several connectors implement. */
export interface InterfaceKind {
  name: string
  description: string
  label: string
  question: string
  /** What its items are called when no connector is chosen: ticket, PR. */
  noun: string
  events: { event: string; description: string }[]
}

export interface Kinds {
  connectors: ConnectorKind[]
  interfaces: InterfaceKind[]
}

export interface ConnectorDetail {
  name: string
  version: string
  events: EventInfo[]
  /** What a workflow's action steps call: actions change things, reads only fetch. */
  actions: OperationInfo[]
  reads: OperationInfo[]
  scopes: ConnectorSummary[]
}

/** An action or read a connector offers; a workflow calls it as <connector>.<name>. */
export interface OperationInfo {
  name: string
  description?: string
  input_schema?: JsonSchema
  output_schema?: JsonSchema
}

/** A trigger: when an event happens and its filter holds, run a workflow on a project. */
export interface Trigger {
  id: string
  enabled: boolean
  /** The workflow's name, or its id when writing. */
  workflow: string
  workflow_id?: string
  /** The project's id; as the file has it if the project is unknown. */
  project: string
  /** The project's name; empty if it's unknown. */
  project_name?: string
  on: { event: string; with?: Record<string, unknown>; if?: string }
  /** match 'links': the work item a run linked to the event's resource, such as its PR. */
  work_item: { key?: string; create?: boolean; match?: string }
  inputs?: Record<string, string>
  repeat?: '' | 'never' | 'after_failure' | 'always'
  when?: string
  broken?: string
}

/** What a trigger did with an event; "delivered" went to a run waiting for it (trigger "run:<id>"). */
export interface Decision {
  trigger: string
  outcome: string
  reason?: string
  run?: string
  work_item?: string
  /** Every check; none for a delivery or a decision from before checks were kept. */
  checks?: Check[]
}

export interface TriggerProblem {
  field?: string
  message: string
}

/** What checking a trigger found, tried on the latest real event or the example. */
export interface TriggerCheck {
  problems?: TriggerProblem[]
  event?: ConnectorEvent
  example?: boolean
  runs: boolean
  reason?: string
  work_item?: string
  inputs?: Record<string, unknown>
}

/** A ticket that matches a trigger's query now, and what the trigger would do with it. */
export interface CurrentTicket {
  event: ConnectorEvent
  runs: boolean
  reason?: string
  work_item?: string
  inputs?: Record<string, unknown>
  /** The run that already ran on it, when the repeat policy stops another. */
  ran?: string
  /** Every check the trigger made on it, in order. */
  checks?: Check[]
}

/** One check a trigger made on an event. */
export interface Check {
  name: 'on' | 'config' | 'age' | 'if' | 'work_item' | 'repeat' | 'when' | 'inputs' | 'start'
  status: 'passed' | 'failed' | 'not_reached'
  reason?: string
  /** The trigger's field at fault, when the trigger itself is wrong. */
  field?: string
  /** The condition or template it evaluated. */
  expr?: string
  /** What it used: fields by path, the work item's key, the inputs. */
  values?: Record<string, unknown>
  /** The run the repeat policy counts, or the run it started. */
  run?: string
}

/** One connector a dry run asked, and what it answered. */
export interface TestSource {
  connector: string
  scope: string
  event: string
  account?: string
  query: string
  with?: Record<string, unknown>
  asked_at: string
  count: number
  error?: string
}

/** A dry run of a trigger on what matches its query now. */
export interface TriggerTest {
  sources: TestSource[]
  tickets: CurrentTicket[]
}

/** A decision a trigger made on a real event, with every check. */
export interface TriggerDecision {
  event?: ConnectorEvent
  outcome: string
  reason?: string
  run?: string
  work_item?: string
  decided_at: string
  checks: Check[]
}

export type AttemptFile = 'transcript' | 'output' | 'setup'

export const attemptFileUrl = (run: string, step: number, attempt: number, file: AttemptFile) =>
  `/api/runs/${encodeURIComponent(run)}/steps/${step}/attempts/${attempt}/${file}`

export interface Answer {
  choice?: string
  text?: string
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly problems: Problem[] = [],
    readonly workflows: string[] = [],
  ) {
    super(message)
  }
}

/** Set when the daemon refuses the token: the GUI wasn't opened with `minimill ui`. */
export const unauthorized = ref(false)

/** The id of the newest event when a read began. */
export interface Read<T> {
  data: T
  lastEvent: number
}

async function call<T>(method: string, path: string, body?: unknown): Promise<Read<T>> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.status === 401) unauthorized.value = true
  if (!res.ok) {
    let msg = `${res.status} ${res.statusText}`
    let problems: Problem[] = []
    let workflows: string[] = []
    try {
      const e = await res.json()
      msg = e.error ?? msg
      problems = e.problems ?? []
      workflows = e.workflows ?? []
    } catch {
      // not JSON
    }
    throw new ApiError(res.status, msg, problems, workflows)
  }
  const lastEvent = Number(res.headers.get('Minimill-Last-Event') ?? 0)
  const data = res.status === 204 ? (undefined as T) : ((await res.json()) as T)
  return { data, lastEvent }
}

const q = (params: Record<string, string | number | undefined>) => {
  const s = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') s.set(k, String(v))
  const str = s.toString()
  return str ? `?${str}` : ''
}

const p = (project: string) => `/api/projects/${encodeURIComponent(project)}`

function chiefURL(project: string, rest: string, topic: string): string {
  return `/api/projects/${encodeURIComponent(project)}/chief${rest}${topic ? `?topic=${encodeURIComponent(topic)}` : ''}`
}

export const api = {
  setup: () => call<Setup>('GET', '/api/setup'),
  // Kept for projectName, so any page can show a project's name.
  projects: () =>
    call<Project[]>('GET', '/api/projects').then((r) => {
      rememberProjects(r.data)
      return r
    }),
  addProject: (path: string, name?: string) => call<Project>('POST', '/api/projects', { path, name: name || undefined }),
  removeProject: (project: string) => call<void>('DELETE', p(project)),
  /** Whether pickFolder can show a dialog where Minimill runs. */
  canPickFolder: () => call<{ available: boolean }>('GET', '/api/pick-folder'),
  /** Shows the folder dialog on your screen; path is empty if you cancel. */
  pickFolder: () => call<{ path: string; cancelled: boolean }>('POST', '/api/pick-folder', {}),
  projectSettings: (project: string) => call<ProjectSettings>('GET', `${p(project)}/settings`),
  /** Replaces the project's settings; hash is the version you edited, empty to create the file. */
  saveProjectSettings: (project: string, settings: SettingsDoc, hash?: string) =>
    call<ProjectSettings>('PUT', `${p(project)}/settings`, { settings, hash: hash || undefined }),
  importProjectSettings: (project: string, yaml: string, hash?: string) =>
    call<ProjectSettings>('POST', `${p(project)}/settings/import`, { yaml, hash: hash || undefined }),
  exportSettingsUrl: (project: string) => `${p(project)}/settings/export`,
  /** Keeps a token in the keychain; returns the reference to put in the settings. */
  /** Saves a pasted token: in the project's .env file (under name), or the keychain. */
  storeSecret: (project: string, connector: string, value: string, store?: 'dotenv' | 'keychain', name?: string) =>
    call<{ ref: string }>('POST', `${p(project)}/secrets`, { connector, value, store, name }),
  runtimeModels: (runtime: string) => call<RuntimeModels>('GET', `/api/runtimes/${encodeURIComponent(runtime)}/models`),
  testRuntime: (runtime: string) => call<TestResult>('POST', `/api/runtimes/${encodeURIComponent(runtime)}/test`, {}),
  /** The connectors the project can use: built-in, its own and global ones. */
  projectConnectors: (project: string) => call<{ connectors: ProjectConnector[] }>('GET', `${p(project)}/connectors`),
  /** Copies the project's connector to the global folder, accepted. */
  shareConnector: (project: string, connector: string) =>
    call<ProjectConnector>('POST', `${p(project)}/connectors/${encodeURIComponent(connector)}/share`, {}),
  /** Deletes a custom connector: the project's own folder, else the global one. */
  deleteConnector: (project: string, connector: string) => call<void>('DELETE', `${p(project)}/connectors/${encodeURIComponent(connector)}`),
  testConnector: (project: string, connector: string) =>
    call<TestResult>('POST', `${p(project)}/connectors/${encodeURIComponent(connector)}/test`, {}),
  /** Applies a base branch rule to a ticket: rule is the form's draft, else the saved one. */
  testBaseRule: (project: string, ticket: string, rule?: BaseRule) =>
    call<BaseRuleTest>('POST', `${p(project)}/base-rule/test`, { ticket, rule }),
  renameProject: (project: string, to: string) => call<Project>('POST', `/api/projects/${encodeURIComponent(project)}/rename`, { to }),
  workflows: (project: string) => call<WorkflowInfo[]>('GET', `/api/projects/${encodeURIComponent(project)}/workflows`),
  previewImport: (project: string, req: ImportRequest) => call<ImportPreview>('POST', `${p(project)}/imports/preview`, req),
  importDefinition: (project: string, req: ImportRequest) => call<ImportPreview>('POST', `${p(project)}/imports`, req),
  runs: (f: { project?: string; workflow?: string; status?: string; limit?: number } = {}) => call<Run[]>('GET', `/api/runs${q(f)}`),
  changes: (project: string) => call<Change[]>('GET', `/api/projects/${encodeURIComponent(project)}/changes`),
  changeDiff: (project: string, c: Pick<Change, 'kind' | 'name'>) =>
    call<{ patch: string }>(
      'GET',
      `/api/projects/${encodeURIComponent(project)}/changes/${c.kind}/${encodeURIComponent(c.name)}/diff`,
    ),
  /** Accepts a change at the version you looked at; 409 if it changed again since. */
  accept: (project: string, c: Pick<Change, 'kind' | 'name' | 'current'>) =>
    call<void>('POST', `/api/projects/${encodeURIComponent(project)}/accept`, { kind: c.kind, name: c.name, hash: c.current ?? '' }),
  /** Puts a change's files back to the accepted version, or deletes a new one; 409 if it changed again since. */
  decline: (project: string, c: Pick<Change, 'kind' | 'name' | 'current'>) =>
    call<void>('POST', `/api/projects/${encodeURIComponent(project)}/decline`, { kind: c.kind, name: c.name, hash: c.current ?? '' }),
  run: (id: string) => call<RunDetail>('GET', `/api/runs/${encodeURIComponent(id)}`),
  attempts: (run: string, step: number) =>
    call<Attempt[]>('GET', `/api/runs/${encodeURIComponent(run)}/steps/${step}/attempts`),
  inbox: (f: { status?: string; run?: string } = {}) => call<InboxItem[]>('GET', `/api/inbox${q(f)}`),
  workflowNotices: () => call<WorkflowNotice[]>('GET', '/api/workflow-notices'),
  workflow: (project: string, name: string) =>
    call<WorkflowDoc>('GET', `/api/projects/${encodeURIComponent(project)}/workflows/${encodeURIComponent(name)}`),
  /** Checks a draft without saving it; problems in it are the answer. */
  checkWorkflow: (project: string, name: string, edit: WorkflowEdit) =>
    call<WorkflowCheck>('POST', `/api/projects/${encodeURIComponent(project)}/workflows/${encodeURIComponent(name)}/check`, edit),
  checkWorkflowChanges: (project: string, root: string, changes: WorkflowChange[]) =>
    call<WorkflowCheck>('POST', `/api/projects/${encodeURIComponent(project)}/workflow-changes/check`, { root, changes }),
  /** Gives a workflow another name, keeping its id; the workflows that use it follow. 409 if it changed since. */
  renameWorkflow: (project: string, name: string, to: string, hash: string) =>
    call<WorkflowDoc>('POST', `/api/projects/${encodeURIComponent(project)}/workflows/${encodeURIComponent(name)}/rename`, { to, hash }),
  /** Writes a change set, all or nothing; 409 if a folder changed since. */
  applyWorkflowChanges: (project: string, changes: WorkflowChange[]) =>
    call<{ applied: AppliedChange[] }>('POST', `/api/projects/${encodeURIComponent(project)}/workflow-changes`, { changes }),
  saveWorkflow: (project: string, name: string, edit: WorkflowEdit) =>
    call<WorkflowDoc>('PUT', `/api/projects/${encodeURIComponent(project)}/workflows/${encodeURIComponent(name)}`, edit),
  deleteWorkflow: (project: string, w: Pick<WorkflowDoc, 'name' | 'hash' | 'source'>) =>
    call<void>(
      'DELETE',
      `/api/projects/${encodeURIComponent(project)}/workflows/${encodeURIComponent(w.name)}?${new URLSearchParams({ origin: w.source.origin, hash: w.hash })}`,
    ),
  agents: (project: string) => call<AgentInfo[]>('GET', `/api/projects/${encodeURIComponent(project)}/agents`),
  agentTools: (project: string) => call<AgentToolGroup[]>('GET', `/api/projects/${encodeURIComponent(project)}/agent-tools`),
  saveAgent: (project: string, name: string, edit: AgentEdit) =>
    call<AgentInfo>('PUT', `/api/projects/${encodeURIComponent(project)}/agents/${encodeURIComponent(name)}`, edit),
  deleteAgent: (project: string, a: Pick<AgentInfo, 'name' | 'hash' | 'source'>) =>
    call<void>(
      'DELETE',
      `/api/projects/${encodeURIComponent(project)}/agents/${encodeURIComponent(a.name)}?${new URLSearchParams({ origin: a.source.origin, hash: a.hash })}`,
    ),
  runDiff: (run: string) => call<Diff>('GET', `/api/runs/${encodeURIComponent(run)}/diff`),
  diff: (run: string, step: number) => call<Diff>('GET', `/api/runs/${encodeURIComponent(run)}/steps/${step}/diff`),
  /** An attempt's whole lines past a byte offset, and the offset to ask from next. */
  fileFrom: async (run: string, step: number, attempt: number, file: AttemptFile, from: number) => {
    const res = await fetch(`${attemptFileUrl(run, step, attempt, file)}?from=${from}`)
    if (res.status === 401) unauthorized.value = true
    if (!res.ok) throw new ApiError(res.status, `${res.status} ${res.statusText}`)
    return { text: await res.text(), next: Number(res.headers.get('Minimill-Next-Offset') ?? from) }
  },
  /** An attempt's file as text: empty until the step writes it. */
  file: async (run: string, step: number, attempt: number, file: AttemptFile): Promise<string> => {
    const res = await fetch(attemptFileUrl(run, step, attempt, file))
    if (res.status === 401) unauthorized.value = true
    if (!res.ok) throw new ApiError(res.status, `${res.status} ${res.statusText}`)
    return res.text()
  },

  /** A run's file as text, for the text, CSV and Markdown viewers. */
  runFileText: async (run: string, file: number): Promise<string> => {
    const res = await fetch(runFileUrl(run, file))
    if (res.status === 401) unauthorized.value = true
    if (!res.ok) throw new ApiError(res.status, `${res.status} ${res.statusText}`)
    return res.text()
  },

  workItems: (project: string) => call<WorkItem[]>('GET', `/api/projects/${encodeURIComponent(project)}/work-items`),
  startRun: (req: { project: string; workflow: string; inputs?: Record<string, unknown>; vars?: Record<string, unknown>; work_item?: string }) =>
    call<{ id: string }>('POST', '/api/runs', req),
  cancel: (run: string, reason = '') => call<void>('POST', `/api/runs/${encodeURIComponent(run)}/cancel`, { reason }),
  /** Stops a running agent or shell step and goes on with the run. */
  skipStep: (run: string, step: number) => call<void>('POST', `/api/runs/${encodeURIComponent(run)}/steps/${step}/skip`, {}),
  retry: (run: string, step: number) => call<void>('POST', `/api/runs/${encodeURIComponent(run)}/retry`, { step }),
  answer: (item: number, a: Answer) => call<void>('POST', `/api/inbox/${item}/answer`, a),
  /** Prepares an agent session on the run. */
  session: (run: string) => call<Session>('POST', `/api/runs/${encodeURIComponent(run)}/session`),
  dismiss: (item: number) => call<void>('POST', `/api/inbox/${item}/dismiss`, {}),
  /** Runs a route step's failed child again, from its notice; the notice closes. */
  retryChild: (item: number) => call<void>('POST', `/api/inbox/${item}/retry`, {}),
  /** Ends a run's waiting route step with the outcome marked_done. */
  /** Ends the wait you see. The daemon refuses if the run has moved on from it. */
  markDone: (run: string, wait: RouteWait) =>
    call<void>('POST', `/api/runs/${encodeURIComponent(run)}/mark-done`, { step: wait.step, since: wait.since }),
  /** Closes a work item no run owns, such as a PR a person opened. */
  closeWorkItem: (key: string) => call<void>('POST', '/api/work-items/close', { key }),

  connectors: () => call<{ connectors: ConnectorSummary[] }>('GET', '/api/connectors'),
  /** The connectors that can be configured, and the interfaces, from their manifests. */
  connectorKinds: () => call<Kinds>('GET', '/api/connector-kinds'),
  /** project: its own connector, else a global or built-in one. */
  connector: (name: string, project?: string) =>
    call<{ connector: ConnectorDetail; triggers: Trigger[] }>('GET', `/api/connectors/${encodeURIComponent(name)}${project ? `?project=${encodeURIComponent(project)}` : ''}`),
  pollConnector: (name: string) => call<void>('POST', `/api/connectors/${encodeURIComponent(name)}/poll`, {}),
  connectorEvents: (f: { connector?: string; type?: string; project?: string; limit?: number; page?: number } = {}) =>
    call<{ events: (ConnectorEvent & { decisions: Decision[] })[]; total?: number; page?: number }>('GET', `/api/connector-events${q(f)}`),
  /** Every trigger, and the file's version to write with. */
  triggers: () => call<{ version: string; triggers: Trigger[] }>('GET', '/api/triggers'),
  /** Creates a trigger (no id) or replaces one; 409 if the file changed since version, 422 with problems. */
  saveTrigger: (t: Trigger, version: string) =>
    t.id
      ? call<{ trigger: Trigger; version: string }>('PUT', `/api/triggers/${encodeURIComponent(t.id)}`, { trigger: t, version })
      : call<{ trigger: Trigger; version: string }>('POST', '/api/triggers', { trigger: t, version }),
  enableTrigger: (id: string, enabled: boolean, version: string) =>
    call<{ trigger: Trigger; version: string }>('POST', `/api/triggers/${encodeURIComponent(id)}/enable`, { enabled, version }),
  deleteTrigger: (id: string, version: string) => call<void>('DELETE', `/api/triggers/${encodeURIComponent(id)}${q({ version })}`),
  /** The tickets that match a trigger's query now; works for one that's off. */
  currentTickets: (id: string) => call<TriggerTest>('GET', `/api/triggers/${encodeURIComponent(id)}/current`),
  /** A dry run of a trigger as the dialog has it, saved or not; changed pretends those fields changed. */
  testTrigger: (t: Trigger, changed: string[] = []) => call<TriggerTest>('POST', '/api/triggers/test', { trigger: t, changed }),
  /** A trigger's latest decisions on real events, newest first. */
  triggerDecisions: (id: string, limit = 20) =>
    call<{ decisions: TriggerDecision[] }>('GET', `/api/triggers/${encodeURIComponent(id)}/decisions${q({ limit })}`),
  /** Runs an enabled trigger on the tickets chosen, by event id; missing ones changed since. */
  runCurrent: (id: string, events: string[]) =>
    call<{ missing: string[] }>('POST', `/api/triggers/${encodeURIComponent(id)}/run-current`, { events }),
  checkTrigger: (t: Trigger) => call<TriggerCheck>('POST', '/api/triggers/check', { trigger: t }),

  chief: (project: string, topic = '') => call<Conversation>('GET', chiefURL(project, '', topic)),
  /** Sends a message; the answer arrives in the conversation. 409 while it's still answering. */
  chiefSend: (project: string, text: string, page: ChiefPage = {}, topic = '') =>
    call<Conversation>('POST', chiefURL(project, '/messages', topic), { text, page }),
  chiefCancel: (project: string, topic = '') => call<Conversation>('POST', chiefURL(project, '/cancel', topic)),
  /** Starts a new conversation. */
  chiefReset: (project: string, topic = '') => call<Conversation>('DELETE', chiefURL(project, '', topic)),
  /** Saves a proposal with the version it started from; 409 if a file changed since. A new workflow's conversation comes back as the workflow's. */
  chiefApply: (project: string, id: string, topic = '') =>
    call<Conversation>('POST', chiefURL(project, `/proposals/${encodeURIComponent(id)}/apply`, topic)),
  /** Puts back what an applied workflow proposal changed; 409 if it changed since. */
  chiefUndo: (project: string, id: string, topic = '') =>
    call<Conversation>('POST', chiefURL(project, `/proposals/${encodeURIComponent(id)}/undo`, topic)),
  /** Moves a workflow's conversation from its name to its id, once it has one. Does nothing for an empty one. */
  chiefMove: (project: string, topic: string, to: string) => call<Conversation>('POST', chiefURL(project, '/move', topic), { topic: to }),
  chiefDiscard: (project: string, id: string, topic = '') =>
    call<Conversation>('POST', chiefURL(project, `/proposals/${encodeURIComponent(id)}/discard`, topic)),
}
