# GUI style guide

For changes in `web/`. Views are in `web/src/views/`, widgets in `components/`, logic in plain `.ts` files with `.test.ts` next to them. Tokens and global rules are in `web/src/style.css`.

## Principles

1. **One primary action per view.** One filled button shows the main next step. Everything else is secondary or quiet.
2. **Colour carries meaning, never decoration.** Each hue means one thing everywhere (see [Colour](#colour)).
3. **Show the state once.** An error, status or value appears in one place per view, with a link to the details.
4. **Readable names before raw ids.** Show titles; the id goes in a tooltip or a copy button.
5. **Same pattern, same component.** A page header, a list row, a tab bar, a field: each has one component, used everywhere.
6. **Keyboard first, visible focus.** Everything interactive is reachable and shows the focus ring.
7. **Desktop first, never broken.** Laid out for 1280 px and up, usable down to 768 px, readable on a phone.

## Tokens

Use the tokens in `style.css`, never raw sizes or colours. Light and dark come from the same names (`data-theme` on `<html>`).

| What | Tokens | Notes |
|---|---|---|
| Type | `--text-xs` 11, `--text-sm` 12, `--text-base` 14, `--text-md` 16, `--text-lg` 20, `--text-xl` 24 (with `--leading-*`) | xs: badges, table headers. sm: metadata, timestamps. base: body, fields, buttons. md: card and dialog titles. lg: page titles. xl: empty states and first run only. Weights 400, 500, 600. |
| Space | `--space-1` 4 … `--space-10` 40 | Card padding `--space-4`. Between page sections `--space-8`; heading to content `--space-2`. Form: `--space-4` between fields, `--space-1` label to input. |
| Radius | `--radius-sm` 4 (badges, chips, checkboxes), `--radius` 6 (buttons, inputs, menus), `--radius-lg` 10 (cards, dialogs, panels) | `999px` for pills only. |
| Elevation | `--shadow-sm` (menus, popovers), `--shadow-md` (drawers), `--shadow-lg` (dialogs) | In dark mode, prefer a lighter surface and a border over a stronger shadow. |
| Controls | `--control-sm` 28, `--control` 32, `--control-lg` 40 | Buttons, inputs and selects in one row share a height. |
| Layout | `--sidebar-w`, `--page-narrow` 720 (forms: start a run, settings, agent editor), `--page` 1120 (lists), full width (run page, workflow editor) | One width per page type. |

**Fonts.** `--sans` for everything people read, names included: step, workflow and agent names are names. `--mono` only where the exact characters matter: code, paths, ids, keys, commands, log output.

**Headings** are sentence case, `--text-sm` weight 600 for section headings, no uppercase and no letter spacing.

## Colour

Neutrals: `--bg`, `--surface`, `--surface-2` (nested panels, table headers, code blocks), `--sidebar`, `--hover`, `--selected`, `--border`, `--border-strong`, `--text`, `--text-2`, `--muted`.

One hue, one meaning:

| Meaning | Tokens | Where |
|---|---|---|
| Interactive | `--accent`, `--link` | Links, focus ring, selected tab |
| Primary action | `--positive` (indigo) | The primary button only, so it never looks like a Succeeded badge |
| Success | `--ok`, `--ok-bg`, `--ok-border` | Succeeded, saved |
| Danger | `--bad`, `--negative` | Failed, errors, destructive buttons |
| Needs you | `--you` (amber) | Needs-you badge, questions, `ask_human` |
| Running | `--live` (teal) | Running badge, live dot, the current step |
| Queued | `--queued` (purple) | Queued badge, Home's Queued section |
| Waiting for events | `--waiting` (slate blue) | Waiting for events badge, Home's section of that name |
| Highlight | `--project` (gold) | The project name in Home's Running rows, an event's trigger count on a connector's page, workflow and agent names in their lists and in changes waiting for you |
| Neutral status | `--muted` | Not reached, cancelled, skipped |

- **Step kinds** use `--kind-*`, never a status hue.
- **Links** are `--link`, with no underline, also on hover.
- **Every badge has text.** Colour is never the only signal.
- **Code** (CodeMirror, `CodeEditor`) and **log output** (`--log-bg`) share one dark "code" surface.

## Components

Use the shared component when there is one; build new widgets on Reka UI (Dialog, AlertDialog, Tabs, Select, Checkbox, DropdownMenu, Tooltip, Toast, Collapsible, Pagination…). Never `window.confirm()`, a native checkbox or select, or a hand-made widget.

| Pattern | Component |
|---|---|
| Page header | `PageHeader` |
| Pages of a long list (25 each) | `Pager` around the list, with `pageOf` |
| Status badge | `StatusBadge` |
| Row actions | `RowActions` |
| Form field | `Field` |
| Empty state | `EmptyState` |
| Tooltip | `Tip` |
| Toast | `Toaster` |
| Checkbox, select | `CheckBox`, `SelectBox` |
| Radio buttons | `ChoiceGroup` with a `ChoiceItem` for each choice |
| Default or your own value | `DefaultChoice`, showing the default the backend reports |
| Confirm | `ConfirmDialog` |
| Code and long Markdown fields | `CodeEditor` |
| Markdown from tickets | `MarkdownText` |
| Payload and Response tables | `FieldTable` |
| A notification's title and details | `ItemText` |
| Why something doesn't load | `ProblemList`: never a block of text, more than one is folded |
| A run's name, or other text of any length on one line | `CutText` |

### Buttons

| Variant | Class | Look | Use |
|---|---|---|---|
| Primary | `positive` | Filled indigo | The one main action in a view: Start a run, Save, Add project |
| Secondary | none | Surface and border | Other actions: Export, Duplicate, Rename, Test. A Cancel that only closes |
| Quiet | `quiet` | Text, background on hover | Toolbar actions, Back, New conversation |
| Danger | `negative` | Outlined red; filled red only inside the confirm dialog | Delete, Remove, Stop run, Dismiss a notice |
| Row action | `icon-only` with a colour class (see below) | Square icon with its role's tint and border, never plain grey (it looks disabled), a `Tip` and an `aria-label` | Actions in list rows: open, edit, duplicate, start, delete, dismiss |
| Icon | `icon` | Square and quiet, with a `Tip` and an `aria-label` | Toolbars, close, copy, the More actions menu |

- **Row action colours:** Start, Add trigger and Accept are green (`tint tint-ok`), Edit, Rename and Import amber (`you`), Duplicate slate blue (`tint tint-waiting`), Test purple (`tint tint-queued`), Delete, Remove, Dismiss and Decline red (`negative`). On Home, an arrow has its section's colour, Retry is teal (`tint tint-live`), and Keep and Close are slate blue. Here a hue names the action, not a status.
- **Cancel is secondary, never red.** Red is for losing something saved. Leaving a form with unsaved changes asks first (`ConfirmDialog`).
- **Disabled** keeps its shape and turns neutral grey, with a tooltip saying why ("Choose a workflow first").
- **Buttons never wrap.**
- **Labels say exactly what happens:** "Save copy", not "Create", for a customized copy.
- No black buttons, no one-off button styles.

### Page header

`PageHeader` on every page: breadcrumb / title, project chip … secondary actions, primary action / one line of metadata. Actions go in the header, not at the end of a long form; there, set `sticky` so Save stays in view. Pages that save as you go show the save state next to the title: "Saved", "Saving…", "Couldn't save · Retry".

**Breadcrumbs** start at a section root, never end in a slash, and the last item is the current page, not a link. No raw ids in them: "Run #42" or the start time, with a copy-id button in the header.

### Tabs

Underlined tabs for page sections. A segmented control (Reka ToggleGroup) only for switching views of the same thing (Write / Preview, Diagram / YAML).

### List rows

- When a row's only action is opening its page (History, Done, Connectors), the whole row is clickable, with a hover background and a pointer cursor, and has no Open button. Its title is a real link, for the keyboard. When a row has other actions (Workflows, Agents), or is live on Home, only its buttons act.
- Line 1: title (sans, `--text-base`, 500; on Workflows and Agents 600 in `--project`) and chips. Line 2: description. Line 3: path or meta (mono, `--text-sm`). Workflows and Agents show no file path: the workflow editor has it.
- On Projects, Workflows and Agents, show row actions as icons on the right with `RowActions` in inline mode. Give each icon a tooltip and an accessible label. Ask for confirmation before removing or deleting an item. Other lists can use the More actions menu.

### Tables

Sticky header in `--muted`, `--text-xs`, not uppercase. 40 px rows. Numbers and durations right-aligned with `tabular-nums`. Long text cut with an ellipsis, shown in full on hover. On narrow screens a table scrolls sideways inside its card.

### Forms

- Label above the field. A field's default or limit goes below it in `--text-sm` `--muted`: "Empty: uses your git config." Never on the label line.
- No placeholders in settings forms: examples ("e.g. make test") and defaults go in the help text, so an empty field looks empty. Placeholders are only for prompts, such as search boxes, message boxes and "Choose…". They are italic, in `--sans` and `--muted` (set in `style.css`).
- Long Markdown fields, such as agent instructions, use `CodeEditor`, not a textarea.

### Badges, banners, empty states

- **Status badge:** `StatusBadge`, `--text-xs`, pill, icon and text: ✓ Succeeded, ✕ Failed, ● Running (pulsing), ◆ Needs you, ◷ Queued / Waiting for events, ○ Not reached / Cancelled.
- **Banner:** at most one per page, at the top, with an icon, a title and an action ("Retry step", "Open settings").
- **Notification** (a question, a failure or a notice): its title is one short, plain line. Details go in the body, which opens on click (`ItemText`): Markdown, and raw errors word for word in a code block. No details, no arrow.
- **Empty state:** icon, one line saying what goes here, one primary action. A section that always shows, like Home's Notifications and Running, gets one in its card when it's empty. If every section of a page is empty, show one empty state for the page.

### Feedback and motion

- **Focus:** one global `:focus-visible` ring in `--accent`. Don't add per-component focus styles.
- **Tooltips** (`Tip`) on every icon-only button, every truncated value, every shortened id.
- **Toasts** (`Toaster`) for "Copied", "Saved", "Run started".
- **Loading:** a page shows what it last had at once, and loads it again behind that: keep its data with `useKept` (`web/src/kept.ts`). Say "No agents" only once the answer is known. A fresh answer never replaces what someone is typing.
- **Motion:** The running pulse and a new step sliding in on Home show live work. Opening a notification from History briefly highlights it in the run. With `prefers-reduced-motion`, the highlight appears and clears without a transition.

## Writing

- **Sentence case** everywhere: headings, buttons, tabs.
- **No explainer text.** No subtitles under headings, no help lines, no internal ids or interface names on screen, no qualifiers on labels ("Action", not "Action · changes things in GitHub"). Plain headings and the data. Add a sentence only if it says something the page can't show.
- **Label every value** with a label row ("Status: On", "Event source: GitHub"), not a bare pill or two values side by side.
- **Emojis** only on the run page's metadata lines: one before each part, always with its label, hidden from screen readers.
- **Plain, conventional wording:** "Trigger manually", "Run this workflow manually, with your own input".
- **Readable values:** `nothing_to_do` → "Nothing to do". Raw errors go under "Details", after a sentence in words.
- **Markdown** in titles from tickets is rendered, not shown as raw backticks.
- **Dates:** relative ("2 h ago") with the full date in a tooltip; older ones as "8 Dec 13:09", never "8.12.26". **Durations:** "1m 44s", right-aligned.
- **Operations:** an operation's input and output are "Payload" and "Response". JSON examples are shown open.

## The workflow editor

It is agent-first: users don't edit YAML. Chat with the chief is first class there, changes arrive with an Apply button, and the YAML is the advanced view. Never tell the user to copy YAML.
