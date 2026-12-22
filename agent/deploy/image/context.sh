#!/usr/bin/env bash
# context.sh VERSION INDEX OUT: the build context of the agent's image
# (Dockerfile beside this file), in the directory OUT.
#
# It takes the two Linux archives of a stable release and puts their
# binaries in OUT as redundanet-linux-amd64 and redundanet-linux-arm64,
# with the certificate file of this machine beside them. An archive is
# taken only when its hash is the one INDEX, the release index, gives for
# that version and platform; whoever runs this has checked the index's
# signature first (redundanet release verify). A version the index does
# not list, lists on another channel than stable, or has withdrawn is
# refused. The last line printed is "latest: yes" when VERSION is the
# newest stable version the index lists, and "latest: no" otherwise.
#
# The archives come from the release on GitHub (gh release download), or
# from the directory ARCHIVES names when that is set. The certificate file
# is CA_FILE, by default /etc/ssl/certs/ca-certificates.crt.
set -euo pipefail

die() { echo "context.sh: $*" >&2; exit 1; }
[ $# -eq 3 ] || die "usage: context.sh VERSION INDEX OUT"
version=$1 index=$2 out=$3
ca=${CA_FILE:-/etc/ssl/certs/ca-certificates.crt}
[ -f "$index" ] || die "no index at $index"
[ -f "$ca" ] || die "no certificate file at $ca: name one with CA_FILE"

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# The index's entry for the version: from its line to the next entry's.
entry=$(awk -v v="$version" '/^  - version: /{on = ($0 == "  - version: " v)} on' "$index")
[ -n "$entry" ] || die "the index does not list $version"
printf '%s\n' "$entry" | grep -Eq '^ +channel: stable$' || die "$version is not on the stable channel"
if printf '%s\n' "$entry" | grep -Eq '^ +withdrawn: true$'; then die "$version is withdrawn"; fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$out"
for arch in amd64 arm64; do
  name="redundanet-$version-linux-$arch"
  want=$(printf '%s\n' "$entry" | sed -n "s|^ *linux/$arch: {url: .*/$name\.tar\.gz, sha256: \([0-9a-f]\{64\}\)[,}].*|\1|p")
  [ -n "$want" ] || die "the index gives no hash for $version on linux/$arch"
  if [ -n "${ARCHIVES:-}" ]; then
    cp "$ARCHIVES/$name.tar.gz" "$tmp/"
  else
    gh release download "agent/v$version" -D "$tmp" -p "$name.tar.gz"
  fi
  got=$(sha256 "$tmp/$name.tar.gz")
  [ "$got" = "$want" ] || die "$name.tar.gz has sha256 $got, the index says $want: refusing it"
  tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/redundanet"
  install -m 0755 "$tmp/$name/redundanet" "$out/redundanet-linux-$arch"
  echo "linux/$arch: $name.tar.gz is as the index has it ($want)"
done
install -m 0644 "$ca" "$out/ca-certificates.crt"

newest=$(awk '
  function entry_end() { if (v != "" && stable && !withdrawn) { print v; found = 1 } }
  /^  - version: / { if (!found) entry_end(); if (found) exit; v = $3; stable = 0; withdrawn = 0; next }
  /^ +channel: stable$/ { stable = 1 }
  /^ +withdrawn: true$/ { withdrawn = 1 }
  END { if (!found) entry_end() }' "$index")
if [ "$newest" = "$version" ]; then echo "latest: yes"; else echo "latest: no"; fi
