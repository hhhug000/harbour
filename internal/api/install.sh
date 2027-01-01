#!/bin/sh
# Installs the harbour command for the current user.
set -eu
url='@URL@'
dir=${HARBOUR_INSTALL_DIR:-$HOME/.local/bin}

fail() { echo "error: $*" >&2; exit 1; }

case $(uname -s) in
  Linux) system=linux ;;
  Darwin) system=darwin ;;
  *) fail "this system needs a download from $url/account" ;;
esac
case $(uname -m) in
  x86_64 | amd64) machine=amd64 ;;
  arm64 | aarch64) machine=arm64 ;;
  *) fail "there is no harbour command for $(uname -m)" ;;
esac

mkdir -p "$dir"
new=$(mktemp "$dir/.harbour.XXXXXX")
trap 'rm -f "$new"' EXIT
curl -fsSL "$url/cli/download/harbour-$system-$machine" -o "$new" || fail "the download did not work"
chmod 755 "$new"
"$new" version >/dev/null || fail "the download does not run on this machine"
mv "$new" "$dir/harbour"
trap - EXIT

echo "Installed $dir/harbour"
case :$PATH: in
  *":$dir:"*) ;;
  *) echo "Add it to your PATH first, for example in ~/.profile:  export PATH=\"$dir:\$PATH\"" ;;
esac
echo "Now sign in:  harbour login $url"
