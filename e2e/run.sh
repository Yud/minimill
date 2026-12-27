#!/usr/bin/env bash
# Builds the e2e container and runs the tests in it.
# Usage: e2e/run.sh [playwright args…]
#
# Tokens come from the environment, from e2e/.env, or on macOS from the
# Keychain: service minimill-e2e, accounts github, gitlab and asana; for Asana, the
# token Minimill itself uses (keychain://minimill/asana) when there's no
# e2e one. They are never written to disk. Only a proxy container gets them;
# the test container gets placeholders, and the proxy swaps in the real
# tokens for GitHub, GitLab and Asana. After the run, a check fails it if
# e2e/out holds a real token.
#
# The accounts that own the test apps come from E2E_GITHUB_OWNER and
# E2E_GITLAB_OWNER, and the Cloudflare previews' workers.dev subdomain from
# E2E_CF_SUBDOMAIN (optional), set the same way.
#
# Options, before the Playwright args:
#   --binary PATH     Test this prebuilt Linux minimill binary, not one built
#                     from this checkout. The fake agent is still built here.
#   --require-tokens  Fail, before anything is built, if a token or an app
#                     owner is missing. Without it, the stages that need them
#                     are skipped.
set -euo pipefail
cd "$(dirname "$0")/.."

binary=""
require_tokens=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --binary)
      [[ $# -ge 2 ]] || { echo "--binary needs a path." >&2; exit 2; }
      binary="$2"
      shift 2
      ;;
    --require-tokens)
      require_tokens=1
      shift
      ;;
    *) break ;;
  esac
done
if [[ -n "$binary" ]]; then
  [[ -f "$binary" ]] || { echo "No file at $binary." >&2; exit 2; }
  # The container is Linux: an ELF file starts with 0x7f "ELF".
  [[ "$(head -c 4 "$binary" | od -An -c | tr -d ' ')" == '177ELF' ]] ||
    { echo "$binary is not a Linux binary." >&2; exit 2; }
fi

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

if [[ "$require_tokens" == 1 ]]; then
  missing=()
  for v in E2E_GITHUB_TOKEN E2E_GITLAB_TOKEN E2E_ASANA_TOKEN E2E_GITHUB_OWNER E2E_GITLAB_OWNER; do
    [[ -n "${!v:-}" ]] || missing+=("$v")
  done
  if [[ ${#missing[@]} -gt 0 ]]; then
    echo "Missing: ${missing[*]}. Stages that need them would be skipped." >&2
    exit 2
  fi
  if [[ "${E2E_LOCAL_APPS:-}" == 1 ]]; then
    echo "E2E_LOCAL_APPS=1 skips the live stages. Unset it." >&2
    exit 2
  fi
fi

# Pinned by digest: this container holds the real tokens.
MITMPROXY_IMAGE=mitmproxy/mitmproxy:11.1.3@sha256:e0deb0df7edf9f909053f274a067cd1cacb90f5c17d74459e1693179c0b98d8f
build_args=()
bin_dir=""
if [[ -n "$binary" ]]; then
  bin_dir="$(mktemp -d)"
  cp "$binary" "$bin_dir/minimill"
  chmod 755 "$bin_dir/minimill"
  build_args+=(--build-arg MINIMILL=prebuilt --build-context "prebuilt=$bin_dir")
fi
docker build -f e2e/Dockerfile ${build_args[@]+"${build_args[@]}"} -t minimill-e2e . || { rm -rf "$bin_dir"; exit 1; }
rm -rf "$bin_dir"

# Empty the output folder, but keep the folder itself: replacing it just
# before the mount once left the container a stale mount point.
mkdir -p e2e/out
find e2e/out -mindepth 1 -delete

# The test container gets placeholders. A mitmproxy container next to it
# holds the real tokens and swaps them in for GitHub, GitLab and Asana
# (e2e/proxy/addon.py). Its certificate authority is made for this run, and
# the test container's network has no way out except the proxy.
#
# Minimill starts connectors with no environment, and git with little, so
# they never see HTTPS_PROXY. For them, the services' names lead straight to
# the proxy, on port 443. The tests' own calls use HTTPS_PROXY, on port 8080,
# which also reaches other hosts, such as the Cloudflare previews.
run_id="$$-$(date +%s)"
net="minimill-e2e-net-$run_id"
out_net="minimill-e2e-out-$run_id"
proxy="minimill-e2e-proxy-$run_id"
certs="$(mktemp -d)"
cleanup() {
  docker rm -f "$proxy" >/dev/null 2>&1 || true
  docker network rm "$net" "$out_net" >/dev/null 2>&1 || true
  rm -rf "$certs"
}
trap cleanup EXIT

docker network create --internal "$net" >/dev/null
# A network only the proxy is on, so no other container can reach it.
docker network create "$out_net" >/dev/null
# -e NAME passes the value from this environment without putting it on the
# command line.
docker run -d --name "$proxy" --network "$net" \
  -e E2E_GITHUB_TOKEN -e E2E_GITLAB_TOKEN -e E2E_ASANA_TOKEN \
  -v "$PWD/e2e/proxy/addon.py:/addon.py:ro" \
  "$MITMPROXY_IMAGE" mitmdump -s /addon.py \
  --mode regular@8080 --mode reverse:https://api.github.com@443 \
  --set keep_host_header=true --set connection_strategy=lazy --set flow_detail=0 --set termlog_verbosity=warn >/dev/null
# The proxy needs a way out too. Not the default bridge: other containers
# there could use the proxy.
docker network connect "$out_net" "$proxy"
for _ in $(seq 60); do
  docker exec "$proxy" test -f /home/mitmproxy/.mitmproxy/mitmproxy-ca-cert.pem 2>/dev/null && break
  sleep 0.5
done
docker exec "$proxy" cat /home/mitmproxy/.mitmproxy/mitmproxy-ca-cert.pem >"$certs/ca.pem"
[[ -s "$certs/ca.pem" ]] || { echo "The proxy made no certificate." >&2; exit 1; }
chmod 644 "$certs/ca.pem"
# In the test container only: the proxy itself must find the real services.
proxy_ip="$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$proxy")"
[[ -n "$proxy_ip" ]] || { echo "The proxy has no address." >&2; exit 1; }
hosts=()
for h in github.com api.github.com gitlab.com app.asana.com; do hosts+=(--add-host "$h:$proxy_ip"); done

# A token that is set becomes its placeholder. An empty one stays empty: the
# tests count it as unset.
ph() { if [[ -n "$2" ]]; then echo "e2e-placeholder-$1-token"; fi; }
status=0
# The proxy's certificate authority replaces the system's list, which Go and
# git read without any setting. Node has its own list: NODE_EXTRA_CA_CERTS.
# NODE_USE_ENV_PROXY makes Node's fetch use the proxy.
docker run --rm --network "$net" "${hosts[@]}" \
  -e E2E_GITHUB_TOKEN="$(ph github "$E2E_GITHUB_TOKEN")" \
  -e E2E_GITLAB_TOKEN="$(ph gitlab "$E2E_GITLAB_TOKEN")" \
  -e E2E_ASANA_TOKEN="$(ph asana "$E2E_ASANA_TOKEN")" \
  -e E2E_GITHUB_OWNER -e E2E_GITLAB_OWNER -e E2E_LOCAL_APPS -e E2E_CF_SUBDOMAIN \
  -e HTTP_PROXY="http://$proxy:8080" -e HTTPS_PROXY="http://$proxy:8080" \
  -e http_proxy="http://$proxy:8080" -e https_proxy="http://$proxy:8080" \
  -e NO_PROXY=localhost,127.0.0.1 -e no_proxy=localhost,127.0.0.1 \
  -e NODE_EXTRA_CA_CERTS=/etc/e2e-ca.pem -e NODE_USE_ENV_PROXY=1 \
  -v "$certs/ca.pem:/etc/e2e-ca.pem:ro" \
  -v "$certs/ca.pem:/etc/ssl/certs/ca-certificates.crt:ro" \
  -v "$PWD/e2e/out:/e2e/out" \
  minimill-e2e npx playwright test "$@" || status=$?

# Nothing in the output may hold a real token, even base64-encoded.
node e2e/lib/leakcheck.ts e2e/out || status=$?
exit "$status"
