#!/bin/bash
# `make try-release VERSION=0.1.0`: starts a release (draft or published) to
# click around in, without touching your real Minimill.
#
#   e2e/try-release.sh 0.1.0         in a fresh Linux container (needs Docker)
#   MAC=1 e2e/try-release.sh 0.1.0   the Mac binary, on this Mac (not a sandbox)
#   MAC=1 AGENTS=1 e2e/try-release.sh 0.1.0   the same, with your coding agents
#
# It downloads the release with your `gh` login, checks the checksums and the
# attestations (GitHub's signed proof of where the files were built), then
# installs with install.sh. Ctrl-C stops it and removes the container or the
# temporary home folder. The GUI link holds a login token: it is only printed.
#
# The container gets this checkout at /projects/minimill, to add as a project.
# It is the real folder, except .minimill: that starts empty, as in a new
# project, and what Minimill writes there is gone when the container stops.
#
# Without AGENTS=1, Minimill finds no coding agents, as on a new machine. With
# it, Minimill gets your PATH, and agents run with your real home folder: your
# logins and settings. Minimill's own data stays in the temporary home folder.
#
# REPO overrides the repository (default Yud/minimill).
set -euo pipefail

fail() { echo "try-release: $*" >&2; exit 1; }

version=${1:-}
version=${version#v}
case "$version" in
  "" | *[!0-9.]* | .* | *. | *..*) fail "which version? make try-release VERSION=0.1.0" ;;
esac
repo=${REPO:-Yud/minimill}
here=$(cd "$(dirname "$0")/.." && pwd)

[ -z "${AGENTS:-}" ] || [ -n "${MAC:-}" ] || fail "AGENTS=1 needs MAC=1: the container has none of your agents"
command -v gh >/dev/null || fail "gh (the GitHub CLI) is required, logged in with gh auth login"

work=$(mktemp -d "${TMPDIR:-/tmp}/minimill-try-release.XXXXXX")
name="minimill-try-$$"
cleanup_done=
cleanup() {
  [ -z "$cleanup_done" ] || return 0
  cleanup_done=1
  if [ -n "${container:-}" ]; then
    docker rm -f "$name" >/dev/null 2>&1 || true
  fi
  if [ -n "${daemon_pid:-}" ]; then
    kill "$daemon_pid" 2>/dev/null || true
    wait "$daemon_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
  echo "Stopped, and removed $work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# Download. gh uses your login; drafts need it. It stays outside the container.
rel="$work/download/v$version"
mkdir -p "$rel"
echo "Downloading v$version from $repo"
gh release download "v$version" --repo "$repo" --dir "$rel" --pattern 'checksums.txt' --pattern '*.tar.gz' ||
  fail "could not download v$version"

echo "Checking the attestations"
for f in "$rel"/*.tar.gz; do
  gh attestation verify "$f" --repo "$repo" >/dev/null || fail "the attestation of $(basename "$f") is wrong. Stopping."
done

if [ -n "${MAC:-}" ]; then
  [ "$(uname -s)" = Darwin ] || fail "MAC=1 needs a Mac"
  home="$work/home"
  mkdir -p "$home" "$work/bin"
  # Never your real home.
  real=$(cd "$HOME" && pwd -P)
  [ "$(cd "$home" && pwd -P)" != "$real" ] || fail "that is your real home"
  # install.sh checks the checksum.
  PATH=/usr/bin:/bin:/usr/sbin:/sbin MINIMILL_BASE_URL="file://$work" MINIMILL_INSTALL_DIR="$work/bin" \
    sh "$here/install.sh" "$version" || fail "install failed. Stopping."
  echo "Note: this runs as you and can read your files. It is not a sandbox."
  # No environment variables of yours: no tokens.
  vars=(HOME="$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin)
  if [ -n "${AGENTS:-}" ]; then
    # A small script for each agent, first on PATH, gives it your real home.
    agents="$work/agents"
    mkdir -p "$agents"
    for a in claude-agent-acp codex-acp grok; do
      bin=$(command -v "$a") || { echo "Not installed: $a"; continue; }
      printf '#!/bin/sh\nHOME=%q exec %q "$@"\n' "$HOME" "$bin" >"$agents/$a"
      chmod +x "$agents/$a"
      echo "Agent: $a ($bin)"
    done
    # An agent that runs minimill gets this one, not your real one.
    printf '#!/bin/sh\nHOME=%q exec %q "$@"\n' "$home" "$work/bin/minimill" >"$agents/minimill"
    chmod +x "$agents/minimill"
    # Claude Code needs USER to find its login in the Mac's keychain.
    vars=(HOME="$home" PATH="$agents:$PATH" USER="$(id -un)" LOGNAME="$(id -un)")
    echo "Note: agents use your real logins and settings, and what they run counts toward your usage."
  fi
  env -i "${vars[@]}" \
    "$work/bin/minimill" start --no-ui --addr 127.0.0.1:0 >"$work/minimill.log" 2>&1 &
  daemon_pid=$!
  info="$home/.minimill/daemon.json"
  for _ in $(seq 1 60); do
    [ -s "$info" ] && break
    kill -0 "$daemon_pid" 2>/dev/null || { tail -n 30 "$work/minimill.log" >&2; fail "Minimill did not start"; }
    sleep 0.5
  done
  [ -s "$info" ] || fail "Minimill did not start in 30s"
  url=$(sed -n 's/.*"url": *"\([^"]*\)".*/\1/p' "$info")
  token=$(sed -n 's/.*"token": *"\([^"]*\)".*/\1/p' "$info")
  echo
  echo "Open: $url/?token=$token"
else
  command -v docker >/dev/null || fail "docker is required (or use MAC=1)"
  image=minimill-try-release
  printf '%s\n' \
    'FROM debian:bookworm-slim' \
    'RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl git socat && rm -rf /var/lib/apt/lists/*' |
    docker build -q -t "$image" - >/dev/null
  # Minimill only accepts localhost, so socat forwards the container's port to it.
  # The port is published on 127.0.0.1 only. No environment variables or logins
  # go in. The only folder of yours is this checkout, as a project to try.
  container=1
  docker run -d --name "$name" --cap-drop ALL --security-opt no-new-privileges \
    -p 127.0.0.1::7746 \
    -v "$work:/rel:ro" -v "$here/install.sh:/install.sh:ro" -v "$here:/projects/minimill" \
    --tmpfs /projects/minimill/.minimill \
    -e MINIMILL_BASE_URL=file:///rel -e MINIMILL_INSTALL_DIR=/usr/local/bin \
    "$image" sh -c 'sh /install.sh "$0" && { socat TCP-LISTEN:7746,fork,reuseaddr TCP:127.0.0.1:7745 & exec minimill start --no-ui; }' "$version" >/dev/null
  token=
  for _ in $(seq 1 120); do
    docker ps -q -f "name=$name" | grep -q . || { docker logs "$name" >&2; fail "the container stopped. Nothing is running."; }
    info=$(docker exec "$name" cat /root/.minimill/daemon.json 2>/dev/null || true)
    token=$(printf '%s' "$info" | sed -n 's/.*"token": *"\([^"]*\)".*/\1/p')
    [ -z "$token" ] || break
    sleep 0.5
  done
  [ -n "$token" ] || fail "Minimill did not start in 60s"
  port=$(docker port "$name" 7746/tcp | sed -n 's/.*:\([0-9]*\)$/\1/p' | head -n 1)
  echo
  echo "Open: http://127.0.0.1:$port/?token=$token"
  echo "Project to add: /projects/minimill (this checkout, with an empty .minimill)"
fi

echo "Stop it with Ctrl-C."
if [ -n "${daemon_pid:-}" ]; then
  wait "$daemon_pid" || true
else
  docker wait "$name" >/dev/null || true
fi
