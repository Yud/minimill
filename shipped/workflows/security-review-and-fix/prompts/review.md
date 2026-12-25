Review the changes on this branch for security problems. See them with:

```sh
git diff origin/{{ repo.base }}...HEAD
```

Read the surrounding code where you need context. Look for what this change could break: injection (SQL, shell, paths, templates), missing authorization or validation, secrets in code or logs, unsafe deserialization, weakened cryptography or TLS, and dependencies added without need.

Report only real problems in this change, not style, and not issues that were there before it. Don't change any files.

Call `set_output` with:
- `approved`: true if nothing must be fixed before this is pushed.
- `findings`: each problem with its `severity` (high, medium or low), `file`, `line` if you know it, the `problem`, and how to `fix` it. Empty when approved.
- `summary`: your verdict in a sentence or two.
