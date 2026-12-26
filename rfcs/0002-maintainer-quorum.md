# RFC 0002: A quorum of maintainers

Two of three people sign the member list and the releases, so that no single
person controls the network.

- Status: Accepted. The program's part is built and released, the people's part is not started. Step 2 (every device counts a quorum of operators) is released in 3.0.62, and what was found after it (a device asks for the revisions in between) in 3.0.63. The first half of step 4 (a build counts the signatures of several release keys) is released in 3.0.63 too, with one key and a quorum of one in the source. Steps 1, 3 and 5 and the second half of step 4 are the people and their keys, and are not started: the live network has one operator key and one release key, held by one person
- Version: 2
- Date: 2026-12-13; brought up to the released agent 3.0.92 on 2026-12-26
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RedundaNet has one maintainer. That person holds the operator key, which
signs the member list, and the release key, which signs what every device
installs. RFC 0001 lists it among its risks as certain ("One maintainer: bus
factor") and leaves the answer for later: "one operator key at first, a
threshold later".

This RFC is the threshold. A network names several operators and how many of
them must sign a revision of the manifest: its quorum. Every device counts
the signatures. The same rule then goes on the release index. With two of
three, no single person can admit a member, remove one, ship a binary, or
stop the network by leaving with a key, and a stolen key is replaced by the
other two with an ordinary revision.

The cryptography stays what it is: Ed25519 signatures, each made with one
person's own key and checked with the standard library. What changes is how
many a device asks for.

A network that does not ask for a quorum is unchanged, down to the bytes of
its signature file.

## What one person holds today

On the live network, with the released agent 3.0.92. The program can count
more than one signature on both files; the live network asks for one.

| What | Who checks it | Today |
| --- | --- | --- |
| The operator key | Every device, before it applies a manifest (`internal/manifest`, `internal/membership`) | A device counts the signatures of `manifest.sig` against the operators and the quorum of the manifest it has in force. The live network lists one operator and sets no quorum, so its file holds one signature. |
| The release key | Every device, before it installs (`internal/release`, `internal/update`) | A build counts the signatures of `index.sig` against the release keys and the number in its own source (`internal/version`), or the keys their rotation chain ends at: one key and one today. |
| The repository | GitHub | One person's account. It serves the manifest, the index and the release archives, and decides what is merged. |
| The site | redundanet.com | Serves the one-line installers. A first install checks its archive against the index as served, not against the index's signature. |
| The hub | `hub-hetzner` | One person's rented server. It holds no key but its own: it can admit nobody and delete nothing. |

Three facts about operator keys shape the design.

- A device takes its operator keys from the descriptor it joined with (the
  one built into the binary, on the live network) and from then on from the
  manifests those keys signed: a manifest names the operators of the next
  one.
- Several operators can be listed, and unless the manifest sets
  `operator_quorum` any one of them signs. So a second operator without a
  quorum is a second key that can sign alone: more people, and less safety.
- Where one signature is enough, a stolen key cannot be removed through the
  manifest, because the thief's revisions continue the chain as well as the
  owner's. The way out is a new
  descriptor from outside the chain, carried by a release
  (`docs/operators.md`, "Changing the operator keys").

## The quorum on the manifest

One key in the manifest:

```yaml
network:
  operator_quorum: 2
operators:
  - name: adefilippo83
    key: <operator public key>
  - name: <second operator>
    key: <operator public key>
  - name: <third operator>
    key: <operator public key>
```

`operator_quorum` is how many of the listed operators must sign the next
revision. Without the key it is 1, which is today's rule.

### The rule

A device applies a revision only when `manifest.sig` carries valid
signatures by at least as many different operators as the quorum asks.
Both the operators and the quorum are those of **the manifest the device has
in force**, never those of the file it is checking: a revision cannot lower
the bar for itself.

- A device with no manifest yet takes both from the descriptor it joined
  with, which gains the quorum beside the keys. So does a device whose keys
  a new descriptor replaced. A descriptor without a quorum reads as it does
  today.
- What the quorum signs can change everything a manifest holds, the
  operators and the quorum included. A new operator's signature counts from
  the revision after the one that lists them.
- A signature by a key the device does not trust is not counted. A
  signature by a key it trusts that does not verify, or the same key twice,
  makes the device refuse the whole file: a damaged file is not half
  believed.
- `redundanet validate` refuses a quorum below 1 or above the number of
  operators, which nobody could ever meet. It warns when the quorum equals
  that number, because then one lost key stops every change.

### The signature file

The record that is signed does not change: `{network, revision, issued_at,
sha256}` under the domain `manifest`. Every operator signs the same bytes,
so no signed record changes its encoding and the known-answer tests stay as
they are.

`manifest.sig` gains one key:

```yaml
network: redundanet
revision: 20
issued_at: 2027-01-10T09:00:00Z
sha256: <of manifest.yaml>
operator: <key of the first signer>
signature: <base64>
cosignatures:
  - operator: <key of another signer>
    signature: <base64>
```

The first signature stays where it is today and the others follow under
`cosignatures`. A file with one signature is byte for byte today's file.
The first signer sets `issued_at`, and the age of a manifest counts from it.

### Signing, for the people

Each operator signs on their own machine, when they can, in any order.
Nothing is exchanged between them but the pull request.

- `redundanet manifest sign` makes the first signature, as today.
- `redundanet manifest cosign --key operator.key` adds one. It parses and
  validates the manifest it has on disk and computes the hash there. It
  refuses unless network, revision and hash equal what the file says, every
  signature already in the file verifies, this key has not signed yet, and
  `issued_at` is not ahead of its clock.
- `redundanet manifest verify --base FILE` counts against the operators and
  the quorum of FILE, the manifest in force. It prints who signed, by name,
  and how many signatures are missing.
- `scripts/sign.sh manifest PR` is the same command for every operator. It
  builds the tool from main, shows the difference against main, validates
  and asks. Then it makes the first signature or adds one, and pushes to the
  pull request's branch. It merges only when the quorum is there; before
  that it says how many are missing.
- The `validate` check on a pull request verifies the signatures against
  the manifest on main. Today it verifies against a key kept in a
  repository variable or, without one, against the operators the manifest
  lists itself. Main takes a manifest only with its quorum.
- `redundanet network status` shows the quorum in force and who signed the
  revision in force.

The review stays in Git, as RFC 0001 has it: a pull request proposes and
records, and a signature is an operator's statement that this is the
revision devices should run. What is new is that the statement is made more
than once, each time by a person who read the difference on their own
machine.

### Where the check lives

One function, `Signature.Verify` in `internal/manifest`, takes the keys and
the quorum. Everything that checks a manifest calls it: a device
(`internal/membership`), `manifest verify`, a hub or an agent run from a
manifest file, and the check of a hub's report, which follows the chain of
revisions and takes each quorum from the revision before. A device keeps the
quorum beside the keys it pinned.

### Rollout

For the live network this is step 3, which is not started: point 1 is done,
the rest waits for the people.

An agent refuses a manifest with a key it does not know and stays on the
revision it had. So the order is the one every new key has had.

1. The release that knows the quorum. Nothing changes on any network. Done:
   3.0.62.
2. Every device of the network runs it. The status page shows the versions.
3. One revision that lists the new operators, sets `operator_quorum`,
   raises `min_version` to that release, and carries the new descriptor in
   `agent/internal/version` in the same change, as a change of operators
   does today. It is signed by the key in force, which is the old rule,
   and by enough of the new operators to make the quorum it sets (see
   "Found after 3.0.62").
4. The next release brings that descriptor to new installs. Until it is
   out, a device installed from an older release knows one key, so that key
   is among the signers of every revision.

From the revision of point 3 on, every revision takes the quorum.

### What it buys

- **A stolen key signs nothing alone.** The other operators replace it with
  an ordinary revision. No release and no descriptor sent out of band: this
  is the recovery that RFC 0001 says a single key does not have.
- **A lost key, or a person who leaves,** is the same revision.
- **No single person admits, removes or blocks,** and each revision names
  the people who signed it.

## The quorum on the release index

Whoever signs the release index decides what every device runs within the
hour, and the rule above is part of that code. So the manifest's quorum is
half of the claim and this is the other half. Its code is built and released
in 3.0.63, with one key and a quorum of one in the source ("The quorum on the
release index, the code as built", below); the signers and their keys are
not started. These are its rules.

- **The keys and the quorum are in source,** in `agent/internal/version`: a
  list of keys and a number, `ReleaseKeys` and `ReleaseQuorum`. No
  variable, secret or workflow input sets them.
- **`index.sig` has `cosignatures`,** as `manifest.sig` does. The signed
  record did not change.
- **A binary installs only from an index that the quorum of its own
  built-in keys signed.**
- **Each signer rebuilds.** `scripts/sign.sh release X.Y.Z` already builds
  the tag from source with the tag's own build script, and refuses unless
  every binary on the release equals the one built there. Each signer runs
  it on their own machine and adds a signature to the index's pull request.
  The last one merges and publishes. A signature then says "I built this
  source and got these bytes", from as many machines as the quorum.
- **The set of keys changes with a release.** A release whose source lists
  the new keys, signed by the quorum of the old ones, hands over. One key at
  a time, so that a device that slept through the change still finds a
  quorum of the keys it knows.
- **Release keys and operator keys stay separate,** also where the same
  people hold both.
- **A binary from before trusts one key, and nothing but its own update
  changes that.** While the maintainer's present release key is the first
  signature, such a binary updates by itself, and for that binary the one
  key still decides. An index without that signature is good for every
  binary from the quorum release on; an older binary is then installed again
  with the installer.

A release signature does not say that the source is good. That is review,
which is why step 5 asks that main take a change only with the review of
someone other than its author.

## Accounts

A key is not the only thing one person can leave with.

| What | Today | With this RFC |
| --- | --- | --- |
| The repository | The maintainer's own account | An organization with at least two owners. The addresses of the manifest and of the index are in the descriptor and in `internal/version`, so a release carries the move. |
| Merging to main | The owner decides | A review by another maintainer is required, also for the owner. |
| The site and the domain | The maintainer's | A second person can renew the domain and publish the site. `COMMUNITY.md` says who. |
| The hub | The maintainer's rented server | Not changed here. A hub can admit nobody and delete nothing; with it down there are no new connections and no repair scheduling. A second hub run by another person is question 7. |

## The people and the rules

`COMMUNITY.md` says today that the network has one operator, and that a
manifest can ask for several operators' signatures, which the live network
does not set. Before a key is made, it says:

- who the operators are;
- what an operator checks before signing: the difference against main, on
  their own machine, and for a new member the ten-group code against the
  join request;
- how soon an operator answers a revision that waits, and after how long a
  silence the others replace them;
- that an operator is added or removed by a revision under the quorum;
- that a key is kept offline, never on a server and never in CI, as today;
- that the removal of a member against their will is decided by the quorum,
  in public on a pull request. That item is "to confirm" there today.

None of this is written yet: it is step 1.

## Limits, said plainly

- **Two who agree can do what one can today.** It is a quorum of people who
  trust each other, which is what this network is made of. It protects
  against one stolen key, one mistake and one absence, not against the
  operators together.
- **Nothing is signed while fewer than the quorum can be reached.** No new
  member, no removal, no change. A manifest is also signed again before
  `signature_max_age_days` (90) have run, and that takes the quorum too;
  past them, devices keep working and admit no device they have not seen.
  A member's own acts need no operator: a lost device is revoked by its
  member, as now.
- **Keys lost below the quorum** leave the path that exists today: a new
  descriptor in a release.
- **A device on an agent from before** stays on the revision it had and
  under the old rule until it has updated, which a device that is switched
  on does within the hour.
- **Until the release index has its quorum, one person still decides what
  devices run.** Nothing we write says "no single person" before step 4 is
  done.
- **A first install trusts the repository and the site.** The installer
  checks the archive against the index as served; the installed binary
  checks the signatures from then on.
- **A signature given without reading is one person's decision with more
  steps.** The tools show the difference; reading it is the operator's
  part.

## Alternatives considered

**A threshold signature (FROST, RFC 9591).** The operators would hold shares
of one key and produce one ordinary Ed25519 signature. Its strength is real:
the quorum is in the key, so no device counts anything, nothing that
verifies changes, and a device that has not updated asks for the quorum
too. It was not chosen for what it asks of the people who sign:

- the key must be made jointly by all of them, in a procedure the standard
  does not cover, or by one person who then saw the whole key;
- signing takes two rounds among signers fixed in advance, with a secret
  number that reveals a share if it is ever used twice;
- a share lives in software: the common hardware tokens cannot hold one;
- the signature does not say who signed;
- one stolen share cannot be revoked by itself;
- it needs a cryptographic library that Go's standard library does not
  have, to be chosen and checked.

Here the counting is a few lines that tests pin, and devices update within
the hour, so what FROST saves is small and what it costs falls on a few
volunteers for years. The door stays open: a group key is an ordinary
operator key, and a network could list one with a quorum of 1.

**Required reviews on GitHub alone.** They bind the repository, not the
devices, and the account's owner can set them aside.

**One key split into parts** (Shamir). The whole key exists each time it
signs, in the hands of whoever put it together.

## The steps, in order

Each ends with something that runs. Where they stand on 26 December 2026:
step 2 and the code of step 4 are built and released; steps 1, 3 and 5 and
the signers of step 4 are not started.

1. **The people and the rules.** Not started. Two more operators, and
   `COMMUNITY.md` filled in as above. Exit: it is merged and names three
   people.
2. **The agent.** Built, released in 3.0.62 and 3.0.63 ("Step 2 as built"
   and the sections after it). The key, the rule, `cosignatures`, the quorum in the
   descriptor, `manifest cosign`, `verify --base`, `sign.sh` and the
   `validate` check, the docs, and one more hard rule in `CLAUDE.md`: the
   quorum a device applies is the one of the manifest in force. Exit: on a
   network made for the trial, with real processes, a revision with one
   signature of two is refused by every device and `network status` says
   why; with two it is applied; two operators replace the third; a new
   device joins from a descriptor with a quorum; a device on the release
   before stays on its revision and takes the new one after its update.
3. **The live network.** Not started. The rollout above. Exit: a revision
   of the live manifest signed by two people, applied by every device.
4. **The release index.** The code is built and released in 3.0.63; the
   signers are not started. Exit: a release whose index two people signed,
   each after building it, installed by every device.
5. **Accounts.** Not started. The organization, the required review, the second person
   for the site and the domain. Exit: `COMMUNITY.md` lists who holds what,
   and each of them has done their part once.

## Step 2 as built

In the agent, on the branch `agent/operator-quorum`, 14 December 2026, and
released in 3.0.62 that day. It
follows "The quorum on the manifest" above. What building it settled beyond
the draft:

- **A manifest's quorum is never applied to the manifest itself,** also
  where nothing else is at hand. `manifest verify` without `--base` or
  `--trust`, and a hub or agent run from a manifest file, ask for one of
  the operators the file lists, which proves it consistent and no more.
  A report's first revision is made good by one operator the reader
  trusts, and each later one by the quorum of the revision before it.
- **`manifest verify` ends with status 3** for signatures that are good and
  too few, and 1 for any other failure. `scripts/sign.sh` tells the two
  apart by it: on 3 it pushes and says who has not signed, and it merges
  only on 0.
- **`--trust` takes `--quorum`,** for whoever checks against keys given by
  hand.
- **`manifest sign` does not write over other operators' signatures** of
  the same manifest. `sign` and `cosign` take `--base` and refuse a key
  the manifest in force does not list, whose signature would not count.
  An operator who has signed already adds nothing and gets no error, so
  the script can be run again after a push that failed.
- **A cosigner's clock** may be five minutes behind the first signer's.
- **The key's shape is strict.** `operator_quorum` with nothing under it,
  in words, with a fraction or below 1 is an error for the whole manifest,
  never "one".
- **A quorum of one is written nowhere.** The descriptor, `operators.yaml`
  and the anchor leave it out, so each file of a network without a quorum
  is byte for byte what it was. A test holds the signature file and the
  signed record to values made by the agent before this change.
- **A device from before, or one that slept, is under the rule it has.**
  It takes the newest revision when a key it knows is among the signers,
  and waits for a newer descriptor when none is. The docs say so.
- **The `validate` check** counts a changed manifest against the one of
  the commit before, which on a pull request is the base. A manifest
  changed without a higher revision now fails it.
- **Two operators at the same moment:** the later push is refused, the
  script takes its own commit back and says to run it again.

Tried, beyond the tests: the new binary and the one from main on a
made-up network served on one machine, through every point of the step's
exit; the `validate` job's own script through a sequence of commits; and
`scripts/sign.sh manifest` for one operator and for two, against a bare
repository with a stand-in for `gh`. Each rule was taken out in turn, 52
in all, and a test failed every time.

Not done on that day: the trial on a network with running agents and a hub,
which is what the step's exit asks, and the script against GitHub itself.
Not changed: the informational signature step of the join workflow, which
still checks against one key.

Since then: a trial network with a quorum of two of three operators has run
with released agents (3.0.62, then 3.0.63) and a hub. Its revisions were
signed with two operators' keys and applied by every device, and a device
that was away followed through the revisions in between ("The revisions in
between, as built"). The keys were made for the trial and held by one
person, and the step's exit was not gone through point by point there.
`scripts/sign.sh` has run against GitHub since, for releases and for
revisions of the live manifest, each with one signer.

## Found after 3.0.62

Found on 14 December 2026, the day 3.0.62 was released, while the same rule
was built into another program that serves manifests and was run against
the released agent. No network had set the key. What a device does is
right and did not change; the tools and the documentation were short of it.

**A device that joins now counts differently from one that follows.** It
has no manifest in force. It has a descriptor, made from the newest
revision, with that revision's operators and quorum, and it counts against
those. The revision that sets a quorum was to be signed "under the old
rule by the key in force": one signature. A device that follows takes it.
A device that joins at that moment asks two and refuses it, until the next
revision. The same has always been so for a network handed to another key
in one step, signed by the key that leaves.

So a revision is counted twice before it is published: against the
manifest in force, and against its own operators and quorum. The second
is `Signature.Joins`. `manifest verify --base` makes both counts and ends
with status 3 when either is short, so the signing script goes on
collecting and the `validate` check stays red. `manifest verify` without
`--base` or `--trust`, and a hub or agent run from a manifest file, make
the second count; before, they asked for one of the file's own operators,
whatever quorum it set. `sign` and `cosign` with `--base` take a key that
the revision lists and the manifest in force does not: an operator a
revision adds signs it for the second count. The order is free: when no
operator in force has signed yet, that is none of the signatures asked
for, not a failure.

**A device that was away while the operators changed.** An agent asks for
the newest revision only, and counts it against the operators it knew.
When too few of those signed it, the device keeps the revision it has. It
follows again with a revision that enough of them signed, or with a newer
descriptor. This is so for any change of operators, with or without a
quorum; a quorum makes such changes ordinary. The documentation now says
it, and says to have operators from before a change sign for a while.
The lasting answer is an agent that asks for the revisions in between
when the newest one does not count. That needs every revision served by
its number, which the repository did not do. It is built: see below.

## The revisions in between, as built

Tried on a trial network on 15 December 2026, before this was built:
two revisions published three seconds apart, the first changing the
operators, left both devices that were running on the revision before
them. So it is not only a device that was switched off.
A device fetches every five minutes, and only the newest revision.

**The repository keeps every signed revision under its number**, beside
the one that is served: `manifests/revisions/NUMBER/manifest.yaml` and
`manifest.sig`. `scripts/sign.sh manifest` writes the two files with
every signature, in the commit that carries it. The `validate` check
asks that the ones under the number of the revision that is served are
that pair, and that nothing kept of an earlier revision changed or went.
They are kept from revision 18 on. The agent asks whichever address gave
it the list, the repository or a hub that serves the list, under the
same paths.

**An agent asks for them when the newest revision is short of
operators**: it is the file that was signed, and none or too few of the
operators the device knows signed it (`between` in
`internal/membership`). It asks the address the list came from for each
number after the revision it has and before the newest, and applies each
through the one place a fetched list is applied: on the signatures of
the operators in force at that moment, a higher revision only, for this
network. What is under a number must be the revision of that number.
Then the newest is counted again.

- **Nothing is taken on other terms than a fetched list is.** An address
  that makes revisions up gets as far as one that makes the newest up.
  The device arrives where it would be had it fetched each revision when
  it was the newest, and no further.
- **Bounds.** At most 64 revisions in one fetch; the device goes on at
  the next. A number no revision has is passed over. Eight numbers in a
  row that an address lacks end the asking, and the same question is not
  put to that address again for an hour.
- **Who does not ask.** A device that has no list yet has a descriptor
  and no revision to count from. Walking from the first revision would
  let an address replay an old list whose operators the descriptor still
  names, and with it a key that was taken off since. Such a device needs
  the new descriptor, as before. Nor does a device whose operator keys a
  new descriptor replaced.
- **Each revision taken on the way is kept**, as a fetched one is, so a
  device that stops half way starts again from where it got to.

Tried with the built agent on the same network: a device that was off
while an operator was replaced and the next revision was signed by a
pair it knew one of took both revisions within a second of its start,
where the released 3.0.62 had stayed on its revision that morning. With
two revisions three seconds apart, the device on this build followed at
its next fetch and the two on 3.0.62 did not.

Not done: a device that joins with an older descriptor, above. And an
agent before this change is as it was, so the advice to have operators
from before a change sign for a while stands until every device has it.

## The quorum on the release index, the code as built

The first half of step 4: what a build does, released in 3.0.63 on 16
December 2026. Nothing is switched on. The
source lists the one release key and a quorum of one, and with those every
file and every check is what it was.

- **The keys and the number** are `ReleaseKeys` and `ReleaseQuorum` in
  `agent/internal/version`. A test pins them to the repository's own
  index: a change to either that the index's signatures do not meet fails.
- **`index.sig` has `cosignatures`.** The signed record did not change, and
  a file with one signature is byte for byte what it was, which a test
  holds against the file in the repository. A build from before reads the
  first signature and passes the rest over.
- **The count is in one place,** `Signature.VerifyTrust` in
  `internal/release`. A signature by a key the build does not carry is not
  counted; one by a key it carries that does not verify, or the same key
  twice, refuses the whole file.
- **Rotation records are one key's.** A build with one key follows them as
  before. A build with several does not look at them: its keys change with
  a release.
- **The commands** are `release cosign` and `release verify`, the second
  with status 3 for an index that is good and short. `release sign`
  refuses to write over other keys' signatures of the same index.
- **`scripts/sign.sh release`** is the same command for every signer: each
  builds the tag again, the first signs, the others add theirs, and the
  one that completes the number merges and publishes.
- **The `validate` check** runs `release verify` with the source's keys,
  so main takes an index only with the signatures the source asks for.

Tried with real processes on a repository made for it, with a stand-in
for GitHub: the flow of today with one key, a source that asks two of
three, main moving between the two signers, and two signers at once.

Not done, and what the second half is: the people and their keys, the
release whose source lists them, and a device that installs from an index
two people signed. Until then one person decides what devices run, and
nothing we write says otherwise.

## What this changes in RFC 0001

Version 5 of RFC 0001 carries what is built of this: F5 and its membership
section say that a quorum of operators is built and set on no live manifest,
and its settled questions name `operator_quorum`. What still waits there for
the steps that are not started:

- The threat table's row "A stolen operator key" changes when step 3 is
  done: on the live network such a key then signs nothing alone and is
  replaced by a revision. The row for the release pipeline changes with the
  signers of step 4.
- "The rules that rest on trust" asks who holds the operator key and how a
  second operator is added. Step 1 answers both.

## Questions for the maintainer

| | Question | What this document assumes | Where it stands |
| --- | --- | --- | --- |
| 1 | Plain signatures that devices count, or one threshold signature (FROST)? | Plain signatures, for the reasons under "Alternatives considered". | Built so, in 3.0.62. |
| 2 | How many? | Two of three. It survives one lost key and one stolen key, and grows by a revision. | The program takes any number from one to the number of operators, and warns when it is all of them. The live network's number is set in step 3. |
| 3 | Who are the other two? | Not named here. Members of the network, chosen by the maintainer. | Open. |
| 4 | Does the maintainer's key stay one of the three? | Yes. | Decided with step 1. |
| 5 | Should any act take fewer signatures, such as an urgent removal? | No. One rule for every revision; a member's own revocation of a device needs no operator already. | Built so: one rule for every revision. |
| 6 | Are the release signers the same people as the operators? | They may be, with separate keys. | Decided with step 4's signers. |
| 7 | A second hub, run by another person? | Not in this RFC. | A manifest can list several hubs, and an agent keeps a channel to each. The live network has one. |
| 8 | Does the repository move to an organization, and when? | Yes, in step 5, with a release that carries the new addresses. | Open, step 5. |
