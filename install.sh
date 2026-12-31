#!/bin/sh
# Installs Minimill from a GitHub release into ~/.local/bin.
#
#   curl -fsSL https://raw.githubusercontent.com/Yud/minimill/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/Yud/minimill/main/install.sh | sh -s -- 0.1.0
#
# Settings (environment variables):
#   MINIMILL_VERSION      the version to install, such as 0.1.0 (default: latest)
#   MINIMILL_INSTALL_DIR  where to put the binary (default: ~/.local/bin)
#   MINIMILL_BASE_URL     where releases are downloaded from, for testing
#                         (default: https://github.com/Yud/minimill/releases)
#
# It checks the download against the release's checksums.txt. If anything
# fails, an existing install is left as it was.

set -eu

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

version=${1:-${MINIMILL_VERSION:-latest}}
version=${version#v}
install_dir=${MINIMILL_INSTALL_DIR:-$HOME/.local/bin}
base_url=${MINIMILL_BASE_URL:-https://github.com/Yud/minimill/releases}

case "$version" in
  latest) ;;
  *[!0-9.]* | "" | .* | *. | *..*) fail "bad version '$version': use something like 0.1.0" ;;
esac

# The system.
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "unsupported system $(uname -s): Minimill runs on macOS and Linux" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "unsupported CPU $(uname -m): Minimill is built for amd64 and arm64" ;;
esac

# Tools.
command -v curl >/dev/null 2>&1 || fail "curl is required"
command -v tar >/dev/null 2>&1 || fail "tar is required"
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
  fail "sha256sum or shasum is required to check the download"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/minimill-install.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

# "latest" is GitHub's redirect to the newest release. Asset names hold the
# version, so for "latest" it is read from the checksums file.
if [ "$version" = latest ]; then
  release_url="$base_url/latest/download"
else
  release_url="$base_url/download/v$version"
fi
curl -fsSL "$release_url/checksums.txt" -o "$tmp/checksums.txt" ||
  fail "could not download the checksums from $release_url (does the version exist?)"

if [ "$version" = latest ]; then
  asset=$(sed -n "s|^[0-9a-f]*  *\.\{0,1\}/\{0,1\}\(minimill_.*_${os}_${arch}\.tar\.gz\)\$|\1|p" "$tmp/checksums.txt" | head -n 1)
  [ -n "$asset" ] || fail "this release has no build for ${os}/${arch}"
  version=${asset#minimill_}
  version=${version%_"${os}"_"${arch}".tar.gz}
else
  asset="minimill_${version}_${os}_${arch}.tar.gz"
fi

echo "Installing Minimill $version for ${os}/${arch}"
curl -fsSL "$release_url/$asset" -o "$tmp/$asset" ||
  fail "could not download $asset"

# The checksum.
want=$(sed -n "s|^\([0-9a-f]*\)  *\.\{0,1\}/\{0,1\}$asset\$|\1|p" "$tmp/checksums.txt" | head -n 1)
[ -n "$want" ] || fail "checksums.txt has no entry for $asset"
got=$(sha256 "$tmp/$asset")
if [ "$got" != "$want" ]; then
  fail "wrong checksum for $asset (expected $want, got $got). Nothing was installed."
fi

# Unpack, then replace the old install in one step.
# -o: as root, tar would otherwise keep the owner from the build machine.
mkdir "$tmp/unpacked"
tar -xzof "$tmp/$asset" -C "$tmp/unpacked" minimill ||
  fail "could not unpack $asset"
chmod 755 "$tmp/unpacked/minimill"
mkdir -p "$install_dir" || fail "could not create $install_dir"
# Copy next to the target first, so the final move is atomic.
new="$install_dir/.minimill.new.$$"
cp "$tmp/unpacked/minimill" "$new" || { rm -f "$new"; fail "could not write to $install_dir"; }
mv -f "$new" "$install_dir/minimill" || { rm -f "$new"; fail "could not install to $install_dir"; }

echo "Installed $install_dir/minimill"
case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo
    echo "$install_dir is not on your PATH. Add this line to your shell profile:"
    echo "  export PATH=\"$install_dir:\$PATH\""
    ;;
esac
