Write a Minimill connector named `{{ inputs.name }}` in `.minimill/connectors/{{ inputs.name }}/`, in the repository you're in.

## The service's API

Its schema or docs are here. Read them: a URL you fetch, or a file's path you open.

{{ data(inputs.api) }}
{% if inputs.interface != 'none' %}
## Interface

The connector implements the `{{ inputs.interface }}` interface, so workflows that call `{{ inputs.interface }}.*` work with it unchanged. The guide lists the interface's operations and events, and the rules they must follow. Its file `interfaces.json` has the exact fields.
{% endif %}
## How to work

- Read the connector guide first, with the `docs` tool (topic `connectors`), and the schemas, `manifest.schema.json` and `protocol.openrpc.json`.
- The folder already holds what `minimill connector new` makes: `go.mod`, `main.go`, `manifest.json` and the SDK in `connectorsdk/`. Build on it. Keep the manifest in `manifest.json`, and don't change `connectorsdk/`.
- Use proxy mode, as the starting point does, and list in `hosts` only the hosts the connector calls.
- Mark actions with effects outside the laptop `outward`, and make every action idempotent, as the guide says.
- Check your work with `go build -o /dev/null .` in the folder and `minimill connector test {{ inputs.name }}` (the conformance suite), if you can run them. After you, the workflow runs both and gives you any failures.
- There is no login yet, so you can't call the real service. Don't ask for a token: once the connector is installed, the person sets up its login and tests it.
- If the API needs no login, leave `auth` out of the manifest. The connector then gets no credential, and its setup has no login.
- Don't commit, push or open a pull request.

When you're done, call `set_output` with a `summary`: what the connector reads and does, its hosts, the credential it needs and how to make one (or that it needs no login), and anything you couldn't do. It's shown when the person decides whether to install it.
