# File formats and their changes

Every file you write has a `version`: workflows, agents, shared steps, settings files, `projects.yaml` and `triggers.yaml`. A file without one is version 1. Each kind of file has its own number.

When a format changes in a way that breaks old files, Minimill lists the change in `changelog.yaml`, which comes with this guide. Read it with the `docs` tool (topic `formats`, file `changelog.yaml`) or with `minimill docs formats changelog.yaml`.

## What Minimill does with it

- A file that doesn't load, for a field the changelog lists, gets an error that quotes each entry newer than the file's version that matches the field: what changed and how to fix it. Without a match, the error is the plain one, such as "unknown field".
- A file that still fits the current format loads with no message.
- An entry with `new_meaning: true` is a field that still loads but means something else now. A file older than the entry that uses the field gets a warning.
- Minimill doesn't migrate files. You change them by hand, or the chief does.

## An entry

```yaml
changes:
  - kind: workflow
    version: 2
    field: steps.agent
    what: "agent was renamed to worker."
    fix: "Rename agent to worker, and set version: 2."
```

- `kind`: `workflow`, `agent`, `shared_step`, `folder_config` (settings files), `projects` or `triggers`.
- `version`: the format version that made the change. Files older than this are affected.
- `field`: the field's path, without list positions. A short path such as `agent` matches any field that ends with it.
- `what`: what changed.
- `fix`: how to fix an old file.
- `new_meaning`: optional. `true` if the field still loads but means something else.

## Workflow inputs and vars

The start form shows an input's or var's name in words: `test_rounds` is "Test rounds". Add a `label` to show other words. Vars are under "Advanced settings".

Enum inputs can mix strings and maps in `values`. Each map needs a string `value` and can include a `label` and `description`. The form uses the value as the label when none is given. If any choice has a description, the form shows radio buttons. An input with a default has no empty choice.

Workflow vars can be plain values or maps with `default` and an optional `label` and `description`. They appear on the start form. Only maps with a `default` key and no keys besides `default`, `label` and `description` use this form. Other maps are plain values. Overrides in settings still use plain values.

```yaml
inputs:
  interface:
    type: enum
    label: What kind of service is this?
    default: none
    values:
      - { value: tracker, label: "Ticket tracker, like Jira or Linear", description: "Workflows can read its tickets and update them." }
      - { value: none, label: Something else, description: "You can use it in workflows you write yourself." }
vars:
  test_rounds: { default: 3, label: Test and fix rounds, description: "How many times to fix and retest before asking you" }
```
