#!/bin/sh
# The RedundaNet 3 installer, served at https://redundanet.com/install.sh
# (the file docs/install.sh in the repository).
#
#   curl -fsSL https://redundanet.com/install.sh | sh
#       a laptop or desktop: installs the newest stable release as
#       bin/redundanet in your data directory, where the agent can replace
#       it when it updates itself, links /usr/local/bin/redundanet to it,
#       installs the agent as a service that starts at login, and opens its
#       page in your browser, which walks you through the rest
#
#   curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage
#       a Linux storage node, as root: downloads the same way, then runs
#       `redundanet node install`, which lays the node out under
#       /var/lib/redundanet3 and shows a pairing code. The storage path
#       has to be a mount point, so that shares do not land on the system
#       disk by accident; --allow-root-disk after it accepts a directory
#       of the system disk, for a machine that has no other. With
#       --invite INVITE the node joins the network of the invite instead
#       of the one built in, and once it is paired it sends its request
#       to that network's hub
#
#   curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage --no-pair
#       a Linux storage node of a member who has no other device to pair
#       it from: the same layout, and no pairing code. The node's identity
#       is made on the node itself by the command that comes next, typed
#       at the prompt, where it has the terminal for the recovery phrase:
#       sudo redundanet3 node init
#
# Without curl the line is the same with wget, which the script then uses
# for its own downloads too:
#   wget -qO- https://redundanet.com/install.sh | sh
#
# Options: --channel early takes the newest release of either channel,
# --version X.Y.Z that release, --bin PATH puts the link there instead of
# /usr/local/bin/redundanet ($REDUNDANET_BIN does the same).
#
#   curl -fsSL https://redundanet.com/install.sh | sh -s -- --invite rn3:inv:...
#       a laptop or desktop joining another network than the one built in,
#       with the invite that network's administrator gave you: installs the
#       same way, then runs `redundanet setup --invite` in this terminal,
#       which makes your identity, joins that network, installs the service
#       for it and sends your request to its hub
#
# Where things go. The data directory is the agent's own: on macOS
# ~/Library/Application Support/redundanet, on Linux ~/.config/redundanet
# (or $XDG_CONFIG_HOME/redundanet), or $REDUNDANET_DATA_DIR. The binary
# lives in its bin/ because the agent updates itself by renaming a new
# version into place, which a directory owned by root would refuse. The
# link on the PATH needs sudo once and never changes afterwards.
#
# What it trusts. GitHub and the website, on a first install. The release
# index, releases/index.yaml on the main branch, names every release's
# archives with their sha256 and size, newest first. The script fetches it
# over HTTPS, downloads the archive for this machine and refuses one whose
# hash or size differs from what the index says. It does not check the
# index's signature: the installed binary does that as the last step, with
# the release key built into it, and a failure there is a warning. That
# catches an index that was damaged, not someone who can change what the
# repository or the website serves, who can change the binary as well. The
# signature protects the updates that follow. docs/security.md says the
# same; the download page lists the archives and docs/install.md the
# commands to compare a hash by hand.
#
# The whole script is one function called on the last line, so a partial
# download runs nothing.
set -eu

REPO=${REDUNDANET_REPO:-adefilippo83/redundanet}
INDEX=${REDUNDANET_INDEX:-https://raw.githubusercontent.com/$REPO/main/releases/index.yaml}
BIN=${REDUNDANET_BIN:-/usr/local/bin/redundanet}

usage() {
  cat <<'TXT'
usage: install.sh [--channel stable|early] [--version X.Y.Z] [--bin PATH] [--invite INVITE]
       install.sh --node STORAGE_PATH [--no-pair] [--invite INVITE] [--allow-root-disk] [--channel stable|early] [--version X.Y.Z]   (Linux, as root)

  curl -fsSL https://redundanet.com/install.sh | sh
  curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage
  curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage --no-pair   (no other device of yours; then: sudo redundanet3 node init)
TXT
}

die() { echo "install.sh: $*" >&2; exit 1; }
note() { echo "$*" >&2; }

# datadir prints the agent's data directory for this user, as the binary
# computes it (Go's os.UserConfigDir plus "redundanet").
datadir() {
  if [ -n "${REDUNDANET_DATA_DIR:-}" ]; then echo "$REDUNDANET_DATA_DIR"; return; fi
  case "$(uname -s)" in
    Darwin) echo "$HOME/Library/Application Support/redundanet" ;;
    *) echo "${XDG_CONFIG_HOME:-$HOME/.config}/redundanet" ;;
  esac
}

# runs_from DIR: whether a program can be run from DIR. A temporary
# directory mounted noexec, as hardened machines have it, cannot.
runs_from() {
  t="$1/.redundanet-run-test"
  if { printf '#!/bin/sh\nexit 0\n' > "$t" && chmod 0755 "$t" && "$t"; } 2>/dev/null; then ok=0; else ok=1; fi
  rm -f "$t"
  return $ok
}

need() {
  for t in "$@"; do
    command -v "$t" >/dev/null 2>&1 || die "$t is needed and not installed"
  done
}

# fetch downloads a URL into a file, with curl, or with wget where there is
# no curl (a minimal Debian has only that). Either follows redirects and
# fails on an HTTP error.
fetch() {
  if command -v curl >/dev/null 2>&1; then curl -fsSL -o "$1" "$2"
  else wget -q -O "$1" "$2"
  fi
}

# target prints linux/amd64 and the like, or stops on a platform the
# releases do not cover.
target() {
  os=$(uname -s); arch=$(uname -m)
  case "$os" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW*|MSYS*|CYGWIN*|Windows_NT) die "on Windows, in PowerShell:  irm https://redundanet.com/install.ps1 | iex" ;;
    *) die "no release for $os" ;;
  esac
  case "$arch" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    armv7l|armv8l) arch=arm ;;
    armv6l) die "no release for ARMv6 (Raspberry Pi 1 and Zero); the 32-bit ARM build needs ARMv7, a Raspberry Pi 2 or later" ;;
    *) die "no release for $os on $arch" ;;
  esac
  # A 32-bit system under a 64-bit kernel (Raspberry Pi OS 32-bit on a Pi 3
  # or 4) reports aarch64 and cannot run the arm64 binary: go by the
  # system's word size.
  if [ "$os" = linux ] && [ "$arch" = arm64 ] && [ "$(getconf LONG_BIT 2>/dev/null)" = 32 ]; then arch=arm; fi
  echo "$os/$arch"
}

# pick reads the index on stdin and prints "version url sha256 size" for the
# release to install: the one named by want, or the newest one of the
# channel (stable takes stable releases, early takes either) that is not
# withdrawn and has an archive for the target. Nothing printed means none.
pick() {
  awk -v target="$1" -v channel="$2" -v want="$3" '
    function flush() {
      if (done || v == "") return
      if (want != "") { if (v != want) return }
      else { if (wd == "true") return; if (ch != "stable" && channel != "early") return }
      if (url != "" && sha != "" && size != "") { print v, url, sha, size; done = 1 }
      else if (want != "") { done = 1 }
    }
    /^  - version:/ { flush(); v = $3; ch = ""; wd = ""; url = ""; sha = ""; size = ""; next }
    v != "" && /^    channel:/ { ch = $2; next }
    v != "" && /^    withdrawn:/ { wd = $2; next }
    v != "" && $1 == target ":" {
      if (match($0, /url: [^,} ]+/)) url = substr($0, RSTART + 5, RLENGTH - 5)
      if (match($0, /sha256: [0-9a-f]+/)) sha = substr($0, RSTART + 8, RLENGTH - 8)
      if (match($0, /size: [0-9]+/)) size = substr($0, RSTART + 6, RLENGTH - 6)
      next
    }
    END { flush() }'
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
  elif command -v openssl >/dev/null 2>&1; then openssl dgst -sha256 "$1" | awk '{print $NF}'
  else die "no sha256sum, shasum or openssl to check the download with"
  fi
}

main() {
  channel=stable; want=""; node=""; rootdisk=""; invite=""; nopair=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --channel) [ $# -ge 2 ] || die "--channel needs stable or early"; channel=$2; shift 2 ;;
      --version) [ $# -ge 2 ] || die "--version needs X.Y.Z"; want=${2#v}; shift 2 ;;
      --bin) [ $# -ge 2 ] || die "--bin needs a path"; BIN=$2; shift 2 ;;
      --node) [ $# -ge 2 ] || die "--node needs the storage path, for example --node /mnt/storage"; node=$2; shift 2 ;;
      --allow-root-disk) rootdisk=1; shift ;;
      --no-pair) nopair=1; shift ;;
      --invite) [ $# -ge 2 ] || die "--invite needs the invite, the text that starts with rn3:inv:"; invite=$2; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) usage >&2; die "unknown argument $1" ;;
    esac
  done
  case "$channel" in stable|early) ;; *) die "--channel takes stable or early, not $channel" ;; esac
  need tar uname mktemp awk
  command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1 || die "curl or wget is needed and neither is installed"
  tgt=$(target)
  [ -z "$rootdisk" ] || [ -n "$node" ] || die "--allow-root-disk goes with --node STORAGE_PATH"
  [ -z "$nopair" ] || [ -n "$node" ] || die "--no-pair goes with --node STORAGE_PATH"
  case "$invite" in ""|rn3:inv:*) ;; *) die "--invite takes the text that starts with rn3:inv:" ;; esac
  if [ -n "$node" ]; then
    [ "${tgt%%/*}" = linux ] || die "a storage node is a Linux machine; on this computer run the script without --node"
    [ "$(id -u)" = 0 ] || die "--node runs as root: curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node $node"
  fi

  tmp=$(mktemp -d); unpack=""; trap 'rm -rf "$tmp" "$unpack"' EXIT INT TERM
  fetch "$tmp/index.yaml" "$INDEX" || die "could not fetch the release index at $INDEX"
  set -- $(pick "$tgt" "$channel" "$want" < "$tmp/index.yaml")
  if [ $# -ne 4 ]; then
    [ -n "$want" ] && die "the release index does not list $want for $tgt"
    die "the release index lists no $channel release for $tgt"
  fi
  version=$1; url=$2; sha=$3; size=$4
  [ ${#sha} -eq 64 ] || die "the index entry for $version has no usable sha256"
  name=${url##*/}

  real="$(datadir)/bin/redundanet"
  if [ -z "$node" ] && [ -x "$real" ] && [ "$("$real" version 2>/dev/null | awk '{print $2}')" = "$version" ]; then
    note "redundanet $version is already at $real; the agent keeps itself up to date from here"
  else
    note "downloading redundanet $version for $tgt"
    fetch "$tmp/$name" "$url" || die "could not download $url"
    got=$(wc -c < "$tmp/$name" | tr -d ' ')
    [ "$got" = "$size" ] || die "$name is $got bytes, the index says $size: refusing it"
    gotsha=$(sha256 "$tmp/$name")
    [ "$gotsha" = "$sha" ] || die "$name has sha256 $gotsha, the index says $sha: refusing it"
    # The binary is run once before it is installed, and node install is
    # run from where it was unpacked. Where the temporary directory does
    # not allow that (mounted noexec, as on hardened machines), it is
    # unpacked beside where the binary will live: a directory that has to
    # allow it for the agent to run at all.
    unpack=$tmp/x
    mkdir "$unpack"
    if ! runs_from "$unpack"; then
      if [ -n "$node" ]; then beside=/var/lib; else beside=$(datadir); fi
      mkdir -p "$beside" 2>/dev/null || true
      unpack=$(mktemp -d "$beside/.redundanet-install.XXXXXX" 2>/dev/null) && runs_from "$unpack" ||
        die "programs cannot be run from $tmp (it is mounted noexec) nor from $beside; run the script with TMPDIR set to a directory that allows it"
      note "programs cannot be run from $tmp (it is mounted noexec): unpacking under $beside instead"
    fi
    tar -xzf "$tmp/$name" -C "$unpack"
    bin=$(find "$unpack" -type f -name redundanet | head -n 1)
    [ -n "$bin" ] || die "$name holds no redundanet binary"
    chmod 0755 "$bin"
    said=$("$bin" version 2>&1) || die "the downloaded binary does not run on this machine: $said"

    if [ -n "$node" ]; then
      # node install copies the binary under /var/lib/redundanet3 itself,
      # lays the node out and pairs it; it prints what comes next.
      set -- --storage-path "$node"
      [ "$channel" = stable ] || set -- "$@" --channel "$channel"
      [ -z "$rootdisk" ] || set -- "$@" --allow-root-disk
      [ -z "$invite" ] || set -- "$@" --invite "$invite"
      [ -z "$nopair" ] || set -- "$@" --no-pair
      # With --no-pair no code is shown and the install names what comes
      # next: the identity made on the node, by a command typed at the
      # prompt. It is not run from here: piped into sudo, this script does
      # not have the terminal the recovery phrase is shown on.
      "$bin" node install "$@"
      return
    fi

    # The binary goes under the data directory, ours to write, so the
    # agent can replace it when it updates itself; a running one is
    # renamed aside first, as the updater does.
    mkdir -p "$(dirname "$real")"
    cp "$bin" "$real.new" && chmod 0755 "$real.new"
    [ -e "$real" ] && mv -f "$real" "$real.old"
    mv -f "$real.new" "$real"
    note "installed redundanet $version at $real"
  fi

  # The link on the PATH: directly when the directory is ours to write,
  # else with sudo, which asks for the password on the terminal.
  if [ "$(readlink "$BIN" 2>/dev/null)" != "$real" ]; then
    dir=$(dirname "$BIN")
    sudo=""
    if ! { mkdir -p "$dir" 2>/dev/null && [ -w "$dir" ]; }; then
      [ "$(id -u)" = 0 ] && die "cannot write to $dir"
      command -v sudo >/dev/null 2>&1 || die "cannot write to $dir and sudo is not installed; put the link elsewhere with --bin PATH, or use $real as it is"
      note "linking $BIN to it needs administrator rights (sudo)"
      sudo=sudo
      $sudo mkdir -p "$dir"
    fi
    $sudo ln -sfn "$real" "$BIN"
    note "$BIN points to it"
  fi
  installed=$BIN

  # The binary checks the index's signature with the release key built into
  # it, the same check its updater makes every hour.
  if out=$("$installed" update check --channel "$channel" 2>&1 </dev/null); then
    note "the signed release index verifies: $out"
  else
    note "warning: could not verify the signed release index with the installed binary: $out"
  fi
  case ":$PATH:" in
    *":$(dirname "$installed"):"*) cmd=redundanet ;;
    *) cmd=$installed; note "note: $(dirname "$installed") is not on your PATH; the commands below use the full path" ;;
  esac

  # With an invite the device joins the invite's network, not the one
  # built in, so the service is not installed here: setup makes the
  # identity, joins that network, installs the service for it and sends
  # the request to its hub, all in this terminal. Piped into sh, the
  # script has the pipe on its input, and setup is given the terminal.
  if [ -n "$invite" ]; then
    set -- setup --invite "$invite"
    [ "$channel" = stable ] || set -- "$@" --channel "$channel"
    if [ -t 0 ]; then
      "$installed" "$@"
    elif (: </dev/tty) 2>/dev/null; then
      "$installed" "$@" </dev/tty
    else
      note "next, in a terminal on this computer: $cmd setup --invite and your invite"
    fi
    return
  fi

  # The agent as a service that starts at login: without an identity it
  # serves its page alone, with the setup, and the page walks the member
  # through the rest. A service installed earlier is left as it is.
  # On Linux the service of a user who was refused lingering (a machine
  # without polkit) is installed and running, and stops at logout: the
  # binary's own words say what is missing and the one command that mends it.
  if "$installed" service status 2>/dev/null | grep -q '"installed": true'; then
    note "a service is installed already; $cmd service install points it at this binary if it runs another"
    if "$installed" service status 2>/dev/null | grep -q '"stops_at_logout": true'; then
      note "warning: it stops when you log out, because lingering is off for your user; $cmd service install says how to turn it on"
    fi
  else
    set -- service install
    [ "$channel" = stable ] || set -- "$@" --channel "$channel"
    if why=$("$installed" "$@" 2>&1 >/dev/null </dev/null); then
      note "the agent runs as a service that starts at login"
    elif "$installed" service status 2>/dev/null | grep -q '"stops_at_logout": true'; then
      note "warning: ${why#redundanet: }"
    else
      note "warning: the service could not be installed; $cmd service install says why"
    fi
  fi
  # The page: the agent needs a moment to come up.
  n=0
  while [ $n -lt 15 ]; do
    if link=$("$installed" open 2>/dev/null </dev/null | head -n 1) && [ -n "$link" ]; then
      break
    fi
    link=""; n=$((n + 1)); sleep 1
  done
  if [ -n "$link" ]; then
    cat <<TXT

the page is open in your browser and walks you through the rest: your identity,
then the join request. If it did not open, this link does, once, for two minutes:
  $link
A new link any time: $cmd open. In a terminal instead: $cmd setup
TXT
  else
    cat <<TXT

next, on this computer:
  $cmd open                 # the page, which walks you through identity and join request
  $cmd setup                # the same, in this terminal
TXT
  fi
}

main "$@"
