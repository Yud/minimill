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
