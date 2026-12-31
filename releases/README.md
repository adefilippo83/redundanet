# Release index

`index.yaml` lists every RedundaNet 3 release the agent may install, and
`index.sig` is the maintainer's signature over it with the release key,
whose public half is written in `agent/internal/version` and so is in every
build. A test pins it to the signer of `index.sig`; no repository variable
or workflow input sets it. An agent installs only what
this index names, after verifying the signature against its embedded key or
a key the index's rotation chain hands over to.

The source can list several release keys and a number, `ReleaseKeys` and
`ReleaseQuorum` in `agent/internal/version`: a build then installs only
from an index that carries valid signatures by that many different keys of
its own list. Today the list is one key and the number is one, which is
the rule above. See "More than one release key" below.

To publish a release:

1. Tag `agent/vX.Y.Z`, or `agent/vX.Y.Z-alpha.N`, `-beta.N`, `-rc.N` for a
   pre-release, which sorts before the release it precedes. The `agent
   release` workflow builds the assets and opens a draft release with the
   index fragment; a plain version goes on the `stable` channel, a
   pre-release on `early`. It stops there: the index is not touched by
   the workflow, and no key is in CI.
2. On the laptop with the release key, one command:

   ```
   scripts/sign.sh release X.Y.Z
   ```

   Before anything else it builds the signing tool from main as GitHub
   has it, and that tool runs on the laptop beside the keys. So when
   main gained commits the laptop has not built yet, it lists them with
   the files they change and asks before it builds: in a dry run too, and
   whatever `--yes` says. Read that list: it is what is about to run
   beside the keys. The tag it builds further down is on that same main.

   It checks the release as it is on GitHub (still a draft, the tag on
   main, one workflow run for it, every archive the size the release
   says). Then it builds the release again:
   it clones the tag, runs the tag's own `scripts/build-agent.sh` (the
   script the workflow ran) and compares the binary inside every archive
   on the release with the one built on the laptop, byte for byte. An
   archive is one folder, named as the archive is, with the program in
   it: the script lists an archive before it unpacks it, into a folder of
   its own, and stops at one that holds anything else. A device does the
   same when it updates: it takes that one file, at that path, and
   refuses an archive with anything else in it, so the file that was
   compared is the file a device installs. A
   difference stops it before anything is signed: the signature is for
   the tagged source, not for whatever the release holds. It then rebuilds
   the revision on the current main with `redundanet release add` (built
   from main, never from the branch), shows what it will sign and asks,
   then signs, opens the pull request `release/index-X.Y.Z` with the
   index and its signature, merges it at exactly that commit once CI is
   green and publishes the draft. It waits for the check named `validate`
   to appear on the pull request, ten minutes at most, and then to pass;
   when GitHub's Actions are behind and the check does not appear, it
   stops without merging and the same command, run again later, takes up
   the signed branch and its pull request. Main asks for an approval of a
   pull request that somebody else opened, which here is one another
   signer started: once the checks have passed the script gives it, to
   the commit it pushed, and only because that pull request changes
   nothing but the index and its signature. Its own pull request needs
   none, and GitHub would take none.
   `--dry-run` stops before signing and is the way to try the comparison.
   The key file is `~/.redundanet/release.key` unless `RELEASE_KEY` names
   another.

   The build is the same on any machine because `build-agent.sh` uses no
   cgo, trimmed paths, an empty build id, the Go toolchain `go.mod` names
   and nothing from the environment; the commit is stamped into the
   binary, so the tree must be clean, which a clone is. Two cases need
   care. A release whose tag predates `build-agent.sh` cannot be compared.
   And once Windows or macOS binaries are code signed after the build,
   those differ from a local build by their signature, and the comparison
   has to be made on the unsigned binary; the script does not do that yet.
   For both, `--trust-github` skips the comparison and says so: the
   signature then vouches for whatever the build service produced.

By hand, the same steps: `scripts/build-agent.sh X.Y.Z DIR` in a clean
clone of the tag and a comparison with the archives, `redundanet release add --fragment
index-fragment.yaml --assets DIR` with the release's archives downloaded
into DIR, then `redundanet release sign --key release.key --index
releases/index.yaml`, commit `index.yaml` and `index.sig` together, publish
the draft release.

To withdraw a release, set `withdrawn: true` on it, raise the revision and
sign again. The key rotates with a record under `rotations` signed by the
key being retired.

## More than one release key

Nothing here is switched on: the source lists one key. This is what the
code does once it lists more.

**The rule.** A build installs from an index only when `index.sig` carries
valid signatures by at least `ReleaseQuorum` different keys of the build's
own `ReleaseKeys`. The keys and the number are the build's, never the
index's: nothing an index says changes which keys the build that reads it
counts, or how many. A signature by a key the build does not carry is not
counted. One by a key it carries that does not verify, or the same key
twice, makes it refuse the whole file.

**The file.** `index.sig` keeps its first signature where it always was,
and lists the others under `cosignatures`. Every signature is over the same
record: the revision, the time of the first signature and the hash. A file
with one signature is byte for byte what it was.

**Signing.** Every signer runs the same command, each on their own machine:

```
scripts/sign.sh release X.Y.Z
```

Each run checks the release and builds it again from the tag, as above, so
a signature says "I built this source and got these bytes". The first run
signs and pushes the pull request; it says how many signatures are missing,
does not merge, and the release stays a draft. Each further run finds the
pull request's index equal to the one it built, adds its signature and
pushes. The run that completes the number waits for the checks, approves
the pull request when another signer opened it, merges and
publishes. When main moved in between and the index built is no longer the
pull request's, the run says so and starts the signatures again. The script
refuses a key that is not one of the source's, whose signature would not
count. By hand, the first signature is `release sign` and each further one

```
redundanet release cosign --key release.key --index releases/index.yaml
```

which refuses unless the file is of this index, every signature already in
it verifies, and its time is not more than five minutes ahead of the clock.
A key that has signed already adds nothing. `release sign` refuses to write
over other keys' signatures of the same index.

```
redundanet release verify [--index releases/index.yaml] [--trust KEY,... [--quorum N]]
```

counts against the keys of the build that runs it, or the ones given, and
ends with status 3 when the signatures are good and too few, 1 for
anything else that fails:

```
release index revision 90: 1 of the 2 signatures this build asks for; signed: ullhlnov; not yet: abcdefgh, ijklmnop
```

The `validate` check runs it on every pull request, so main takes an index
only with the signatures the source asks for.

**A build from before** reads the first signature and nothing else, and
trusts its one key. While that key's signature is the first, such a build
goes on updating itself. An index without it is good for every build that
carries the list, and an older one is then installed again with the
installer.

**The keys change with a release.** A build with several keys has no
rotation records: a release whose source lists the new keys, in an index
signed by the number of the old ones, hands over. One key at a time, so
that a device that was off through the change still finds enough of the
keys it knows. A build with one key follows its rotation records as before.
