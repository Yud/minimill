The connector `{{ inputs.name }}`, in `.minimill/connectors/{{ inputs.name }}/`, doesn't build or doesn't pass the conformance suite. This is the end of the output of `go build -o /dev/null .` and `minimill connector test {{ inputs.name }}`:

{{ data(inputs.previous.log) }}

Fix the cause in the connector's code or manifest. The suite checks the contract in the connector guide (the `docs` tool, topic `connectors`): read the part a failing check is about before you change anything. Don't change the connector's copy of the SDK in `connectorsdk/`.

If the failure isn't in the code (a missing tool, no network), don't work around it: ask with `ask_human`, and say what's missing.

When you're done, call `set_output` with a `summary` of what you fixed.
