"""Swaps the e2e placeholders for the real tokens.

The test container only holds placeholders. This script runs in the proxy
container, the only one that has the real tokens. A token goes out only to
the hosts of its service, in the Authorization or PRIVATE-TOKEN header.
Git sends its token base64-encoded in a Basic header, so that value is
decoded, swapped and encoded again.

It never logs a header or a token.
"""
import base64
import binascii
import os

from mitmproxy import http

# Placeholder, environment variable of the real token, hosts that may get it.
SERVICES = [
    ("e2e-placeholder-github-token", "E2E_GITHUB_TOKEN", {"github.com", "api.github.com"}),
    ("e2e-placeholder-gitlab-token", "E2E_GITLAB_TOKEN", {"gitlab.com"}),
    ("e2e-placeholder-asana-token", "E2E_ASANA_TOKEN", {"app.asana.com"}),
]
HEADERS = ("authorization", "private-token")


def swap(value: str, placeholder: str, real: str) -> str:
    if placeholder in value:
        return value.replace(placeholder, real)
    scheme, _, rest = value.partition(" ")
    if scheme.lower() == "basic":
        try:
            decoded = base64.b64decode(rest, validate=True).decode()
        except (binascii.Error, UnicodeDecodeError):
            return value
        if placeholder in decoded:
            return "Basic " + base64.b64encode(decoded.replace(placeholder, real).encode()).decode()
    return value


def request(flow: http.HTTPFlow) -> None:
    # `host` is the real destination. `pretty_host` prefers the Host header,
    # which the client controls. A token goes only over HTTPS.
    host = flow.request.host
    if flow.request.scheme != "https":
        return
    for placeholder, env, hosts in SERVICES:
        real = os.environ.get(env, "")
        if not real or host not in hosts:
            continue
        for name in HEADERS:
            if name in flow.request.headers:
                flow.request.headers[name] = swap(flow.request.headers[name], placeholder, real)
