#!/usr/bin/env bash
# Builds the e2e container and runs the tests in it.
# Usage: e2e/run.sh [playwright args…]
#
# Tokens come from the environment, from e2e/.env, or on macOS from the
# Keychain: service minimill-e2e, accounts github, gitlab and asana; for Asana, the
# token Minimill itself uses (keychain://minimill/asana) when there's no
# e2e one. They go into the container as environment variables and are
# never written to disk.
#
# The accounts that own the test apps come from E2E_GITHUB_OWNER and
# E2E_GITLAB_OWNER, and the Cloudflare previews' workers.dev subdomain from
# E2E_CF_SUBDOMAIN (optional), set the same way.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ -f e2e/.env ]]; then
  set -a
  source e2e/.env
  set +a
fi

keychain() { # service account
  [[ "$(uname)" == Darwin ]] || return 0
  security find-generic-password -s "$1" -a "$2" -w 2>/dev/null || true
}
: "${E2E_GITHUB_TOKEN:=$(keychain minimill-e2e github)}"
: "${E2E_GITLAB_TOKEN:=$(keychain minimill-e2e gitlab)}"
: "${E2E_ASANA_TOKEN:=$(keychain minimill-e2e asana)}"
: "${E2E_ASANA_TOKEN:=$(keychain minimill asana)}"
export E2E_GITHUB_TOKEN E2E_GITLAB_TOKEN E2E_ASANA_TOKEN

docker build -f e2e/Dockerfile -t minimill-e2e .

# Empty the output folder, but keep the folder itself: replacing it just
# before the mount once left the container a stale mount point.
mkdir -p e2e/out
find e2e/out -mindepth 1 -delete
# -e NAME passes the value from this environment without putting it on the
# command line. An empty value counts as unset in the tests.
docker run --rm \
  -e E2E_GITHUB_TOKEN -e E2E_GITLAB_TOKEN -e E2E_ASANA_TOKEN -e E2E_GITHUB_OWNER -e E2E_GITLAB_OWNER -e E2E_LOCAL_APPS -e E2E_CF_SUBDOMAIN \
  -v "$PWD/e2e/out:/e2e/out" \
  minimill-e2e npx playwright test "$@"
