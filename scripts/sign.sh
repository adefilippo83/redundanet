#!/usr/bin/env bash
# The maintainer's signatures, one command each, on the laptop that holds
# the offline keys. The keys are read from files and handed to the
# redundanet binary built from main; nothing here sends them anywhere.
#
#   scripts/sign.sh release VERSION   check the draft release agent/vVERSION, build it again
#                                     here from the tag and compare, build the index revision
#                                     that adds it, sign, merge, undraft. Where the source asks
#                                     for more than one release key's signature, every signer
#                                     runs this same command: the first signs, the others add
#                                     theirs, and it merges and publishes once enough have
#   scripts/sign.sh manifest [PR]     sign the manifest of a pull request, or of the current
#                                     branch, and merge it once CI is green. Where the network
#                                     asks for more than one operator's signature, every operator
#                                     runs this same command: the first signs, the others add
#                                     theirs, and it merges once the quorum has signed
#
# Options before the mode: --dry-run checks everything and signs nothing;
# --yes skips the one confirmation before signing, and never the question
# about commits that main gained, which is asked before the signing tool
# is built from them; --trust-github signs a release without
# building it here, which leaves the signature vouching for whatever the
# build service produced. Keys: RELEASE_KEY and OPERATOR_KEY name
# the files, by default ~/.redundanet/release.key and ~/.redundanet/operator.key.
# Before a merge it waits for the check named validate to appear on the
# pull request and to pass, ten minutes at most (CHECK_WAIT, in seconds).
# Then it approves the pull request when somebody else opened it, which
# main asks for, and only when it changes no file but the ones this run
# signed.
set -euo pipefail

usage() { sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
die() { echo "sign.sh: $*" >&2; exit 1; }
say() { printf '\n== %s\n' "$*"; }

yes=0 dry=0 trust=0
while [ $# -gt 0 ]; do
  case "$1" in
    --yes) yes=1; shift ;;
    --trust-github) trust=1; shift ;;
    --dry-run) dry=1; shift ;;
    -h|--help) usage ;;
    *) break ;;
  esac
done
mode=${1:-}
[ -n "$mode" ] || usage
shift

RELEASE_KEY=${RELEASE_KEY:-$HOME/.redundanet/release.key}
OPERATOR_KEY=${OPERATOR_KEY:-$HOME/.redundanet/operator.key}

root=$(git rev-parse --show-toplevel 2>/dev/null) || die "run it inside the repository"
cd "$root"
for t in gh go git; do command -v "$t" >/dev/null || die "$t is needed"; done
[ -z "$(git status --porcelain --untracked-files=no)" ] || die "the working tree has changes; commit or set them aside first"
start=$(git branch --show-current)
tmp=$(mktemp -d)
finished=0 made_branch="" made_kept=""
# A run that stops early, a dry run included, leaves the repository as it
# found it: the files this script writes are put back, the branch it made
# goes, and the starting branch is checked out again.
cleanup() {
  rm -rf "$tmp"
  [ "$finished" = 1 ] && return
  # Each by itself: one path that the branch at hand does not have, such
  # as the kept revisions on a branch from before they were kept, must not
  # keep the others from being put back.
  local written
  for written in releases/index.yaml releases/index.sig manifests/manifest.sig manifests/revisions; do
    git checkout -q -- "$written" 2>/dev/null || true
  done
  if [ -n "$made_kept" ]; then
    rm -f "$made_kept/manifest.yaml" "$made_kept/manifest.sig"
    rmdir "$made_kept" 2>/dev/null || true
  fi
  if [ -n "$start" ] && [ "$(git branch --show-current)" != "$start" ]; then
    git switch -q "$start" 2>/dev/null || true
  fi
  if [ -n "$made_branch" ] && [ "$made_branch" != "$start" ]; then
    git branch -D "$made_branch" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

confirm() {
  if [ "$dry" = 1 ]; then echo "dry run: stopping before \"$1\", nothing signed"; exit 0; fi
  [ "$yes" = 1 ] && return 0
  printf '%s [y/N] ' "$1"
  read -r answer
  case "$answer" in y|Y|yes) ;; *) die "stopped; nothing signed" ;; esac
}

# Waits for the pull request's checks. Main takes a pull request only once
# the check named validate has passed, and GitHub registers a check some
# seconds after the push, or many minutes on a day its Actions are behind.
# So this waits for that check to appear before it watches the checks, and
# never goes on to the merge without it: a merge that found no check yet
# would either be refused halfway or pass the rule unchecked. When the
# check does not appear in time nothing is merged; the signed branch and
# its pull request stay, and the same command, run again later, takes them
# up. CHECK_WAIT is how long to wait, in seconds.
required_check=validate
wait_checks() {
  local pr=$1 waited=0 limit=${CHECK_WAIT:-600}
  until gh pr checks "$pr" --json name --jq '.[].name' 2>/dev/null | grep -qx "$required_check"; do
    [ "$waited" -lt "$limit" ] || die "the check $required_check has not appeared on #$pr after $((limit / 60)) minutes; GitHub Actions may be behind (githubstatus.com). Nothing was merged: run the same command again later, or merge #$pr by hand once the check has passed"
    sleep 10
    waited=$((waited + 10))
  done
  gh pr checks "$pr" --watch --fail-fast || die "the checks of #$pr failed; fix them and merge by hand"
}

# Approves the pull request this run is about to merge, when somebody else
# opened it. Main takes such a pull request only with an approval: a join
# request's is opened by the workflow, and where more than one signs, a
# pull request is opened by whoever signed first. GitHub neither asks nor
# takes an approval from the one who opened a pull request, so for one's
# own this does nothing.
#
# The approval says no more than the signature this run made. It is given
# only when the pull request changes no file but the ones named, which are
# the files this run showed and signed, and it is given to the commit this
# run pushed, never to one that came after. A pull request that changes
# anything else is not approved here: it is read and approved on GitHub,
# and the same command, run again, finds that approval and merges. An
# approval given before this run pushed does not count, because the push
# dismisses it; that is why the approval is here, after the push and the
# checks.
approve() {
  local pr=$1
  shift
  local author me head changed path allowed ok
  author=$(gh pr view "$pr" --json author --jq .author.login) || die "#$pr could not be read; nothing was approved or merged"
  me=$(gh api user --jq .login) || die "GitHub did not say who is signed in; nothing was approved or merged"
  [ -n "$author" ] && [ -n "$me" ] || die "GitHub did not say who opened #$pr or who is signed in; nothing was approved or merged"
  [ "$author" != "$me" ] || return 0
  head=$(git rev-parse HEAD)
  [ "$(gh pr view "$pr" --json headRefOid --jq .headRefOid)" = "$head" ] || die "#$pr is not at the commit this run pushed; nothing was approved or merged. Run the same command again"
  # Approved already at this very commit, by the one who runs this: an
  # earlier run did it, or they read the pull request on GitHub.
  local had
  had=$(gh api "repos/{owner}/{repo}/pulls/$pr/reviews" --paginate --jq ".[] | select(.state == \"APPROVED\" and .user.login == \"$me\" and .commit_id == \"$head\") | .id") || die "the reviews of #$pr could not be read; nothing was approved or merged"
  [ -z "$had" ] || return 0
  changed=$(git diff --name-only --no-renames origin/main...HEAD) || die "what #$pr changes could not be listed; nothing was approved or merged"
  [ -n "$changed" ] || die "#$pr changes nothing against main; nothing was approved or merged"
  while read -r path; do
    ok=0
    for allowed in "$@"; do
      [ "$path" != "$allowed" ] || ok=1
    done
    [ "$ok" = 1 ] || die "#$pr also changes $path, which this run did not show or sign, so it is not approved here. Read the whole pull request and approve it on GitHub; then run the same command again, or merge it by hand"
  done <<< "$changed"
  say "approving #$pr, opened by $author: it changes only what was signed here"
  gh api "repos/{owner}/{repo}/pulls/$pr/reviews" -f event=APPROVE -f commit_id="$head" -f body="Approved by scripts/sign.sh: the pull request changes only the files that were signed." >/dev/null \
    || die "#$pr could not be approved. Approve it on GitHub and run the same command again to merge it"
  # GitHub takes a moment to count an approval. The merge is asked for once
  # it has, or after a minute, and then says itself what is in its way.
  local waited=0 state
  while [ "$waited" -lt 60 ]; do
    state=$(gh pr view "$pr" --json mergeStateStatus --jq .mergeStateStatus 2>/dev/null || true)
    case "$state" in BLOCKED|UNKNOWN|"") ;; *) break ;; esac
    sleep 5
    waited=$((waited + 5))
  done
}

# The signing tool comes from main as it is on GitHub, built before any
# pull request is checked out, so a branch cannot change what signs it.
#
# What is built here runs on this laptop, beside the keys. So nothing that
# main gained on GitHub is built unseen: the commits this laptop has not
# built yet are listed with the files they change, and the question is
# asked in a dry run too and whatever --yes says. A release's tag is
# built further down only when it is on this main (sign_release).
main_gained() {
  local before=$1 after=$2 answer
  git merge-base --is-ancestor "$before" "$after" || die "main on this laptop is not behind main on GitHub: it has commits of its own, or GitHub's main was rewritten. Look at both before anything is built"
  echo "main on GitHub has $(git rev-list --count "$before..$after" | tr -d ' ') commits that this laptop has not built yet:"
  git log --no-decorate --format='  %h %an: %s' "$before..$after"
  echo "they change:"
  git diff --stat "$before" "$after" | sed 's/^/  /'
  printf '%s [y/N] ' "Build the signing tool from this main and run it here?"
  read -r answer || answer=""
  case "$answer" in y|Y|yes) ;; *) die "stopped; nothing built, nothing signed" ;; esac
}
say "the signing tool, from main"
git fetch -q origin --tags --force
git switch -q main
if [ "$(git rev-parse HEAD)" != "$(git rev-parse origin/main)" ]; then
  main_gained "$(git rev-parse HEAD)" "$(git rev-parse origin/main)"
  git merge -q --ff-only origin/main
fi
(cd agent && go build -o "$tmp/rn" ./cmd/redundanet)
"$tmp/rn" version

# An archive of a release is one folder, named as the archive is, with the
# program in it, and that is all a device takes from one (Extract in
# agent/internal/release): so the file compared below is the file a
# device installs. The members are listed before anything is unpacked,
# an archive that holds anything else is not unpacked at all, and each
# is unpacked into a folder of its own.
unpack_archive() {
  local archive=$1 into=$2 base bin members
  base=$(basename "$archive"); base=${base%.tar.gz}; base=${base%.zip}
  bin=redundanet; case "$base" in *-windows-*) bin=redundanet.exe ;; esac
  case "$archive" in
    *.zip) members=$(unzip -Z1 "$archive") ;;
    *) members=$(tar -tzf "$archive") ;;
  esac || die "$base: the archive could not be listed. Do not sign."
  [ "$members" = "$base/$bin" ] || [ "$members" = "$base/"$'\n'"$base/$bin" ] \
    || die "$base: the archive holds something other than $base/$bin. Do not sign."
  mkdir "$into/$base"
  case "$archive" in
    *.zip) unzip -q "$archive" -d "$into/$base" ;;
    *) tar -xzf "$archive" -C "$into/$base" ;;
  esac
  [ -f "$into/$base/$base/$bin" ] && [ ! -L "$into/$base/$base/$bin" ] || die "$base: $base/$bin is not a file. Do not sign."
}

sign_release() {
  local version=${1:-}
  [ -n "$version" ] || die "usage: sign.sh release VERSION"
  local tag="agent/v$version" branch="release/index-$version"
  [ "$dry" = 1 ] || [ -f "$RELEASE_KEY" ] || die "no release key at $RELEASE_KEY (set RELEASE_KEY)"

  say "the release $tag, checked here on its own"
  local draft
  draft=$(gh release view "$tag" --json isDraft --jq .isDraft) || die "no release $tag"
  [ "$draft" = true ] || die "$tag is already published"
  git merge-base --is-ancestor "$(git rev-parse "refs/tags/$tag^{commit}")" origin/main || die "$tag is not on main"
  local runs
  runs=$(gh run list --workflow agent-release.yml --branch "$tag" --json databaseId --jq length)
  [ "$runs" = 1 ] || die "$runs workflow runs for $tag; its archives may have been replaced, check by hand"
  gh release download "$tag" -D "$tmp/assets" -p '*.tar.gz' -p '*.zip' -p index-fragment.yaml
  gh release view "$tag" --json assets --jq '.assets[] | select(.name|test("\\.(tar\\.gz|zip)$")) | "\(.name) \(.size)"' > "$tmp/sizes"
  while read -r name size; do
    [ "$(wc -c < "$tmp/assets/$name" | tr -d ' ')" = "$size" ] || die "$name: $size bytes on the release, a different file downloaded"
  done < "$tmp/sizes"
  echo "tag on main, one workflow run, $(wc -l < "$tmp/sizes" | tr -d ' ') archives the size the release says"

  # Everything above compares GitHub with GitHub. This is the check that
  # does not: the tag's source, which is on main, is built here with the
  # tag's own scripts/build-agent.sh, and every binary inside an archive
  # must equal the one built here, byte for byte. Only then does the
  # signature say "this source", not "whatever the release holds". The
  # source is a clone, so the build sees a clean tree at the tag as the
  # workflow did.
  if [ "$trust" = 1 ]; then
    echo
    echo "WARNING: --trust-github: the archives are not compared with a build made here."
    echo "The signature will vouch for whatever the build service produced."
  else
    say "the same binaries, built here from $tag"
    git clone -q -c advice.detachedHead=false --branch "$tag" "$root" "$tmp/src"
    [ "$(git -C "$tmp/src" rev-parse HEAD)" = "$(git rev-parse "refs/tags/$tag^{commit}")" ] || die "the clone is not at $tag"
    [ -x "$tmp/src/scripts/build-agent.sh" ] || die "$tag has no scripts/build-agent.sh: it predates the rebuild check; cut a new version, or sign with --trust-github"
    "$tmp/src/scripts/build-agent.sh" "$version" "$tmp/built" >/dev/null
    mkdir "$tmp/unpacked"
    local archive checked=0
    for archive in "$tmp/assets"/*.tar.gz "$tmp/assets"/*.zip; do
      unpack_archive "$archive" "$tmp/unpacked"
    done
    local dir name bin
    for dir in "$tmp/built"/redundanet-*/; do
      name=$(basename "$dir")
      bin=redundanet; case "$name" in *-windows-*) bin=redundanet.exe ;; esac
      [ -f "$tmp/unpacked/$name/$name/$bin" ] || die "$name: the release has no such binary"
      [ "$(find "$tmp/unpacked/$name" -type f | wc -l | tr -d ' ')" = 1 ] || die "$name: the archive holds more than the binary"
      cmp -s "$dir$bin" "$tmp/unpacked/$name/$name/$bin" || die "$name: the binary on the release is not the one this source builds. Do not sign. (A binary that was code signed after the build differs too; see releases/README.md.)"
      checked=$((checked + 1))
    done
    [ "$checked" = "$(wc -l < "$tmp/sizes" | tr -d ' ')" ] || die "$checked binaries built here, $(wc -l < "$tmp/sizes" | tr -d ' ') archives on the release"
    echo "$checked binaries on the release equal the ones built here from $tag"
  fi

  say "the index revision, built here on the current main"
  git switch -q -C "$branch" origin/main
  made_branch=$branch
  "$tmp/rn" release add --index releases/index.yaml --fragment "$tmp/assets/index-fragment.yaml" --assets "$tmp/assets"
  # A pull request of this release whose index is the one built here just
  # now, with a signature file of that index, is another signer's start:
  # this key's signature is added to theirs. Anything else starts again
  # with one signature, as always.
  local add=0
  if git rev-parse -q --verify "origin/$branch" >/dev/null; then
    if git diff --quiet "origin/$branch" -- releases/index.yaml; then
      echo "identical to the pull request's index"
      git checkout -q "origin/$branch" -- releases/index.sig
      if [ "$(sed -n 's/^sha256: //p' releases/index.sig)" = "$(sha256_of releases/index.yaml)" ]; then add=1; fi
    else
      echo "note: the pull request's index differs (main moved since it was made); this one replaces it, and its signatures start again"
    fi
  fi
  local rev
  rev=$(sed -n 's/^revision: //p' releases/index.yaml)
  git --no-pager diff --stat origin/main -- releases/index.yaml

  local message
  if [ "$add" = 1 ]; then
    say "index revision $rev is signed already; your signature is added"
    "$tmp/rn" release verify --index releases/index.yaml 2>/dev/null || true
    confirm "add your signature to index revision $rev with $version?"
    "$tmp/rn" release cosign --counted --key "$RELEASE_KEY" --index releases/index.yaml
    message="releases: index revision $rev, one more signature"
  else
    confirm "sign index revision $rev with $version and publish it?"
    "$tmp/rn" release sign --counted --key "$RELEASE_KEY" --index releases/index.yaml
    message="releases: index revision $rev, $version"
  fi

  # Enough signatures, too few, or a file that does not verify: the tool
  # counts against the release keys and the quorum in main's source, and
  # says which by its exit status, 3 for good and too few.
  local status=0
  "$tmp/rn" release verify --index releases/index.yaml || status=$?
  case "$status" in
    0|3) ;;
    *) die "index.sig does not verify against the release keys in main's source; nothing was pushed" ;;
  esac

  git add releases/index.yaml releases/index.sig
  git commit -q -m "$message"
  git push -q --force-with-lease origin "$branch" || die "the branch could not be pushed: if another signer signed meanwhile, run the same command again"
  local pr
  pr=$(gh pr list --head "$branch" --state open --json number --jq '.[0].number // empty')
  if [ -z "$pr" ]; then
    gh pr create --base main --head "$branch" --title "releases: index revision $rev, $version" --body "Signed by scripts/sign.sh." >/dev/null
    pr=$(gh pr view "$branch" --json number --jq .number)
  fi
  if [ "$status" = 3 ]; then
    git switch -q main
    git branch -D "$branch" >/dev/null 2>&1 || true
    finished=1
    echo "index revision $rev is pushed with fewer signatures than the source asks for (see above); $version stays a draft. The signer whose signature completes them publishes it, with the same command: scripts/sign.sh release $version"
    return
  fi
  wait_checks "$pr"
  approve "$pr" releases/index.yaml releases/index.sig
  gh pr merge "$pr" --merge --delete-branch --match-head-commit "$(git rev-parse HEAD)"
  gh release edit "$tag" --draft=false >/dev/null
  git switch -q main
  git merge -q --ff-only origin/main 2>/dev/null || git pull -q --ff-only
  git branch -D "$branch" >/dev/null 2>&1 || true
  finished=1
  echo "published $version: index revision $rev on main, release undrafted; devices take it within the hour"
}

# The hash of a file, as manifest.sig writes it.
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

sign_manifest() {
  local pr=${1:-}
  [ "$dry" = 1 ] || [ -f "$OPERATOR_KEY" ] || die "no operator key at $OPERATOR_KEY (set OPERATOR_KEY)"
  if [ -n "$pr" ]; then
    gh pr checkout "$pr" >/dev/null
  else
    [ "$start" != main ] || die "on main: name the pull request, or run it on the branch that changes the manifest"
    git switch -q "$start"
    pr=$(gh pr list --head "$start" --state open --json number --jq '.[0].number // empty' 2>/dev/null || true)
  fi
  local branch
  branch=$(git branch --show-current)

  say "manifests/manifest.yaml on $branch, against main"
  git --no-pager diff origin/main -- manifests/manifest.yaml
  local new old
  new=$(sed -n 's/^revision: //p' manifests/manifest.yaml)
  old=$(git show origin/main:manifests/manifest.yaml | sed -n 's/^revision: //p')
  [ "$new" -gt "$old" ] || die "revision $new does not rise above main's $old; agents would ignore it"
  "$tmp/rn" validate --manifest manifests/manifest.yaml

  # The manifest in force is main's. Its operators and its quorum are what
  # this revision's signatures are counted against, here as on every
  # device: never the revision's own.
  local base="$tmp/base.yaml"
  git show origin/main:manifests/manifest.yaml > "$base"

  # A signature file for this very manifest is another operator's start:
  # this one's signature is added to it. Any other file is of an earlier
  # revision, and this signature is the first.
  local message
  if [ -f manifests/manifest.sig ] && [ "$(sed -n 's/^sha256: //p' manifests/manifest.sig)" = "$(sha256_of manifests/manifest.yaml)" ]; then
    say "revision $new is signed already; your signature is added"
    "$tmp/rn" manifest verify --manifest manifests/manifest.yaml --base "$base" 2>/dev/null || true
    confirm "add your signature to manifest revision $new?"
    "$tmp/rn" manifest cosign --key "$OPERATOR_KEY" --manifest manifests/manifest.yaml --base "$base"
    message="manifests: revision $new, one more signature"
  else
    confirm "sign manifest revision $new?"
    "$tmp/rn" manifest sign --key "$OPERATOR_KEY" --manifest manifests/manifest.yaml --base "$base"
    message="manifests: revision $new, signed"
  fi

  # Enough signatures, too few, or a file that does not verify: the tool
  # says which by its exit status, 3 for good and too few. It counts for
  # the devices that follow the network, against main's manifest, and for
  # a device that joins now, against this revision's own operators.
  local status=0
  "$tmp/rn" manifest verify --manifest manifests/manifest.yaml --base "$base" || status=$?
  case "$status" in
    0|3) ;;
    *) die "manifest.sig does not verify against main's manifest; nothing was pushed" ;;
  esac

  # The revision is kept under its number too, beside the one that is
  # served: a device that missed a change of operators asks for the
  # revisions in between there, and takes each on its signatures. The two
  # files under a number are always the pair as it is signed so far.
  local kept="manifests/revisions/$new"
  [ -d "$kept" ] || made_kept="$kept"
  mkdir -p "$kept"
  cp manifests/manifest.yaml manifests/manifest.sig "$kept/"

  local committed=0
  git add manifests/manifest.sig "$kept"
  if ! git diff --cached --quiet -- manifests/manifest.sig "$kept"; then
    git commit -q -m "$message"
    committed=1
    made_kept=""
  fi
  # Another operator may have pushed a signature meanwhile. Then this
  # one's commit is taken back and the command is run again on what they
  # pushed.
  if ! { if [ -n "$pr" ]; then git push -q; else git push -q -u origin "$branch"; fi; }; then
    [ "$committed" = 0 ] || git reset -q --hard HEAD~1
    die "the branch could not be pushed: if another operator signed meanwhile, run the same command again"
  fi
  if [ "$status" = 3 ]; then
    git switch -q "$start" 2>/dev/null || true
    finished=1
    echo "manifest revision $new is pushed with fewer signatures than the network asks for (see above). The operator whose signature completes them merges it, with the same command${pr:+: scripts/sign.sh manifest $pr}"
    return
  fi
  if [ -n "$pr" ]; then
    wait_checks "$pr"
    approve "$pr" manifests/manifest.yaml manifests/manifest.sig "$kept/manifest.yaml" "$kept/manifest.sig"
    gh pr merge "$pr" --merge --delete-branch --match-head-commit "$(git rev-parse HEAD)"
    git switch -q main
    git merge -q --ff-only origin/main 2>/dev/null || git pull -q --ff-only
    finished=1
    echo "manifest revision $new merged; agents apply it within five minutes"
  else
    finished=1
    echo "signed and pushed $branch; open its pull request and merge it, then agents apply it within five minutes"
  fi
}

case "$mode" in
  release) sign_release "$@" ;;
  manifest) sign_manifest "$@" ;;
  *) usage ;;
esac
