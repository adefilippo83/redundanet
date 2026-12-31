# CLAUDE.md

Project instructions for AI-assisted development (Claude Code and compatible
tools). Humans: this file is operational config, not documentation; start
with README.md and docs/README.md.

## What this is

RedundaNet 3: community-run encrypted backup. One static Go binary,
`redundanet`, in the module `agent/` (no cgo, and it needs no container): the agent on
every member device (client and storage roles), the hub on a server (relay,
census collector, status page), and the CLI over the agent's local API on
127.0.0.1:4470. Objects are encrypted on the device and erasure coded k-of-n
onto other members' storage servers; the hub schedules repair without the
owner. Membership is `manifests/manifest.yaml` plus `manifest.sig`, signed
offline by the maintainer's operator key; agents fetch it every five minutes.
Releases are listed in `releases/index.yaml` plus `index.sig`, signed offline
by the release key embedded in every build (the source can list several
and a quorum; today one); the agent self-updates from it
with probation and rollback. The live network's descriptor (name, hub,
operator keys, manifest URL) is built into the binary too
(`agent/internal/version`): every `--network` flag defaults to it and a
device that never joined by hand is seeded from it, so `--network` and
`network join <descriptor>` appear in docs only for another network.
The agent also answers the S3 protocol on a loopback port, off until
`redundanet s3 on` or the page's S3 view turns it on, for tools such as
restic and rclone (`internal/s3`,
`rfcs/0003-s3-interface.md`, `docs/s3.md`): a bucket is a backup set named
`s3:NAME`. One device keeps a bucket; the member's other devices attach
to it and write through that device (`rfcs/0004-shared-buckets.md`), and
one of them can stand by for it and take it when the keeping device is
gone (`rfcs/0007-seats-that-end.md`).
`docs/install.sh` and `docs/install.ps1`, served at redundanet.com/install.sh
and /install.ps1, are the one-line installers (sh for macOS and Linux,
PowerShell for Windows); `redundanet setup` then takes a laptop through
identity, service and join request. Design: `rfcs/0001-redundanet-3.md`; the
package map: `agent/README.md`. `spike/` is the measured prototype that
preceded it and is not edited.

There is a LIVE production network: one hub (`hub-hetzner`), storage nodes
and laptops that self-update from the signed index within an hour of a
release on their channel. Changes ship to real machines.

RedundaNet 2 (a Python CLI, Docker Compose, Tinc, Tahoe-LAFS) ended on
13 November 2026 and its code is no longer in this repository; what is
left of it here is listed in its section below.

## Commands

```bash
cd agent && go test -race ./...     # the agent's gate; CI runs it on Linux, macOS and Windows
cd agent && go build ./cmd/redundanet
cd agent && go vet ./... && test -z "$(gofmt -l .)"   # CI runs both too
```

The join pipeline's Python scripts (only when `.github/scripts/`,
`pyproject.toml` or `poetry.lock` change):

```bash
poetry install --sync                      # env: the scripts' packages, nothing else
poetry run pytest                          # the scripts' unit tests (.github/scripts/tests)
poetry run ruff check .github/scripts      # lint (also: ruff format)
```

CI gates publishing: binaries only build from green commits. Never weaken
that chain.

## Hard rules, RedundaNet 3

- **The Go module has no cgo and must stay that way** (one static binary per
  target).
- **The agent's version is set at release time** by `agent-release.yml` from
  a tag `agent/vX.Y.Z` (a pre-release suffix such as `-alpha.1` is allowed).
  It never touches `pyproject.toml`; a Go change bumps nothing there.
- **Nothing in the manifest can name a release, and nothing in the release
  index can admit a member.** Keep the operator key and the release key
  separate.
- **What a binary trusts is in source, and a release build is one script.**
  The release keys with their quorum, the index address and the network
  descriptor are in `agent/internal/version`; never set them from a
  repository variable, a secret or a workflow input. A build installs only
  from an index that the quorum of its own keys signed
  (`Signature.VerifyTrust` in `internal/release`, the one place that
  counts): nothing an index says changes the keys or the number, and a
  file with one signature stays byte for byte what it was. `scripts/build-agent.sh` is the whole build
  and takes only the version, so the maintainer's rebuild matches CI byte
  for byte: nothing in it may depend on the machine, the path or the time.
  An archive of a release is one folder, named for the version and the
  platform, with the program in it. A device takes that one file and
  refuses an archive that holds anything else (`Extract` in
  `internal/release`, `TestAnArchiveIsOneFolderWithOneProgram`), and
  `scripts/sign.sh` lists an archive before it unpacks it and compares
  that same path (`unpack_archive`): the file that was compared is the
  file a device installs. The script builds nothing that main gained
  before it has shown the commits and been told yes, in a dry run too
  and whatever `--yes` says (`main_gained`): what it builds runs beside
  the keys.
- **Agents apply only a signed manifest with a higher revision.** Every
  manifest edit raises `revision` by one; `redundanet validate --manifest
  manifests/manifest.yaml` must pass (CI runs it); the maintainer signs `manifest.sig` offline. Unknown
  keys are errors; the v2 keys are the only ones set aside.
- **A manifest is counted against the one in force.** Where a manifest
  sets `network.operator_quorum`, the next revision takes that many
  operators' signatures. The operators and the number a device counts
  against are those of the manifest it has in force, or of the descriptor
  when it has none, never those of the manifest it is checking: a revision
  cannot lower the bar for itself. The counting is in one place,
  `Signature.Verify` in `internal/manifest`. Every operator signs the same
  record, which did not change, and a network without the key keeps
  `manifest.sig`, `operators.yaml` and its descriptor byte for byte.
- **Every signed revision is kept under its number**, as
  `manifests/revisions/NUMBER/manifest.yaml` and `manifest.sig`, written
  by `scripts/sign.sh manifest` and checked by `validate`. A device that
  missed a change of operators asks for the ones in between (`between` in
  `internal/membership`) and applies each through `apply`, the one place
  a fetched list is taken, never on other terms. A kept revision is not
  edited or removed, and a device that has no list yet does not ask.
- **`migrate-node` stops and starts the whole stack.** The Tahoe services
  share tinc's network namespace, so the stack is only ever taken down whole
  (every profile named) and brought back in one `up`, tinc first; never one
  container at a time. Keep `agent/internal/migrate` that way.
- **The local API is loopback only** with the browser guards the RFC lists
  (one-time login link, session cookie, CSRF token, Host and Origin checks,
  no GET that changes state). Never bind it to the LAN. The S3 key pair is
  in no page that is merely read: the one page read after the form that
  asks for it shows it, and the page's own refresh never does
  (`TestS3FromThePage`). The page lives
  under the session's own address (`/s/<key>/`) and its links are relative,
  so a new link or form action never starts with `/`; the CLI signs its
  requests and never sends the token.
- **The status page and the diagnostics bundle carry no address, path or
  storage index.** Keep the allowlists in `internal/collector` and
  `internal/diag`.
- **What a hub remembers and publishes is on a list.** Each hub keeps
  its own history in a file of its own (`history.sqlite`, the one place
  `internal/collector` keeps one), which is copied to no other hub. It
  has days and events of the storage devices the manifest lists and of
  the network as a whole, and nothing of another device: no day and no
  event of a laptop. `history.json` and `metrics` hold the fields and
  labels on the list of
  `TestTheHistoryAndTheMetricsHoldWhatTheListSays`, which names a device
  by its manifest name: a new field or label is not published until that
  list says so. The four answers are made once for every status and sent
  from memory. The page takes no script and no inline style: what it
  draws is built in Go and coloured by its style sheet (`TestVerdict`).
- **Only `internal/head` writes a device's root.** A backup run, a
  conversion and whatever else changes the device's index hand it a change,
  which it makes to the index as the storage servers hold it at that
  moment. It reads the root by the rule in `Roots.Trusted`, publishes
  nothing over a root of this device that does not open, and every root it
  writes carries the note of the root before it. `TestOnlyTheHeadWritesARoot`
  fails when another package calls `PutRoot`. While the S3 interface is
  on it holds the head (`Hold` in `internal/head`): the root is read once
  and the index kept in memory, which is sound only because one process
  writes a device's root. Nothing else holds it.
- **What a root's note names is referenced.** A cleanup counts it for
  every device of the member, as it counts what the snapshots name, and a
  note or a listing it cannot read stops it: nothing is deleted. What
  the roots it could read name is still brought back from under a delete
  token before it stops (`TestCleanupBringsBackBesideARootItCannotRead`).
  `internal/tail` is the one place a note is read. A tail has one form and
  a listing has entry version 1, 2 or 3, all decoded strictly: a new field
  in either is a new version, never an optional one. Version 3 is a
  listing of pages (`internal/snapshot`, `pages.go`): a reader holds a
  page to what the listing above it says and never to where the pages are
  cut, a folder is listed whole or not at all, and an error about a page
  names it by its number, never by a key.
- **The S3 interface listens on loopback only.** `Service.listen` in
  `internal/s3` is the one place its listener is made, and it refuses an
  address that is not a loopback IP, at `s3 on` and at every start of the
  agent. Every request is signed with the device's key pair (Signature
  Version 4, the Host header covered, 15 minutes): no anonymous access, no
  presigned URL, no CORS. Access from the LAN is a decision of its own
  (RFC 0003), never a flag added in passing. That is so on every device,
  attached to another's bucket or not: nothing of a shared bucket is a
  reason to change it.
- **An S3 client is told OK only when the network holds the change**: the
  object's bytes on the storage servers, the change in the tail, and the
  root that carries the tail confirmed by a majority. Nothing is answered
  from memory alone. The tail never passes its hard limit: a write that
  would is made after a fold or refused with `503 SlowDown`. Stopping the
  agent folds nothing.
- **Nothing that was stored in a bucket is taken away before a state
  holds it.** Before a key is deleted or given other content, `guard` in
  `internal/s3` has the committer fold the bucket and make an entry of
  what it holds in the hidden set `s3:.before.NAME` (`beforeSetOf`),
  whenever the key holds something no entry has: stored since the last
  one, or the last one older than `beforeFresh`. That fold is never left
  out for a count or a time, and a removal whose entry cannot be made is
  refused with `503 SlowDown`, not made without it
  (`TestTheEntriesABucketCouldGoWithout`, `TestARemovalWaitsForItsState`).
  The only entries a count limits are those the bucket could go without,
  of a key the last entry holds. Two designs that limited the others by
  time failed the trial of a cluster that was taken
  (`TestABucketEmptiedJustAfterABackup`): a rate is a gap, and the
  program's own upkeep falls into it. `pruneBuckets` is the one place a
  state is dropped, and keeps every entry for `beforeAll`, which is
  longer than `beforeFresh` by the day a removal's entry is promised
  for. That is a time and never a count: a count is one that whoever
  empties a bucket can reach (`TestEveryStateBeforeARemovalForADay`).
  The entries are the keeping device's; the set's name is one an
  earlier agent leaves as it is
  (`TestTheSetOfTheEntriesIsNoBucketOfAnEarlierAgent`).
- **A device answers a question about a bucket only for a bucket of its
  own that it shared with the asking device**, and only to a device of
  its own member (`Service.Kept` in `internal/s3`, behind `Remote.serve`
  in `internal/shareproto`, which refuses another member's). A bucket
  that is not shared and one that is not there are answered alike. The
  changes it makes for another device are those of an object and of an
  upload in parts, in that bucket and in the form its own requests make
  (`keptChange`): making, deleting and pointing a bucket cannot be asked.
  The question and its answer have a version and are decoded strictly
  (`TestTheQuestionAndItsAnswerArePinned`): a new field is a new version.
  A question is bounded in size and in time on both sides. A device
  started with `--no-remote` answers none.
- **A device attached to a bucket tells its program OK only after the
  keeping device answered that the network holds the change.** It keeps
  no change to send later, and holds nothing of the bucket: no tree and
  no tail. `s3-shared.json` is read strictly, and a list the agent does
  not read shares nothing and is not written over.
- **A bucket that several devices can keep is kept by one at a time,
  and the rule is to write and then to read** (RFC 0007, step 3). Each
  device writes its own root and no other. Who keeps a bucket, at which
  number, and who claims it stand in the tail of that device as records
  that every fold carries (`standing` in `internal/s3`), and a device
  reads them from the roots of the member's devices (`see`): a reading
  it cannot be sure of is no reading. One that gave an older root of
  the device than the device confirmed, which is so when a fold had a
  root confirmed beside it, is made once more and never built on
  (`TestAReadingBesideARootOfTheDevicesOwn`). A device that keeps a
  bucket with a number answers OK for a change only after the root that
  carries it is confirmed and a reading that began after that shows no
  other device that claims the bucket or keeps it at a higher number
  (`checked`, in the committer); otherwise the change is answered
  `503 SlowDown`, or the bucket is given up. A device that takes a
  bucket writes its claim, one more than the highest number it saw,
  has that root confirmed and only then reads (`decide`): it gives way
  to a device that keeps the bucket at its number or higher, or that
  claims a number not below its own; once it keeps the bucket it
  stands by for it no longer
  (`TestADeviceDoesNotStandByForABucketItKeeps`). Nothing is settled
  by which key is lower (`TestTwoDevicesThatClaimTogether`), and there
  is no clock
  in the rule: the times of `SwitchTimes` say when a device tries,
  never why it is safe. A device that gave no answer is asked once in
  a look, for all of its buckets, and has given none since the
  question it did not answer was asked
  (`TestADeviceThatIsGoneIsAskedOnceInALook`,
  `TestSilenceIsCountedFromTheQuestionThatWasNotAnswered`). A device
  whose time is up as a look begins, or a moment after it
  (`SwitchTimes.moment`), is asked once more with a short bound and
  the bucket is taken in that look
  (`TestALookThatComesRoundAMomentEarlyTakesTheBucket`,
  `TestTheLastQuestionIsShort`); an attached device asks such a device
  with the same short bound, and does not wait a second time for one
  that left a program's request unanswered, whichever came first, its
  question or the request
  (`TestAnAttachedDevicesLastQuestionIsShort`,
  `TestADeviceThatGaveAProgramNoAnswerIsNotWaitedForTwice`). A read is
  answered only within `readFresh` of
  a sure reading (`TestAReadOfABucketThatWasTaken`), and a device that
  could not read the roots for longer says so to a device that asks
  whether it keeps the bucket, which counts that as no answer (`sure`,
  `TestAKeepingDeviceThatCannotReadTheRoots`). A bucket without a
  number, which is every bucket no device stands by for, is answered
  as before.
- **A device that takes a bucket answers nothing for it until all of it
  is here.** Its claim stands until the tree and the changes that
  waited in the root of whoever kept the bucket last are in its own
  tail, and the first root that says it keeps the bucket carries all
  of it (`commitTaking`). Until then `may`, `who`, `number` and
  `Service.Keeps` refuse the bucket (`errHalfHere`), and a claim that
  is given up takes away what was made, after the sharing and the
  lendings that came with it are forgotten (`withdraw`;
  `TestATakingThatStopsHalfway`, `TestATakingThatIsGivenUpHalfway`).
  What comes with a bucket is its tree, the changes that waited, whom
  it is shared with and the issuers it is lent to: `Book.Adopt` in
  `internal/seat` is the one place a lending comes from another
  device's root, it lends to no issuer that was ended on this device,
  and a seat that was lent as a text is not carried. An upload in
  parts is not taken.
- **The records of a switch are pinned, and an earlier agent reads
  them as nothing.** `kps`, `clm`, `sby`, `lnd` and `wtd` stand in a
  tail and `gvn` is a change; the tail keeps its one form, which
  carries an operation's word and does not read it, and a cleanup
  counts what they name, which is nothing. The questions `who` and `num` between a
  member's devices have version 2, and every question and answer of
  version 1 is byte for byte what it was
  (`TestTheRecordsOfASwitchArePinned`). A device from before gives a
  bucket no number, so nothing stands by beside it (`standbyGuard`,
  `TestADeviceFromBeforeGivesNoNumber`). What stands is in every root
  and no fold takes it away, so it is held to a part of the tail's hard
  limit (`fits`), wherever it grows: a number, a standing by, a claim,
  and a bucket with a number that is shared with one more device or
  lent to one more issuer. A taking has half as much again
  (`fitsTaken`), and where that is not enough the bucket is not taken
  (`TestWhatStandsInARootIsBounded`). A new record that stands is
  asked there too.
- **The root of a device the member revoked says nothing of who keeps
  a bucket.** `see` in `internal/s3` leaves it out, read or not: its
  `kps` and `clm` count for nothing, it makes no reading unsure, and no
  device takes a bucket from it or attaches to it by itself
  (`candidates`, `keepers`; `ErrKeeperRevoked` says the way, which is
  `s3 copy --device` at a person's word). Revoked is every certificate
  of the device, serial 0, by the device's own member (`revokedDevice`
  in `cmd/redundanet`): a revocation that names a serial changes
  nothing here. A device's own root is always in its reading. Until a
  device is revoked its root counts where the bucket is shared with it,
  by the rule below
  (`TestTheRootOfARevokedDeviceSaysNothingOfABucket`).
- **A device goes by what a root says of a bucket only within the
  bucket's circle** (RFC 0007, step 5). On the device that keeps the
  bucket, or gave it up and has not let it go, the circle is the devices
  it shares the bucket with by its own list and the ones that wait
  (`Service.goesBy` in `internal/s3`, behind `Config.Counts`). On a
  device that is attached or stands by it is the device it is attached
  to, the devices that one's root names in `lnd`, the device a `sby` of
  the circle names, and the same from each (`seen.circle`). `most`,
  `ahead`, `notBelow`, `keeper` and `standers` take the circle, and
  nothing reads a `kps`, a `clm` or a `sby` of another device past them.
  A bucket shared with every device has every device in its circle. A
  device takes a bucket only from a root that names it, and not as a
  device that waits (`seen.names`), which it looks for before it writes
  a claim and again once the claim is confirmed (`ErrNotNamed`), and a
  device that neither keeps the bucket nor is attached to it takes none
  (`ErrNotAttached`). A bucket that was given up says whom it is shared
  with for as long as it has not left (`standing`). The circle itself
  came with no record: `sby` carries in `Key` the device its writer is
  attached to, which an earlier agent does not read, and a `sby` without
  it is one of a release before (`TestWhoseWordAboutABucketCounts`,
  `TestTheCircleOfABucket`,
  `TestABucketIsTakenOnlyByADeviceItsRootNames`). What a device noted of
  the device it was attached to, since when that one gave no answer and
  until when the roots are not read again, is that device's: it is
  forgotten when a person attaches the device again or detaches it
  (`anew`, `TestADeviceAttachedAgainByHandLooksAnew`).
- **The rule of whose word counts is in force for a bucket where a root
  says so, and an earlier agent takes no bucket from such a root.** A
  device that keeps a bucket with a number, or gave it up and has not
  let it go, writes beside its `kps` a `lnd` that names nobody, with
  `flagCircle` (`mark` in `internal/s3`, `records.go`): `Part` 1 says
  the rule is in force, `Part` 0 that it is not yet. An agent from
  before reads no lending with a flag it does not know and takes no
  bucket whose root has one, so from the first root with the mark none
  takes the bucket. The device puts the rule in force only after a root
  with the mark was confirmed and a reading that began after it showed
  nobody ahead, of every device of the member and by all they say
  (`checked`): a taking that an earlier agent began on the root before
  is seen there, and is given the bucket as it was. A bucket is in
  force from its first root when it is given its first number
  (`number`) or is taken from a device whose root says so (`decide`),
  and a device that finds its own root without `Part` 1 begins again
  (`place`). Until then the keeping device goes by every device
  (`shares`). A device that is attached or stands by goes by the word
  of the device of its circle that keeps the bucket at the highest
  number (`seen.circle`): where that root does not say `Part` 1, or
  where no device of the circle keeps the bucket and one stands by
  without saying for which device, every device of the member counts
  and all they say, as before the rule; where the circle says nothing
  of the bucket, no other root counts. Where the rule is in force a
  `clm` counts only with `flagCircle`, which a device that knows the
  rule writes, and a `kps` of a device of the circle counts as it is
  written (`says`). Whether the rule is in force is never decided by a
  device's own version, only by a root: two devices that count
  differently would both take a bucket
  (`TestTheRuleIsInForceAfterARootAndAReading`,
  `TestABucketTakenFromADeviceWhoseRuleIsNotInForce`,
  `TestADeviceAttachedToOneFromBeforeThatLetTheBucketGo`,
  `TestTheCircleOfABucket`). The mark has one form (`isMark`), is
  pinned with the flags and has its room (`fits`).
- **Whom a bucket that has a number is shared with changes by writing
  and then reading, through a device that waits.** A `lnd` with
  `flagWaits` names a device that is counted and takes nothing: it is of
  the circle, `seen.names` is false for it, and the keeping device
  counts it from before its root says so until after the root says so no
  longer (`carried`, `goesBy`). A device the bucket is shared with from
  now on waits until the root that says so is confirmed and a reading
  that began after it shows no device of the circle that claims the
  bucket; beside such a claim the bucket is not shared (`arrive` in
  `internal/s3`, `counted.go`). A device the bucket is taken back from
  is answered no longer at once, and waits, in `s3-unsharing.json`,
  until the root in which it waits is confirmed and a reading that began
  after it shows no `clm` of the device as a device that knows the rule
  writes it and no `kps` of it above this device's number (`settle`): an
  earlier agent takes no bucket whose root carries the mark of the rule
  above, so what it claims holds nothing up. A device is on the list of
  the shared or on that of the waiting at every moment: the second is
  written first (`stillCounted`), with the interface off too, since the
  root says what it said. A device that takes the bucket takes the ones
  that wait along as they are, and ends their waiting itself (`adopt`).
  An earlier agent does not read a `lnd` with that flag and takes no
  bucket beside it, which is what should happen; the flag is pinned with
  the others (`TestTheRecordsOfASwitchArePinned`). The waiting form of a
  record has its room (`fitsWaiting`). The file is read strictly, and
  one the agent does not read counts every device, refuses the unshare
  of such a bucket and is not written over
  (`TestABucketIsSharedByWritingAndThenReading`,
  `TestADeviceThatWaitsTakesNothing`,
  `TestABucketIsTakenBackByWritingAndThenReading`,
  `TestTheDevicesCountedStillAreReadStrictly`). There is no clock in it,
  as in the rest of the switch.
- **Standing by and taking are the command line's alone**
  (`needS3Switch` in `internal/api`,
  `TestStandingByAndTakingAreTheCommandLines`): no session of the page
  asks them. A device stands by for a bucket it is attached to, of its
  own member, with the member secret on it; a seat stands by for none
  and takes none, and neither does a device started with
  `--no-remote`.
- **A device that lets a bucket go stands by for it, and nothing else
  begins a standing by without a person.** `standAgain` in
  `internal/s3` puts it with what stands before the change that lets
  the bucket go is made, so one root says both, and `Service.Standby`
  is the only other place a device begins to stand by. Its wait is the
  one the device that took the bucket stood by with, which that
  device's root says for as long as it keeps the bucket (`wtd`), or
  the device's own. It is decided once for a bucket that was given up:
  `s3 standby --off` is not overruled, and a device that is detached
  from the bucket stands by no longer (`Detach`). Such a device takes
  the bucket back only from a device that has answered it (`unheard`
  in `standRound`): two devices that reach the storage servers and
  not each other would otherwise take it from one another in turns
  (`TestADeviceThatLetABucketGoStandsByForIt`,
  `TestADeviceTakesABucketBackOnlyFromOneItHeard`).
- **A seat follows a bucket to a device its issuer named, and to no
  other.** `issuer --standby KEY` names the devices that stand by for
  the one that appointed the issuer: whole keys, which are no secrets,
  in the issuer's answer and nowhere in a seat's certificate. A device
  on a seat keeps them in `seat-standbys.json`, which is read
  strictly; `seat-keeper.json` is byte for byte what it was.
  `mayKeep` in `internal/s3` is the one place that says which devices
  a seat attaches to, the one that made its seat and the ones named
  so, and it goes with the one that keeps the bucket at the highest
  number and never back to a lower one (`follow`), which looks again
  at its next look while the device it is attached to gives no answer
  and another can have the bucket, less often for one that is long
  away, and at once when that device answers that it keeps the bucket
  no longer (`TestAnAttachedDeviceLooksAgainSoon`,
  `TestAnAttachedDeviceLooksLessOftenForOneLongAway`,
  `TestAnAttachedDeviceIsToldThatTheBucketWent`). A device that let go
  of a bucket answers for it as for one that is not there, to every
  device alike; the attached device tells its program `503` for that
  where the bucket can be another device's, and passes the refusal on
  once it looked and found the bucket with no other (`went`, the one
  answer of a keeping device that an attached one does not pass on as
  it is; `TestAProgramIsToldToAskAgainWhileItsBucketMoves`). What a
  program still waits for from the device a bucket was attached to is
  ended with `503` when the bucket is attached to another device or
  taken by this one (`moved`;
  `TestAProgramThatWaitsIsReleasedWhenItsBucketMoves`,
  `TestAProgramThatWaitsIsReleasedWhenItsDeviceTakesTheBucket`). A seat
  that was lent as a text follows nowhere. A bucket named at start with its
  device (`--s3-attach BUCKET=DEVICE`), on a device that is no seat,
  is asked of that device and of no other
  (`TestAnIssuerNamesTheDevicesThatStandBy`,
  `TestTheStandbysOfATakenSeat`).
- **A bucket named with `--s3-attach` is never made by that device**
  (RFC 0005). Until it is attached every request for it is answered
  `503`, the one to make it too (`awaited` in `internal/s3`): a tool
  that makes the bucket it does not find would make a second one. The
  agent attaches only to a device that alone answers for the name: two
  that answer are two buckets, and it attaches to neither. It makes no
  take-over. `redundanet s3 ready` names no bucket, since what runs it
  keeps its line where more people read.
- **A seat is held to its list by the role in its certificate**
  (RFC 0005), on every storage server, hub and device. A storage server
  takes from it a share of an object that it signed itself, and reads or
  answers for an object of its own member (`seatMay`, `seatOwn` and `put`
  in `internal/shareproto`); a hub connects it and relays for it, and
  takes no other frame (`seatFrame` in `internal/hub`); a device of its
  member takes its question about a bucket, gives it no status and starts
  nothing (`Remote.serve`), and `Service.Kept` in `internal/s3` answers
  it only for a bucket lent with that seat. What is not on the list is
  refused, and a new request or frame is not a seat's until the list
  says so (`TestTheRequestsOfASeatArePinned`,
  `TestTheFramesOfASeatArePinned`). A seat's certificate has that one
  role. A delete token or a root that a seat signed is refused, whoever
  brings it. The role is read from the certificate of the connection a
  stream came on and from nowhere else
  (`TestNoPeerIsBuiltWithoutItsCertificate`). A hub does not start on
  a seat's identity, nor does the `object` command (`noSeat`).
- **A seat holds no key of the member: not the member secret, and
  nothing made from it** (RFC 0005). The identity `identity take` and
  `pod --seat-file` write has none, and an agent that finds a seat's
  certificate beside one does not start (`seatKeeper`); an engine with
  a seat's certificate takes none (`engine.New`) and makes an object's
  key from a secret of the device's own (`object.OwnSecret`). Every
  line outside `internal/identity` that touches the member secret is
  on a list (`TestTheMemberSecretIsUsedWhereTheListSays`): a new one
  says what an agent on a seat does there.
- **An agent on a seat is the S3 interface and nothing else.**
  `seatAgent` in `cmd/redundanet` builds what it stores with, and has
  no head, no job, no book of seats and no member secret in it
  (`TestASeatsAgentHasNoHeadAndNoJobs`). It keeps no bucket and makes
  none (`errSeatKeeps`), writes no root, runs no backup, cleanup or
  restore test, lends, pairs and revokes nothing, answers none of the
  member's devices and sends a hub no census. It attaches to the device
  that made its seat (`ServiceConfig.Keeper`), which `seat-keeper.json`
  names, or to one that its issuer named as standing by for that
  device, and to no other: that file is read strictly, and an agent on
  a seat does not start without it.
- **`identity take` writes over no identity.** It takes one seat, from
  the input or a file and never from the command line, on a device
  that has none, of the network the device is on (`takeSeat`); a file
  of several seats is refused. `pod --seat-file` goes on with the seat
  the device took and stops where the file holds another: a device
  that takes a seat starts with an empty data directory.
- **A bucket is shared with a seat by lending, and in no other way**
  (RFC 0005). `Book.Lent` in `internal/seat` is the one place that says
  a seat was lent with a bucket, and `Service.answer` in `internal/s3`
  goes by it for a seat and by nothing else: a bucket shared with every
  device of the member is not a seat's. A lending is written in
  `seats.json` and never in `s3-shared.json`, so that an earlier agent
  put back shares nothing with a seat; it is not changed, only ended.
  An ended seat is answered nothing from that moment and is never lent
  again: what was read for it is not given to it, and a change of its
  that waited is not made (`Unseat`, and the committer, which makes no
  change whose request ended before it was begun). A bucket's lending
  and its sharing are forgotten, in the files, before the bucket is
  removed, or it is not removed (`Service.removing` in `internal/s3`,
  the one way a bucket goes): no lending outlives the bucket it names,
  whatever becomes of the root that carries the removal.
- **A lending that only reads is the keeping device's word, held in one
  place** (RFC 0005, step 6). `Book.Lent` says in one answer whether a
  seat was lent with a bucket and whether to read only, and
  `Service.answer` in `internal/s3` refuses such a seat every question
  that is not a read (`reads`): a new kind of question is a change until
  that list says otherwise
  (`TestASeatLentToReadOnlyChangesNothing`). Nothing in a seat's text,
  in its certificate or in a question says it, and a device on a seat
  decides nothing by it. `seats.json` has version 2 while a lending only
  reads and version 1, byte for byte, when none does: an earlier agent
  put back does not read a book in which a seat only reads, and answers
  no seat, never one that only reads as one that writes
  (`TestALendingThatOnlyReads`). `seats lend --read-only` is refused
  beside an earlier agent before 3.0.86 (`readOnlyGuard`), and is asked
  by a request of its own on the local API, which an earlier agent does
  not know and so lends nothing: never by a word added to the request
  that lends. A name is lent one way or the other.
- **A seat is made with the phrase, or signed by an issuer that the
  phrase appointed, and it is ended for good with the phrase and with
  nothing else** (RFC 0005, RFC 0007). `seats make` and `pod --seats`
  make seats, `seats appoint` appoints an issuer, and `seats revoke`
  revokes, with `--made-before` too: each holds the phrase to the
  device's own member before it does anything, and none keeps it. An
  issuer is appointed with the phrase and with nothing else, and it
  signs seats that end and nothing else. Lending and ending take no
  phrase and make no key.
- **An issuer's signature is checked in one place and is good for one
  thing.** `verifySeat` in `internal/identity`, behind
  `SignedCertificate.Verify`, is that place: a certificate an issuer
  signed has the one role `seat` and serial 0, ends after it begins and
  within the hours of the appointment the member signed, is not older
  than that appointment and does not outlive it, and is for a key that
  is neither the issuer's nor the member's
  (`TestAnIssuersSignatureIsGoodForASeatAndNothingElse`). The
  appointment travels in the certificate and is the member's word.
  Nothing else an issuer signs is anything: no root, no delete token,
  no revocation, no appointment and no certificate of another role. The
  records are pinned (`TestASeatThatEndsIsPinned`), a certificate with
  no issuer is byte for byte what it was
  (`TestACertificateOfTodayHasNoNewField`), and an agent from before
  reads no seat that ends
  (`TestAnAgentFromBeforeDoesNotReadASeatThatEnds`): a new field in a
  certificate is a device from before that refuses it, and is added
  only where that is what should happen.
- **A seat that ends is refused from its end on, by the clock of the
  one that checks.** `AllowAt` in `internal/manifest` is the one place a
  device is admitted. It refuses a seat past its end, a seat whose
  issuer was revoked (by the issuer's key with the serial of its
  appointment, or with serial 0) and a seat made before the moment of
  the member's record; the moment it goes by is never earlier than the
  signing of the manifest in force. A connection that is open is asked
  again (`recheckEvery` in `cmd/redundanet`), and a storage server and a
  device of the member ask it for every request of a seat (`admitted`
  in `internal/shareproto`). What a seat stored stays, and is read as
  before (`TestAStorageServerHoldsASeatToItsEnd`).
- **One record ends every seat made before a moment, and it is the
  member's word.** `seats revoke --made-before` signs it with the
  phrase, under a domain of its own. It ends the seats whose
  certificate is older and the issuers whose appointment is (`MadeAt`
  in `internal/identity`), and covers no certificate that is not a
  seat's: it touches no laptop, storage node or hub. A device keeps one
  for a member, the latest, in `seats-ended.cbor`, and it is not one of
  the revocations a device keeps a bounded number of
  (`TestTheRecordThatEndsSeatsIsKeptOneForAMember`). A hub keeps it and
  sends it to each device that connects; a storage server takes it from
  a device of the network, and from no seat and no node without the key
  (`TestAStorageServerTakesTheRecordThatEndsSeats`). A moment that is
  still to come is refused where the record is signed
  (`madeBeforeMoment`). `Book.EndedBefore` takes out of `seats.json`
  what the record ends, and only for a record of the device's own
  member.
- **A bucket is lent to an issuer by `seats appoint`, and in no other
  way.** The book holds an issuer by its public key and the serial of
  its appointment, and holds nothing that signs: the issuer's text
  leaves `seats appoint` in one place, its output or the file `--out`
  names, and is never sent to the agent (`TestSeatsAppoint`).
  `Book.Lent` goes by the certificate of the connection a question came
  on: by the device's key for a seat the member signed, and by the
  issuer and the appointment's serial for a seat that ends
  (`TestABucketIsLentToAnIssuer`). While the book holds an issuer it has
  version 3, which an earlier agent does not read, and it is version 1
  or 2 byte for byte once the last issuer left
  (`TestABookWithAnIssuerIsReadStrictly`). `seats appoint` is refused
  beside an earlier agent that would not read such a book
  (`issuerGuard`), and is asked by a request of its own on the local
  API. `seats revoke` leaves room for the revocations of devices
  (`revocationsKept`): seats that do not fit are not revoked in part.
- **The issuer's listener is its own, and is held to one question.**
  `Listen` in `internal/issuer` is the one place it is made. With
  `--local`, where whoever reaches the port is given a seat, it refuses
  an address that is not a loopback IP. `May` is the one place that
  says who is given a seat, and a server without it answers nobody:
  another way to say who may ask is a decision of its own, never a flag
  added in passing. The question and its answer have a version and are
  decoded strictly (`TestTheQuestionAndItsAnswerArePinned`), are
  bounded in size and in time, and an address asks a bounded number of
  times a minute (`TestWhatReachesThePortIsBounded`). The question has
  no field for a key: the seat is for the key the asking end proved.
  The `issuer` command is no agent: it has no data directory, no
  identity on the network and no member secret, and reaches no storage
  server and no hub. An issuer's text comes in by a file, to `issuer`
  and to `seats show`, never by a command line, and is in no log
  (`TestTheLogHoldsNothingOfAnIssuer`, `TestTheIssuerCommand`).
- **The issuer is the one program that listens beyond its own machine,
  and only where a cluster says who asks** (RFC 0007, step 2). The
  local API and the S3 interface stay loopback only, on every device
  and in every pod: nothing of the issuer is a reason to change them.
  `issuer` takes exactly one of `--local` and `--kubernetes`, and
  `Listen` takes an address that is no loopback IP for the second
  alone. `Local` answers the programs of this machine and no other
  (`TestLocalAnswersThisMachineAlone`). `Cluster.May` in
  `internal/issuer` (`kube.go`) is the one place that says which pod is
  given a seat: the token is checked by the issuer itself against the
  cluster's public keys, for the issuer's own audience and no other,
  the cluster's own server's included; the pod it names is read from
  the cluster's server and has to be in the issuer's namespace, that
  pod and not a later one of its name, labelled `redundanet.com/seat`,
  not being deleted and not ended; and a pod is one device, held to
  the first key it asked with (`TestWhatIsGivenNoSeatInACluster`,
  `TestAPodOfTheClusterIsGivenASeat`). Whatever cannot be checked is
  refused: a key that is not known, an algorithm not on the list, keys
  that cannot be read. The issuer asks the cluster as its own account
  (`TestTheIssuerAsksAsItsAccount`), which reads a pod of its namespace
  and has no other right: it reviews no token, reads no Secret, runs
  nothing in a pod and deletes none, and a design that needs more is a
  decision of its own.
  No token is in a log, the pod's nor the account's. Each copy of an
  issuer holds the one key of a pod by its own memory, which is
  bounded (`TestTheNamesAnIssuerRemembers`); the copies share nothing,
  and the docs say what that leaves open.
- **A device on a seat that ends asks the issuer it was told of, and
  its identity is written once.** `pod --seat-from` makes the device's
  key, asks with that one key until it is answered and takes the seat
  through `takeSeat`: an identity is still written in no fifth place.
  The device holds an address to the issuer's key before it sends
  anything (`TestAnIssuerOfAnotherKeyIsToldNothing`), and holds the
  answer to a seat that ends, for its own key, by that issuer. A
  certificate that was signed again is kept in memory (`seatLife` in
  `cmd/redundanet`) and is never written to the identity file; the
  agent presents it on the connections it makes from then on, and what
  the device signs carries it (`Config.CertNow` in `internal/engine`).
  At the seat's end, with no other, the S3 interface answers
  `503 SlowDown` to every request (`TestTheInterfaceAtItsSeatsEnd`). A
  seat that ends has no `rn3:seat:` text (`endsNoText` in
  `internal/seat`): it is asked for, not handed over.
- **A device on a seat leaves a peer that refused its certificate
  alone, and no other device does.** A seat that ends is refused by a
  storage device from before, by every device from its end on, and by
  a device that knows its issuer revoked: the device on the seat dials
  such a peer again after half a minute, then after twice as long each
  time, up to ten minutes (`wasRefused` in `internal/transport`). What
  counts is what `refusedCertificate` names and nothing else: the
  alerts TLS has for a certificate, and the close by which a peer says
  that it looked again and no longer admits the device, each only when
  the other end sent it. From the refusal until a connection to that
  peer is filed again, a request to it is answered at once that there
  is no path, and is not made to wait for a connection that nobody is
  making (`TestARequestToAPeerThatRefusedDoesNotWait`,
  `TestAPeerThatNoLongerAdmitsASeat`). It
  is so only where `Config.Seat` says that the device runs on a seat
  (`TestAPeerThatRefusesTheCertificateIsLeftAlone`): a laptop that was
  admitted a minute ago is refused only until its peers read the
  manifest, and dials as before
  (`TestADeviceThatIsNoSeatDialsAsBefore`). The channel to a hub has
  its own wait and is not changed.
- **A seat's text is on no command line and in no log.** It leaves the
  agent in one answer, the one to `seats lend`, which the command
  prints to its output, or writes to the file `--out` names for its
  owner alone, and nowhere else; it comes in by a file or the
  input. `seats show` reads seats that way too, and says which device
  each is and nothing of a text (`TestSeatsShow`). The log says how many
  seats and the short names of their devices: no text, no name of a
  lending and no bucket (`TestTheLogHoldsNothingOfASeat`,
  `TestTheLogOfAKeepingDeviceSaysNothingOfASeatsBuckets`). An error
  about a text repeats no part of it. The requests about seats on the
  local API are the command line's alone (`needSeats` in
  `internal/api`): no session of the page asks them, and no page shows
  a seat (`TestTheSeatsAreTheCommandLines`).
- **`seats.json` is read strictly, and the agent is its one writer.** A
  file the agent does not read lends nothing, answers no seat and is
  not written over (`TestTheBookIsReadStrictly`). A seat's text has a
  version and is decoded strictly (`TestTheTextOfASeatIsPinned`): a new
  field is a new version.
- **An object's descriptor has version 1 or 2, and version 2 is a
  seat's.** It says that the object's key came from the writing device's
  own secret. A seat signs that version and no other, and no other
  device signs it (`signerFits` in `internal/object`, held at `Sign` and
  at `Verify`): so a read leaves out its last check, the key under the
  member's secret, for version 2 alone, and keeps it for every object a
  device with the member secret wrote. A new meaning of the key is a new
  version, never a field.
- **A storage node that holds no key is held to its list by its
  certificate** (RFC 0006). What decides is the `client` role and never
  the word `keyless`: a certificate without `client` that is no seat's
  is such a node's (`Keyless` in `internal/identity`, the one place that
  says it), so a certificate cannot leave a word out and be given more.
  `keyless` goes with `storage` and with no other role. A storage server
  gives such a device, for every object, what it gives a device of
  another member (`owns` and `keylessMay` in `internal/shareproto`): it
  stores a share only with a hub's repair task, an object of its own
  member included. A hub takes what a storage node sends and no
  revocation (`keylessFrame` in `internal/hub`). A device of its member
  answers it nothing (`Remote.serve`), and no bucket is shared with it
  (`Service.answer` in `internal/s3`). A delete token, a root, an
  object's descriptor and a statement of a backup run or a restore test
  that it signed are refused, whoever brings them. What is not on a
  list is refused, and a new request, frame or kind of statement is not
  such a node's until the list says so
  (`TestTheRequestsOfAKeylessDeviceArePinned`,
  `TestTheFramesOfAKeylessDeviceArePinned`,
  `TestTheKindsOfAKeylessDeviceArePinned`). No engine is built on its
  certificate (`engine.New`).
- **An agent on a storage node that holds no key stores and repairs,
  and nothing else** (RFC 0006, from 3.0.92). `keylessAgent` in
  `cmd/redundanet` builds what it repairs with, and has no engine, no
  head, no job, no S3 interface, no book of seats and no member secret
  in it (`TestAKeylessAgentHasNoEngineAndNoJobs`,
  `TestWhatAnAgentWithoutTheKeyLeavesOut`). It does not start on such a
  certificate beside a member secret (`keylessHolds`), and a hub and the
  `object` command do not start on its identity (`noKeyless`). Every
  request of the local API that needs the key answers one line
  (`noKeyHere` in `internal/api`), and a new request that needs the key
  answers it too. To a device of its member with the `client` role it
  answers its status and a check for an update, and starts nothing else
  (`TestWhatANodeWithoutTheKeyStartsForItsMember`). The recovery phrase
  is not typed on it: the commands that take the phrase stop before
  they ask for it (`noPhraseHere`). Of the backup settings it reads and
  writes the two caps on the device's traffic and nothing else
  (`nodeLimits`).
- **A node is made without the key where another device certifies it,
  and the member secret is left out in one place.** `pairedRoles` in
  `cmd/redundanet` says what the three makers make (`device pair`,
  `identity certify`, the page): `--storage` alone is `storage` and
  `keyless`, and a storage node is given the key only with `--with-key`
  or the page's second box. `certifiedState` is the one place an
  identity is made for another device, and it leaves the member secret
  out when the certificate says that the device holds none. A device
  takes an identity without `client` only with the word `keyless` in
  the certificate and with no member secret in it (`acceptState`).
  `node init`, `setup --storage` and `identity init --storage` have the
  phrase on the node, so they make a node with the key and take no flag
  that says otherwise. A node that holds the key gives it up in place
  by the rule below, and nothing goes the other way: a node without
  the key is given it by a reset and a new start.
- **A pairing without the key says so in its first sealed frame, and
  nothing else of the exchange changed.** The open carries `keyless`
  only then (`PairWithoutKey` in `internal/pairing`); every other frame,
  and the open of every other pairing, is byte for byte what it was
  (`TestTheOpenSaysANodeWithoutTheKeyAndNothingElse`). A device from
  before 3.0.92 does not read that open and gives no answer, and a
  device that gave none is not certified and not recorded
  (`ErrKeylessUnanswered`,
  `TestADeviceFromBeforeDoesNotAnswerAPairingWithoutTheKey`,
  `TestADeviceFromBeforeIsNotPairedWithoutTheKey`). A new word in a
  frame is a device from before that hangs up: it is added only where
  that is what should happen.
- **One command writes an identity over another, and it is held to one
  change** (RFC 0006, step 4). `identity drop-key`, on a node `node
  drop-key`, has a storage node that holds its member's key go on
  without it. `withoutKey` in `cmd/redundanet` is the one place that
  says what is taken: a certificate for the device's own key, by its
  own member, on its network, with `storage` and `keyless` and no
  other role, with another serial that is not 0, and nothing offered
  that carries a member secret. What comes out is the old identity
  with that certificate and without the secret
  (`TestAnIdentityIsWrittenAgainForOneChange`). `takeWithoutKey`
  writes it after that and before the node confirms the exchange, and
  an identity is written in no fifth place
  (`TestTheIdentityIsWrittenWhereTheListSays`). The command is refused
  on a seat, a hub, a node without the key and a device with no
  storage role (`holdsKeyAsNode`), and while the node keeps a bucket
  or has a seat that is not ended, or when the running agent cannot
  say (`keyInUseOf`). Every other command still replaces no identity
  (`hasIdentity`).
- **A node that asks again says so in its hello, and one pairing
  answers it.** The hello carries the certificate the device has
  (`again`) only then; every other frame is byte for byte what it was,
  and a computer from before hangs up on it, which is what should
  happen: it would certify the node and leave the certificate with
  the key in force (`TestTheHelloSaysANodeThatAsksAgainAndNothingElse`,
  `TestAComputerFromBeforeHangsUpOnANodeThatAsksAgain`).
  `pairing.PairNode` is the one exchange that takes such a hello;
  `Pair` and `PairWithoutKey` answer `ErrAgain` and certify nothing.
  `againFits` in `cmd/redundanet` holds the node to a storage device
  of the member that holds the key, and the page's pairing does not
  answer it. The node confirms only an identity it put in force
  (`Listener.Again`, `NotTaken`), and the computer revokes the
  certificate the node had only after that, by its serial and never
  by serial 0, which would end the new one too.
- **A revocation that names a serial ends a certificate, not a
  device.** A cleanup stops counting a device's root, and a hub drops
  a device from its census, only for a revocation of every
  certificate of the device, serial 0 (`internal/cleanup`, `Forget`
  in `internal/collector`): a node that gave up its key goes on with
  another certificate, and what it backed up is counted as before. A
  hub from before reads such a revocation as the end of the node and
  repairs what it stores, so the hub is updated before a node gives up
  its key, and a hub's page says the version the hub runs
  (`TestThePageSaysWhichVersionTheHubRuns`): no frame says it.
- **What a device with the key kept is removed at the agent's start,
  by a list of what stays.** `finishWithoutKey` in `cmd/redundanet`
  runs before anything in the data directory is opened, on the note
  `key-dropped` beside an identity without the key. `reset.ClearKey`
  keeps what `keptWithoutKey` names, the store and the two caps on
  the device's traffic, and removes everything else: a new file in
  the data directory goes until that list names it
  (`TestTheAgentFinishesAtItsStart`). The note beside an identity
  with the key is removed and nothing else.
- **No bucket name and no key on the status page, in the log or in the
  diagnostics bundle.** `internal/s3` logs counts and codes
  (`TestTheLogNamesNoBucketAndNoKey` reads the log after every kind of
  request), and what a hub is told of a restore test is counts. A name is
  shown only where a file's path is: by the device's own page and
  commands. Of a shared bucket that is so for both devices
  (`TestTheLogOfNeitherDeviceNamesABucketOrAKey`), and of a bucket that
  goes from one device to another for every device that sees it
  (`TestTheLogOfASwitchNamesNoBucketAndNoKey`).
- **Deletion is two-phase** (7-day immunity on the server's clock, 30-day
  window, record kept after the purge so repair never fills a deleted
  object in). Do not shortcut it.
- **A grace only lengthens at once.** A store goes by the grace it has
  in force, which it keeps in its index (`internal/store`, `grace.go`):
  more days are in force as the store is told them, fewer only once the
  days of the grace in force have run on the store's own clock with the
  manifest still naming them, and a member is kept for the grace that
  was in force when the store noted them, when that is the longer
  (`TestAShorterGraceWaitsForTheOneInForce`). No manifest in hand names
  no grace. A new way to drop a member's data goes through it.
- **A surplus share is given up by writing and then reading.** A
  storage server marks the share as going (`Store.Going`) before it asks
  the others what they hold, and from then on tells every other device
  what it holds without it (`Store.Answer`, the answer to `has`): of two
  servers that give up the same share number together, at least one is
  asked after it marked, and keeps the other from going on. A node gives
  up one share at a time (`release` in `internal/repair`). The mark is
  in memory and ends with the release that set it
  (`TestTwoNodesThatGiveUpTheSameShareTogether`,
  `TestANodeGivesUpOneShareAtATime`).
- **A storage server holds what it is given to the manifest in force.**
  The rules are the manifest's own and are in one place, `Stores`,
  `Repairs` and `PerServer` in `internal/manifest`: an owner's device
  stores under the network's encoding, or under the one a transition
  retires for as long as the manifest carries it; a repair is for those
  and for an encoding that asks no more of the network, no more shares
  and no more bytes for each byte; and a repair leaves a server with no
  more share numbers of an object than placement gives one when as many
  listed servers are gone as the encoding survives. A server asks them
  through its policy (`Encoder` in `internal/shareproto`, in `put`), and
  the agent's policy is held to that interface in source
  (`manifestPolicy` in `cmd/redundanet`): a policy that is no `Encoder`
  is a test's. No object has segments above `object.DefaultSegmentSize`.
  The store counts the shares it holds whole, and holds the number where
  a put begins and again where it completes (`BeginRepair`,
  `Put.Complete`; `TestRepairsThatComeTogetherDoNotBothEnd`), so a share
  that was begun and left stands in no repair's way. The worker asks the
  same before it rebuilds anything (`checkDescriptor` in
  `internal/repair`), and the hub plans within it (`planSome` in
  `internal/collector`). What a server holds under another encoding is
  read, checked and deleted as before
  (`TestAServerHoldsWhatItStoresToTheNetwork`). A new way to store a
  share goes through it.
- **What a hub takes an object to be is the servers' word by a
  majority, never one row's.** `read` in `internal/collector`
  (`placement.go`) is the one place: the descriptor most of the servers
  that hold the object report, and under it the k and the n most of them
  say, a vote a server and none for one whose own rows say two pairs. A
  row that says another pair, or a share number the pair has no room
  for, is left out and counted as a conflict, and without a majority
  the object is not counted as placed
  (`TestTheServersSayAnObjectsEncoding`). The size of a share is the
  middle one of each server's largest. `computeReference` in the tests
  is the same rule written the long way: a change to one is a change to
  both. An object whose tasks failed waits longer each time and is
  planned after the others (`retryWait`, `planSome`), and none of this
  is a new field on the page.
- **A retention lock only lengthens.** Where a manifest sets
  `network.retention_lock`, every wait a storage server keeps data for is
  the lock's days when those are more, and a weaker lock waits the days of
  the one in force on the server's own clock. All of it is in
  `internal/store` (`lock.go`); a new way to drop data goes through it.
  `--trial-day` stays refused on the built-in network. What a storage
  server states of its lock (`retention` in `internal/statement`) is the
  store's own word (`Store.Lock`), never what the manifest asks, and it
  says the day the store counts by: the days of a device started with
  `--trial-day` are not days, and a report counts none of them
  (`TestTheRetentionInAReport`).
- **A member's report says whose it is under the hub's signature, and
  has nothing of another member.** Version 2 of the report's record
  (`internal/report`) is one member's and names it; version 1 is a whole
  network's and has no such field. `own` holds every row of a member's
  record to that member and its statements to the kinds on `memberKinds`,
  backup runs and restore tests: a scrub, an inventory and a retention
  are what a storage device says of what it holds for every member, so
  none of them is in it, whoever's the device is. `Verify` holds each statement's certificate to the
  member. A new kind of statement is not a member's until that list says
  so, and a new meaning of the record is a new version
  (`TestMembersRecordsThatAreNone`, `TestKnownAnswerOfAMembersReport`).
- **Signed records are deterministic CBOR under one domain per kind**;
  known-answer tests pin the encodings. A change to one is a format change.
  A field is read under its own name, letter for letter, so a record has
  one form that reads (`TestAFieldIsReadUnderItsOwnNameOnly`).
- **A network's name is one a manifest can carry, wherever a descriptor
  is read** (`manifest.ValidName`, held in `Descriptor.check` in
  `internal/membership`). A descriptor comes from a link, an invite or a
  pairing, none of them signed, and its name goes into a path, a command
  line and the file of a service. The file of a service takes no control
  character in a path or an argument (`Spec.check` in `internal/service`),
  and the descriptor a pairing offer brings is for the network paired for
  (`joinFromOffer`).

## Release flow, RedundaNet 3

1. Run the gate (`go test -race ./...`); the maintainer commits and pushes;
   CI must be green.
2. Maintainer tags `agent/vX.Y.Z` (or `-alpha.N`, `-beta.N`, `-rc.N`); the
   `agent release` workflow builds every target, opens a draft release with
   `sha256sums.txt` and the index fragment (plain version stable,
   pre-release early). It does not touch the index: the pull request
   `release/index-X.Y.Z` is opened by `scripts/sign.sh` in step 3, signed.
   Windows signing and macOS notarization run only once their
   secrets exist; until then the binaries ship unsigned and the index is
   the verification. A second run for a tag stops at its first step.
3. Maintainer runs `scripts/sign.sh release X.Y.Z` on the laptop with the
   release key: it rechecks, builds the tag again with the tag's
   `scripts/build-agent.sh` and refuses unless every binary on the release
   equals the one built there, rebuilds the revision on main with
   `redundanet release add`, signs, merges and undrafts. Manifest pull
   requests the same way with `scripts/sign.sh manifest PR`. The keys never
   go into CI or a server. See `releases/README.md`.
4. Nodes and laptops update themselves within an hour: probation up to two
   minutes, `redundanet.old` kept, automatic rollback. The hub updates
   itself the same way with probation on the same ports
   (`agent/deploy/hub/README.md`); a candidate that ran out of time is
   tried again after a backoff (agent 6 h then 24 h, hub 24 h twice), one
   that exited or failed three times waits for `redundanet update retry
   VERSION`. A withdrawn release is
   `withdrawn: true` in the index, revision raised, signed again.
5. Every user-facing change updates the docs under `docs/` in the same
   change. Docs describe what the code DOES.

## RedundaNet 2 (ended 13 November 2026)

The Python CLI (package `redundanet` on PyPI, 2.7.40 the last), Docker
Compose, Tinc mesh VPN, GPG keys as node identities, Tahoe-LAFS 2-of-4 and
its two hubs. The hubs are shut down and removed; `src/`, `tests/`,
`docker/`, `docs/legacy/`, `fly.toml` and the workflows that built and
published it are gone from the tree and live in the history at the tag
`v2.7.40`. Do not bring any of it back. What is left, on purpose:

- **The parser's tolerance for the v2 keys** (`nodes`, `introducer_furl`,
  the v2 keys under `network`, and `legacy_pgp` on a member). Revision 10
  removed them from the manifest; the parser still sets them aside so
  that an older revision reads. Do not put them back in the file.
- **`redundanet migrate-node`** (`agent/internal/migrate`), for members
  whose nodes still run the old containers: the hard rule above stays.
- **The name `redundanet3`** on storage nodes, because a node that ran
  RedundaNet 2 has the Python `redundanet` on PATH.

The Raspberry Pi image is built by `build-rpi-image.yml` after a stable
agent release. Images are 64-bit only.

The container image (`agent/deploy/image`: the released binary and a
certificate file on an empty base, started as `redundanet pod`) is built
by `agent-image.yml` when a stable release is published, which is after
its index is signed: it takes only archives the signed index lists with
the hash they have, and builds nothing from source. The release key signs
no image, and a tag is a name a registry can point at another image: the
workflow says each image's digest in its run's summary, the chart takes
`image.digest`, and the docs say how to hold the binary in an image to
the signed index and what a pod that pulls by tag trusts. It is for a pod, where
the agent runs beside a program that stores to S3; laptops and storage
nodes stay host services.

The Helm chart `agent/deploy/chart/redundanet-backup` puts that image in
a pod with restic and `kubectl`, to back up one namespace
(`docs/kubernetes.md`, which says what was tried on a cluster and gives
the way back as it was run: a change to the chart is tried on a cluster
before the page says it works). `agent/deploy/chart/check.sh` is what CI
checks of it without a cluster (the workflow `chart`). The pod sets no
`fsGroup`, which would change the group of the files it backs up; the
service account's token is in the `kubectl` container alone and reads
only; the agent and `kubectl` are sidecar containers so that restic is
stopped before them. With `identity.seatSecret` the pod runs on a seat in
the phrase's place: it has no claim, the seat's Secret is mounted in the
agent's container alone, and the Secret its identity came from, the
phrase's or the seat's, is left out of the backup (`files/own.jq`). With
`identity.issuer` the release runs an issuer and the pod asks it for its
seat: the pod mounts no Secret of the member, and the issuer's Secret and
objects are left out of the backup the same way.

`agent/deploy/velero` puts the agent beside Velero's server and in the
pods Velero makes as it goes, for the files of volumes and for its upkeep
(`docs/kubernetes.md`, "With Velero", tried the same way). `seat.yaml`
runs the server on a seat that a device outside the cluster lent;
`device.yaml` and `sidecar.yaml` make the server's pod a device of the
member that keeps the bucket. `policy.yaml` has the cluster add the agent
to the pods Velero makes, and `seats.yaml` with `seats.sh` is the one
that hands each of them a seat of a pool. The agent runs there as the
user of Velero's image, because the S3 key file is for its owner alone,
and Velero is given no Secret with the key pair.
`agent/deploy/velero/check.sh` runs `seats.sh` against a made-up cluster
(the workflow `chart`).

`agent/deploy/pods` has the cluster add the agent to any pod that carries
the label `redundanet.com/bucket`, in the namespaces labelled
`redundanet.com/seats=on` (`docs/kubernetes.md`, "Any pod with a label",
tried the same way). The agent runs there as the pod's own user and is
given none, the pod is handed a seat by Velero's `seats.yaml` and
`seats.sh` in its own namespace, and a pod that asks and cannot be given
the agent is refused, not started without it. `agent/deploy/pods/check.sh`
holds the file to its lines (the workflow `chart`).

`agent/deploy/issuer` is the other way to give those pods their seats:
an issuer in the cluster that each pod asks (RFC 0007;
`docs/kubernetes.md`, "An issuer in the cluster" and "Velero with an
issuer", tried the same way). `issuer.yaml` is the issuer, `pods.yaml`
and `velero.yaml` are in the place of the two policies above, and
`velero-server.yaml` in the place of `seat.yaml`; the chart runs an
issuer of its own with `identity.issuer`. A namespace is set up one way
or the other (`redundanet.com/seats=on` or `=issuer`), the files of the
pool stay as they are, and the policy that refuses a labelled pod is one
policy in both folders. `agent/deploy/issuer/check.sh` holds the files
to their lines (the workflow `chart`).

- **In a cluster the issuer's file is in one Secret, which the issuer's
  pods mount and no other pod does.** A pod that asks mounts no seat,
  no phrase and no Secret of the member: it is given a token of its own
  that the cluster makes for the issuer's audience
  (`redundanet-issuer:KEY`, the same words in `Audience` in
  `internal/issuer` and in the files) and for ten minutes, in the
  agent's container alone. The issuer's public key comes from a
  ConfigMap of the pod's namespace; without it the policies change
  nothing and refuse the pods they would have changed, and never every
  pod of the namespace (`parameterNotFoundAction: Allow` beside a
  policy that refuses: `Deny` there kept the issuer's own pods from
  starting). The issuer's account has one rule, `get` on `pods`, in a
  Role and never a ClusterRole. The network policy of its port lets in
  the labelled pods of its own namespace; the issuer does not go by
  it. Its pods are the one place a `fsGroup` is set, for the issuer's
  file: they back up nothing, and the chart's backup pod still has
  none. `check.sh` in the issuer's folder and in the chart's holds all
  of this.

- **The one that hands seats over gives a seat to one living pod.** It
  hands out nothing until every pod that was there before it has said
  which device it is, has ended or is gone, and only one of it runs
  (`replicas: 1`, `Recreate`). A pod whose agent ran and is not running
  cannot be asked, whatever the cluster counts of its restarts: only an
  agent that never started took no seat. A seat's text goes from the
  pool's Secret to the input of `identity take` in the pod: it is in no
  argument, in no line the script prints and in no file but the one in
  the pod's memory. Its account reads the pool's Secret, reads the pods
  of its namespace, runs a command in them and deletes one, and nothing
  else.
  The pod it deletes is one that will not start again and that the
  cluster does not call ended (`dead` in `seats.sh`): its restart
  policy is `Never`, the agent's container has ended and it has no
  sandbox, for a minute. It deletes that pod by its uid, never another
  of its name, and no pod that the cluster starts again, that has a
  sandbox or that is being deleted (`agent/deploy/velero/check.sh`). It
  never counts a pod as ended that the cluster does not: a pod is asked,
  has ended, is gone, or is deleted and then gone.
- **No folder of a device is in a backup.** Every pod these files and
  the chart make or change, and every claim of a device's volume, carries
  `velero.io/exclude-from-backup` (`check.sh` in both folders holds them
  to it): without it Velero took the S3 key file of its own pod. The one
  exception is a program's own pod that the policy of `agent/deploy/pods`
  changes, whose own volumes are what a backup is for: that policy names
  the device's three volumes to Velero on the pod instead
  (`backup.velero.io/backup-volumes-excludes`), keeps a note of that kind
  the pod already had, and never gives the pod the label
  (`agent/deploy/pods/check.sh`). `pods.yaml` of `agent/deploy/issuer`
  is the same exception, with the volume of the pod's token named too.
  The issuer's own pods carry the label. A Secret
  with a seat, an issuer's file or the phrase is labelled the same by
  the person who makes it, as the page says.

## Conventions

- Go 1.27 or later, no cgo. CI runs `gofmt -l`, `go vet`, `go test -race`
  and `go build` on Linux, macOS and Windows; all four must be clean. Tests
  sit beside the code; the jobs are tested on the engine fake in
  `internal/engine`, which has the same contract as the native engine.
- Python 3.11+ and ruff (rules in `pyproject.toml`, line length 100) for
  the scripts in `.github/scripts`, the only Python left. Their packages
  come from `poetry.lock`, with hashes.
- The human maintainer does all commits, tags, and pushes.
- Workflows name every action by commit, with the version in a comment
  (Dependabot moves both). `process-join-request.yml` runs for any
  stranger's issue: the jobs that run scripts or packages hold a read-only
  token, the job that opens the pull request takes only the manifest from
  them, and the job that reports the `validate` check runs nothing but
  `actions/github-script`. Keep that split.
- `scripts/sign.sh` approves a pull request only when somebody else
  opened it, only at the commit that run pushed, and only when it changes
  no file but the ones that run signed (`approve`): the index and its
  signature, or the manifest, its signature and the pair kept under the
  revision's number. That list is never widened. A pull request that
  changes anything else is read and approved by a person.
- Docs describe what the code DOES, not what it should do. When behavior and
  docs disagree, fixing the drift is part of the change.
- The agent's page (`agent/internal/api`) is in the website's ten languages: a text added to `locales/en.json` is added to the nine others in the same change (`TestDictionaries` fails otherwise), and the page takes no inline style or script (its content policy forbids them).
- No em dashes in user-facing prose (maintainer preference).
- Commands meant for a storage node are written `sudo redundanet3`, the
  copy root owns at `/usr/local/bin/redundanet3`; on a laptop, bare
  `redundanet`. Root never runs `/var/lib/redundanet3/bin/redundanet`: the
  service user owns that file so the updater can replace it. The name ends
  in 3 because a RedundaNet 2 node has the Python `redundanet` on PATH.

## AI assistance policy

Substantial parts of this codebase are written with AI assistance. Every
change is human-reviewed, CI-gated, and proven on the live network before
release. Accountability stays with the human maintainer. AI-assisted
contributions are welcome under the same rule: the submitter reviews, tests,
and owns what they submit.
