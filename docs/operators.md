# Operating the network

This page is for the operator of a RedundaNet 3 network: the person who holds the operator key and signs the manifest. On the live network that is the maintainer, Alessandro De Filippo ([@adefilippo83](https://github.com/adefilippo83)). How the network is governed is in [../COMMUNITY.md](../COMMUNITY.md); the keys and rules themselves are in [configuration.md](configuration.md).

## The operator key

```bash
redundanet operator init --key operator.key
```

Makes the offline operator key and prints the public half for the manifest's `operators` list. The key never goes on a server or into CI. The operators list changes only through a manifest the current keys signed: one of them, or as many as the network asks for (see "More than one operator: the quorum").

## Editing the manifest

Every change to membership is a pull request against `manifests/manifest.yaml`: a join request's workflow opens one, for a new member and for a listed member's additional storage node alike (the latter proves itself with the node's certificate, which the workflow verifies with `redundanet identity verify-certificate` against the member key in the manifest); the operator edits by hand for everything else. The rules:

1. Raise `revision` by one. An agent applies only a revision above the last one it applied, with a valid signature.
2. Run the validator before and after:

   ```bash
   redundanet validate --manifest manifests/manifest.yaml
   ```

   It parses the file (an unknown key is an error; the RedundaNet 2 keys of revisions up to 9 are set aside), applies the rules, prints errors, warnings and the allocation per member, and exits 1 on errors. CI runs it on every pull request.
3. Sign offline, on the laptop with the operator key, one command for a pull request:

   ```bash
   scripts/sign.sh manifest PR        # a number or the branch, for example join-request/42; no argument signs the current branch
   ```

   It builds the signing tool from main, checks out the pull request, shows the manifest diff, refuses a revision that does not rise, validates, asks, signs, pushes `manifests/manifest.sig` and a copy of the pair under the revision's number (`manifests/revisions/NUMBER/`, below), waits for the checks, approves the pull request when somebody else opened it, and merges. Main takes a pull request that the join workflow or another person opened only with an approval, and the push of the signature dismisses one given before it, so the script gives it after the checks: to the commit it pushed, and only when the pull request changes nothing but the manifest, its signature and the pair kept under the revision's number. One that changes any other file is not approved by the script: read it, approve it on GitHub, and run the same command again. It refuses a key that the manifest on main does not list as an operator. On a network with a quorum every operator runs this same command, and it merges only once enough have signed (below). `--dry-run` stops before signing; the key file is `~/.redundanet/operator.key` unless `OPERATOR_KEY` names another. By hand it is:

   ```bash
   redundanet manifest sign --key operator.key --manifest manifests/manifest.yaml
   ```

   which validates, then writes `manifests/manifest.sig`: the operator's signature over the network, the revision, the time and the file's hash. Commit the manifest and the signature together, and the same two files as `manifests/revisions/NUMBER/manifest.yaml` and `manifest.sig`, where NUMBER is the revision. CI shows the signature check red until the signature matches the file and carries the signatures the manifest on main asks for, which is why the operator signs the branch before merging, and red too while the copy under the number is not the pair.
4. Every agent fetches the pair within five minutes and applies it at once; devices the new policy no longer admits are disconnected.

Anyone can check a signature:

```bash
redundanet manifest verify --manifest manifests/manifest.yaml [--sig manifests/manifest.sig] [--base FILE | --trust KEY,... [--quorum N]]
```

With `--base` it checks as devices do, both ways: against the operators and the quorum of the manifest in force, the one this revision replaces (`git show origin/main:manifests/manifest.yaml > base.yaml`), which is the count of a device that follows the network, and against the revision's own operators and quorum, which is the count of a device that joins now. With `--trust` it checks against the keys given, and `--quorum` of them, one unless said. With neither it makes the second count alone, against the operators listed in the manifest itself, which proves consistency, not authenticity; agents pin the keys from the descriptor they joined with. The output also says when the signature is past `signature_max_age_days`: known devices keep working, new ones wait for a re-sign.

A manifest that is broken on main does not reach an agent: it keeps its last good copy until a valid signed revision appears.

## More than one operator: the quorum

A manifest can ask that the next revision be signed by more than one operator:

```yaml
network:
  operator_quorum: 2
operators:
  - name: anna
    key: <operator public key>
  - name: bruno
    key: <operator public key>
  - name: carla
    key: <operator public key>
```

Without the key any one listed operator signs, which is the rule of a network with one operator and of every network before this key existed. Listing a second operator without a quorum gives a second key that signs alone.

**The rule.** A device applies a revision only when `manifest.sig` carries valid signatures by at least `operator_quorum` different operators, and both the operators and the number are those of the manifest the device has in force, never those of the revision it is checking. So a revision cannot lower the quorum for itself: the revision that sets a quorum is signed under the rule before it, and the one that lowers it or changes the operators takes the quorum in force. A new operator's signature counts from the revision after the one that lists them. A signature by a key the device does not trust is not counted. One by a key it trusts that does not verify, or the same key twice, makes the device refuse the whole file.

**Two counts.** A device that follows the network counts against the manifest it has. A device that joins now has none: it has a descriptor, made from the newest revision, with that revision's operators and quorum, and counts against those. A revision that changes who signs, or how many, must hold for both, or the devices follow it and no new device can join until the next one. So the revision that sets a quorum is signed by an operator in force and by enough of its own operators to make the quorum it sets, and a revision that hands the network to another key is signed by the key that leaves and the key that comes. `manifest verify --base`, the signing script and the check on GitHub ask both.

**Signing.** Each operator signs on their own machine, in any order, and nothing passes between them but the pull request:

```bash
scripts/sign.sh manifest PR
```

The first operator's run signs and pushes; it says how many signatures are missing and does not merge. Each further run shows who has signed, adds that operator's signature and pushes. The run that completes both counts waits for the checks, approves the pull request when another operator or the join workflow opened it, and merges. The order is free: an operator the revision adds may sign before one in force. By hand, the first signature is `manifest sign` and each further one is

```bash
redundanet manifest cosign --key operator.key --manifest manifests/manifest.yaml [--base base.yaml]
```

which signs the same record as the first signature, so `issued_at` stays the first signer's and the age of the manifest counts from it. It reads the manifest on the operator's own disk and refuses unless its hash, network and revision are the file's, every signature already there verifies, and `issued_at` is not more than five minutes ahead of the clock. An operator who has signed already adds nothing. `manifest sign` refuses to write over other operators' signatures of the same manifest. With `--base`, both refuse a key that neither the manifest in force nor the revision lists, whose signature would not count.

`manifest verify --base` prints who signed and who has not, and ends with status 3 when the signatures are good and too few for either count, 1 for anything else that fails:

```
testnet revision 5: 1 of the 2 signatures the network asks for; signed: anna; not yet: bruno, carla
testnet revision 2: 1 of the 2 signatures a device that joins now asks for, of this revision's own operators; signed: anna; not yet: bruno, carla
```

`manifest.sig` keeps its first signature where it always was and lists the others under `cosignatures`. A file with one signature is byte for byte what it was before.

**Setting it on a network.** An agent from before this key refuses a manifest that carries it, as it refuses any key it does not know, and stays on the revision it had, under the old rule. So:

1. Every device runs a release that knows the key. The hub's status page shows the versions.
2. One revision lists the operators, sets `operator_quorum` and raises `min_version` to that release. It is signed for both counts: by an operator in force, which is the rule before it, and by enough of the operators it lists to make the quorum it sets. Put the new descriptor in `version.go` in the same change (below): the descriptor carries the quorum, for a device that has only the descriptor to go by.
3. The next release brings that descriptor to new installs. Until it is out, a device installed from an older release knows the earlier keys, so one of those is among the signers of every revision.

**A device that missed a change of operators.** A device counts against the manifest it has, and at each fetch asks for the newest revision. One that was switched off while the operators or the quorum changed, or that did not fetch between two revisions published within its five minutes, counts the newest revision against what it knew. It takes it when enough of the operators it knew are among the signers, and is under the new rule from then on.

When too few are, the agent asks for the revisions in between. Every signed revision is kept under its number, beside the one that is served:

```
manifests/manifest.yaml                    the newest
manifests/manifest.sig
manifests/revisions/19/manifest.yaml       revision 19, as it was signed
manifests/revisions/19/manifest.sig
```

`scripts/sign.sh manifest` writes the two files with every signature, and the `validate` check asks that the ones under the number of the revision that is served are that pair, and that nothing kept of an earlier revision changed or went. The device asks the address its list came from for each number after the revision it has, and takes each as it would have taken it when it was the newest: on the signatures of the operators in force at that moment, a higher revision only, the revision of that number and no other. Then it counts the newest again. So it arrives where it would be had it been there, and an address that makes revisions up gets no further than one that makes the newest up.

- **How much it asks.** At most 64 revisions in one fetch; a device further behind goes on at the next. A number no revision has is passed over. An address that lacks eight numbers in a row is taken not to keep them, and is not asked the same again for an hour.
- **What the device says.** Its log has "asking for the revisions in between" and one line for each revision it takes. When it is still short, `last_error` keeps the reason it always gave and adds what was asked for and how many were taken.
- **Who does not ask.** A device that has no list yet: it has a descriptor and no revision to count from. One that joins with a descriptor from before a change of operators needs a release that carries the new descriptor, or `redundanet network join` with one. Nor a device whose operator keys a new descriptor replaced, which waits for a list signed by the new keys.

`redundanet network status` shows `operator_quorum` where it is more than one, and `signed_by`, the operators who signed the revision in force. A revision with too few signatures leaves every device on the one it has, with the reason in `last_error`.

**What it does not do.**

- The operators who make the quorum can together do what one operator can alone on a network without it.
- Nothing is signed while fewer than the quorum can be reached, and that includes signing again before `signature_max_age_days` run out. A member's own acts need no operator.
- It is about the manifest. What a device installs is decided by the release key, which is one key.
- A device that has not applied the revision that sets the quorum is under the rule before it until it has.
- `validate` refuses a quorum above the number of operators, which nobody could meet, and warns when the two are equal: one lost key then stops every change, and the way out is the descriptor, as for a stolen key on a network without a quorum.

On GitHub, the `validate` check counts a changed manifest against the one on the base branch, so main takes a revision only with its quorum. The repository variable `REDUNDANET_OPERATOR_KEY`, which that check uses for a manifest that did not change, takes several keys with commas between them.

## Admitting a member

The join form opens an issue; the workflow validates it and opens the pull request that adds the member under `members:` and their node under `storage:`. Review: the member key in the request against the issue, the storage device, the contribution. A former RedundaNet 2 member's request is like any other: check that the GitHub account it comes from is the person you know, since nothing else ties a member name to an account. A client-only member gets `contribution_gb: 0`, an `allocation_gb` and a `sponsor` (a member, or `reserve`); the validator checks that the sponsor covers it. Then sign and merge.

## A member leaving

Set `status: leaving` with `leaving_since: YYYY-MM-DD`, raise the revision, sign, merge. Servers note the time and purge that member's shares and roots once `grace_days` (30 by default; the days of [the retention lock](#the-retention-lock) when the manifest sets one with more) have run on their own clocks with the manifest still saying so; a member who reappears as active before that clears the note. A revision that names fewer `grace_days` does not shorten that wait ([below](#grace-minimum-version-signature-age)). Remove the entry after the grace period. The repository's history keeps every revision.

## A member's phrase was disclosed

Whoever holds the phrase can certify a device and read that member's backups, so the member key has to stop working now, not after a grace period. Do not mark the member `leaving`: a leaving member can still read. Remove the member's entry under `members:` and their entries under `storage:`, raise the revision, sign, merge; within five minutes every server and hub refuses every device under that key, and the servers purge the member's shares and roots after `grace_days`, or after the days of [the retention lock](#the-retention-lock) when the manifest sets one with more. Check the status page first for what the member's nodes hold: shares on a node you remove are repaired elsewhere once the hub stops counting it.

The member then starts over with a new phrase (`redundanet reset`, `sudo redundanet3 node reset`; [install.md](install.md), "Starting over") and sends a new join request, which you admit like any other. Merge the removal before that request arrives: the validator refuses a member name that is still in the manifest.

## Revoking a device

A member revokes a lost or stolen device from any other device of theirs:

```bash
redundanet device revoke --device KEY
```

It asks for the phrase, signs a revocation record, and the running agent applies it and sends it to every storage server and every hub; the hubs keep it, send it to every connected device at once and to each device that connects later. A hub or a device keeps one record per certificate (the earliest date), only for a member the manifest lists as active or leaving, and at most 256 for one member; a record for a member the manifest does not list yet waits in memory until a manifest lists that member. The member also sends you the printed record: add it to the manifest under `revocations:`, raise the revision, sign and merge, so it survives every later manifest and reaches whoever was unreachable. Signatures the device made before the revocation stay valid, so what it wrote keeps verifying and repair keeps working. Where the device kept an S3 bucket that others of the member's devices use, the member has another device take the bucket first when they can: from the revocation on their devices read nothing of who keeps a bucket in that device's root ([s3.md](s3.md#a-device-that-stands-by)).

A member whose storage node gives up their key (`node drop-key`, [install.md](install.md#a-node-that-gives-up-your-key)) sends you a record too, printed by `device pair --storage` on their computer. It names a serial: it ends the certificate the node had and leaves the node, whose entry under `storage:` stands as it is. Add it under `revocations:` the same way. Update the hubs before any node of the network makes this change, and say so to the members: a hub on an older version reads such a record as the end of the node, drops the node from its census whenever it is off its channel and schedules the repair of everything it stores at once, without the wait of `repair_after_hours`. The status page of a hub says which version the hub runs, beside its key, and a hub from before says none.

## Devices on the status page

The hub lists every device that reported to it and drops one in three cases: its member is no longer in the manifest (within five minutes of the revision that removed them), its member revoked every certificate of it (as soon as the revocation is in; a revocation that names one serial leaves the device on the page), or it is not listed under `storage:` and has sent nothing for seven days. In the first two cases the hub also closes the channel the device has, and refuses it another. A device that reports again is listed again. A device under `storage:` is never dropped this way: a dead server stays on the page until you take it out of the manifest. You cannot remove a single device of a member yourself; a revocation is the member's to sign.

In the storage table a device is marked when its storage role and the manifest disagree: `no storage role` on a listed device whose certificate lacks the role (it opens no store, so the entry is wrong or the device was set up as a client), and `not listed` on a device that has the role and no entry under `storage:` (it is given no shares; either its request is still to come or the role was not meant). The member sees the same on their own page and in `redundanet status`.

In the members table, a member's stored column says the data its objects hold, which is what its allocation counts, and the share bytes the servers hold for it beside that: with 2-of-4, twice the data. Shares under an encoding a transition retires count for nothing in both until the deadline. Sizes on the page are in decimal units (a GB is 10^9 bytes), as disks are sold.

At its top the page says how many storage devices the stored objects can lose and still be read: an object stored 2-of-4 with its four shares on four devices can lose two. It counts devices, so two shares on one device count once, and it counts the devices the placement counts, a dead one not among them. Under it, when at least two members have storage devices, a table says for each of them what the loss of all its storage devices at once would leave: how many objects would have no device left to lose, and how many could not be read.

The hub remembers what it sees. Every five minutes it notes which storage devices are online and what is stored, in `history.sqlite` in its data directory, and the page draws the last 90 days from it: a strip of days for the network, where a day is marked when the hub found something to repair or something unreadable in it (an object whose shares are still coming in, as they do while a backup runs, is counted as arriving and marks nothing; it counts as short of a share once fifteen minutes have passed since the last one came), a strip for each storage device with the share of the time the hub found it online, the shares stored day by day, and a list of what happened (a storage device that was away and for how long, a new manifest revision, a new version of the hub, repair that began and ended). A day on which the hub did not run has no record and counts against no device, and the hub notes nothing while it closes for an update. The record is this hub's own: with several hubs each keeps one of what it heard itself, and each page links to the others'. `history.json` has the record for a program, and `metrics` has the page's current numbers in the text format Prometheus reads.

In the storage table, "read back" is how many of its shares a device read back and checked in its last 40 days. A node reads every share back about once a month, so one that keeps up shows all of them, and one that shows less is behind. A device that does not say shows the day since which all of them were checked.

## Changing k-of-n

Declare the transition beside the new encoding:

```yaml
network:
  encoding: {k: 2, n: 4}
  encoding_transition: {from: {k: 2, n: 3}, to: {k: 2, n: 4}, deadline: 2026-12-17}
```

`validate` refuses a transition whose `to` is not the encoding and warns once the deadline has passed. Until the deadline every server accounts shares under the old encoding at zero when it decides on a share under the new one, so a member near budget converts without deleting first. A new share under the old encoding gets no such exemption: it is measured against everything the member holds, so the old encoding is not a way around the quota. Each device converts what its own snapshots reference, every six hours on its own and on `redundanet backup rebalance`; the status page shows the conversion as a bar, with the old encoding's bytes and whether they count yet, and per member the objects under the old encoding, told apart by what the member's devices say. A device reports with its heartbeat how many of its snapshots it has converted, of how many, as its last conversion run found, kept across restarts: a run counts a snapshot once it has walked all of it, an hour on a device of a hundred thousand files, and until the first run after a start ends the device says what the run before it found. While one of a member's devices has snapshots left, the member's objects under the old encoding are "still to convert". When every device of the member that backs up says it has none left, they are "old copies awaiting deletion": the objects exist under the new encoding, and the copies go with the member's next cleanup, which storage servers apply seven days after the copies were last read. An object under the old encoding that its owner has deleted is an old copy awaiting deletion whatever the devices say. When no device of the member says how far it is, the page cannot tell and says "under the old encoding". Old copies do not count in the bar: it shows the objects converted of those that are not old copies. Once every member has converted, remove the transition, raise the revision, sign. Encoding is per object at upload time: nothing is re-encoded except by the owner's devices.

A storage server holds what it is given to the manifest it has in force:

- From an owner's device it takes a share under `encoding`, or under the transition's `from` for as long as the manifest carries the transition, its deadline passed or not. A share under any other encoding is refused, and so is one of an object whose segments are larger than the 1 MiB every writer makes them. What the server already holds under another encoding is read, checked and deleted as before.
- A repair is for an object under those encodings, or under one that asks no more of the network than its own: no more shares than `n`, and no more bytes stored for each byte of the object. So an object left under 2-of-3 on a network that is 2-of-4 today is still repaired, and one under an encoding that costs more is not, once the manifest no longer names it. The hub plans nothing for such an object: the status page goes on counting it as due, and the hub's log says how many there are when that number changes. Keep the transition in the manifest until every member has converted.
- A repair leaves a server with no more share numbers of one object than placement gives it when as many of the listed servers are gone as the encoding survives: one share number wherever the manifest lists `2n - k` storage servers or more (six for 2-of-4), and never more than `ceil(n / k)`. The server counts what it holds of the object whole, whoever stored it, and refuses the share that would be one more, whatever the task says. The hub plans within the same number, so past that loss a missing share number waits for a server that has none of the object. An owner's own device is held to its cap and to no such number.

Change the encoding with a transition, as above, and never without one. With it, both encodings are stored under while the revision spreads: a storage server that has not fetched it yet refuses shares under the new encoding for those minutes. A device that stores then places its shares on the servers that take them and repair completes the object; where fewer than k shares found a place, a backup stores the file at its next run and an S3 request is answered `503`. Without a transition, every device that has not fetched the revision yet is refused what it stores under the old encoding, and what is left under the old encoding is repaired only where it asks no more of the network than the new one.

## Grace, minimum version, signature age

- `grace_days`: how long servers keep a leaving member's data. Deletion waits for it on every server's own clock, which is also the time a signed manifest nobody merged would be noticed. A server goes by the grace it has in force, and a revision only lengthens that at once. More days are in force on a server as it applies the revision, also for a member it had already noted. Fewer days are in force only once the days of the grace in force have run on that server's own clock, counted from when it first saw the shorter one, with the manifest still naming it; a revision that names the grace in force again ends the wait. And a member is kept for the grace that was in force when the server noted them, when that is the longer of the two. So a revision that removes a member and lowers `grace_days` in one step drops that member's data no sooner than the grace before it said. `storage status` on a server says the days in force and, while a shorter grace waits, until when; its output is shown under [the retention lock](#the-retention-lock).
- `min_version`: the lowest agent version admitted. The self-updater installs a release that satisfies it, so raise it only to a version the index already carries on the `stable` channel. A device on which that version failed probation tries it once more for each manifest revision signed while `min_version` requires it, also when it was waiting for `redundanet update retry`: raising the revision is how you ask every device again.
- `signature_max_age_days` (90 by default): re-sign before it runs out, even with no change, or new devices wait.

## The retention lock

A manifest can say that storage servers drop nothing in less than a number of days, whoever asks:

```yaml
network:
  retention_lock:
    days: 90
```

`days` is between 30 and 365; `validate` refuses any other number, and the key written in any other shape (with nothing under it, with a second key) is an error, not "no lock". The live network's manifest does not set it. While a manifest sets it, every storage server follows four rules. Each is a rule it already has, with the lock's days in the place of a shorter time:

- **A deleted object** is dropped that many days after the server took the owner's delete token, not 30. The owner's devices read it and can bring it back all that time.
- **A removed member's data** goes that many days after the server noted that the member was leaving or no longer listed. A `grace_days` below the lock's days is not used; a longer one stays what it is.
- **A surplus share** is given up only on the word of storage servers this server has seen in the manifest for that many days without a break, where a server without a lock asks for a week. The hub weighs its hints by the manifest's lock in the same way.
- **Roots.** A device's root is how a restore finds that device's snapshots, and a server keeps the newest one with the ten versions before it. Under a lock it also keeps the newest root it received on each day, UTC, for the lock's days, so a device that writes many roots in a row does not push out those of the days before.

What a server does of its own accord does not change: it still removes a share that fails its check or cannot be read, and an upload that was never finished.

A revision that sets the lock, or raises `days`, is enforced by each server as it applies the revision, also for what was already waiting to be dropped: an object deleted 29 days before a lock of 90 stays 61 more. A revision that lowers `days`, or takes the key out, is enforced by each server only once the days of the lock in force have run on that server's own clock, counted from when it first saw the weaker value asked for. Until then it goes on with the lock it has. A revision that asks again for the lock in force ends the wait, and one that asks for yet another weaker value starts the wait again from that moment. The server keeps what it enforces and what it waits for in its index, beside the shares, so a restart or an update of the agent changes nothing. So a lock is quick to raise and slow to lower, and a number raised by mistake stays for that many days; that is why there is no "never" and no more than 365.

What a storage server enforces and holds, as the service user beside the running agent:

```bash
sudo -u redundanet3 /var/lib/redundanet3/bin/redundanet storage status --storage-path /mnt/storage
```

```
retention lock: 90 days, in force since 2026-12-20 10:00 UTC
  nothing is dropped in less: a deleted object, a removed member's data, a surplus share, the newest root of each day
  the manifest asks for 30 days: this one stays in force until 2027-03-20 10:00 UTC
deleted by their owners and still kept: 1204 objects, each for 90 days; the first goes on 2027-01-15 08:00 UTC
members leaving or removed whose data is still kept: 0, each for 90 days
roots kept: 57
```

**What a server states.** A storage server also signs a statement of its lock, `retention`, for a hub that asks for it: the days it enforces and since when, a weaker lock that waits with the time it comes into force, and how long it takes a day to be. It signs one in the first minutes of each day, UTC, about a minute after every start, and within about a minute of a change of its lock. The statement is the server's own word, read from its index, and not what the manifest asks: the manifest says what the operators signed, and the statement what the server does. A hub that keeps statements can then say in its monthly report how many storage servers state the lock, and `redundanet report verify` checks each statement against its server's key ([cli.md](cli.md#checking-an-evidence-report)). The community's hub does not ask, and a server nobody asked signs nothing.

**The order of a rollout.** An agent from before the lock refuses a manifest that carries the key, as it refuses any key it does not know, and goes on with the revision it had. So every device runs a release that knows the key before a revision sets it, laptops as well as storage servers. The status page lists each device's version. Raising `min_version` to that release in a revision before the one that sets the lock asks every device's updater for it; it does not keep an older device out, so the versions on the status page are what to go by. A device that was off when the lock was set refuses that revision until it has updated itself, and then applies it.

**What it does not do.**

- It keeps shares for a time; it does not take a network back from whoever holds an operator key and signs its revisions.
- Whoever is root on a storage server can delete its files, and whoever sets its clock moves its days. Each server counts on its own clock.
- Disks fill sooner. What members delete, and every old copy after a change of encoding, stays the lock's days and counts as stored all that time; a storage server that joins frees no space on the others until they have seen it for the lock's days.
- It opens nothing: a member who loses the phrase loses the data as before.
- The roots of earlier days are kept, and a restore is still given the newest root of each device: there is no command yet to restore from an earlier one.

**Trying it without waiting a month.** `redundanet agent --trial-day 10m` and `redundanet hub --trial-day 10m` take a day to be ten minutes, from one second to 24 hours, for everything a storage server keeps for a number of days: the 7 days before a delete token is taken, the 30 days after it, the grace, the week or the lock's days on the list, the lock and its wait, and the day a root belongs to. A short day drops data early, so there are three guards. The flag is refused on the network built into the binary. A store keeps the day it counts by from the first time an agent opens it, and does not open with a shorter one: an agent started with `--trial-day` on a store that has counted in days of 24 hours logs `storage unavailable` and serves no shares until it is started without the flag, and a longer day than the store's is taken, since it only makes every wait longer. And the agent warns at every start, while `storage status` says `a day is 10m0s on this device`. Its statement of the lock says that day too, and a report shows the server with it and does not count its days as days. The flag is for a network and a disk made to try these waits.

## Releases

Releases are the maintainer's: tag `agent/vX.Y.Z`; the workflow builds it and opens a draft release; `scripts/sign.sh release X.Y.Z` on the laptop with the release key checks it again, builds it again from the tag and compares every binary with the release, signs, merges and publishes the draft. Where the source lists more than one release key, every signer runs that same command and it publishes once enough have signed. To withdraw a release, set `withdrawn: true`, raise the revision, sign again. All of it: [../releases/README.md](../releases/README.md). Nothing in the manifest can name a release.

## The hub

The live network has one hub, `hub-hetzner` (relay `hub.redundanet.com:8443`, UDP and TCP), listed under `hubs:` by its device key. With it down there are no new connections, no repair scheduling and no status page; existing direct connections continue. Install, firewall, checks and the hub's self-update are in the hub runbook, [../agent/deploy/hub/README.md](../agent/deploy/hub/README.md). The hub updates itself like a node, with probation on the same ports; a candidate that does not report healthy in time is tried again after 24 hours, twice; after a third failure, or when the candidate exits by itself, it waits for `redundanet3 update retry VERSION`, run as root on the hub.

The hub serves its status page, `status.json`, `history.json` and `metrics` itself at <https://hub.redundanet.com/>, through Caddy on the same host with a certificate it renews on its own; the hub runbook has the setup. It depends on nothing outside its host for that.

The network descriptor (name, hubs, operator keys, where the signed manifest is served) is built into every binary, as `Network` in `agent/internal/version/version.go`, so members never see it: every `--network` flag defaults to its name and a device that never joined by hand is seeded from it. It is printed from the manifest:

```bash
redundanet network descriptor --manifest manifests/manifest.yaml --repository https://raw.githubusercontent.com/adefilippo83/redundanet/main
```

When the hubs or the operator keys change, put the new descriptor in `version.go` in the same change; a test in `agent/cmd/redundanet` fails until it matches the manifest. Devices on the built-in network follow it with the next release; a device that joined with a descriptor given by hand keeps that one until `redundanet network join` (no argument, back to the built-in one) or a new descriptor is run on it.

### Changing the operator keys

There are two ways, and they are for different days.

**An ordinary change** goes through the manifest: a manifest signed by a current key, or by the quorum where there is one, lists the operators of the next one. Add the new key first and remove the old one in a later revision, or do both at once. Done at once, the revision is signed by both keys, the one that leaves and the one that comes: a device that joins at that revision knows only the second. Either way the device keeps the list it has across restarts, also when the key that signed it has left. Put the new descriptor in `version.go` in the same change. When a release brings a descriptor whose keys the devices already trust through the manifest, nothing more happens.

**A stolen key** on a network with a quorum signs nothing alone, and the other operators remove it with an ordinary change. Without a quorum, or when keys are stolen or lost below it, it cannot be removed that way: the thief can sign manifests too, or nobody can. The way out is the descriptor: a device takes its operator keys from a descriptor (the one built into a release, or one given to `network join`) when the descriptor's keys differ both from the keys of the descriptor it had and from the keys it trusts now. From that moment:

- only the descriptor's keys sign for that device, and the keys it dropped stay out: a manifest that lists one of them as an operator is refused, whoever signed it;
- the member list it has stays in force, so it keeps working, and its revision stays the floor;
- the next manifest must be signed by a new key, or by as many of the new keys as the descriptor's quorum asks, and carry a higher revision. `redundanet network status` shows `awaiting_operators` until it arrives.

So, in this order:

1. Sign a manifest with the new key, with a higher revision, listing only the keys that remain, and publish it. Devices on the old release refuse it and stay on the list they have.
2. Put the new descriptor in `version.go` and release. Each device that updates drops the stolen key and takes the manifest from step 1 at its next fetch.
3. A device that joined with a descriptor given by hand needs the new descriptor sent to it, for `redundanet network join <descriptor>`.

If step 1 is skipped the release still installs and the devices keep the old list, but nothing new reaches them until a manifest from a new key is published. Between the theft and step 2 the thief's manifests are accepted by any device they can serve them to, which takes control of the repository address as well as the key. A device the thief served a manifest with a very high revision keeps that list until a new key signs a higher one. A failed update that puts the previous binary back returns that device to the old keys until a release with the new descriptor installs on it.

## Repair, by hand

The hub schedules repair of under-placed objects without the owner: a task signed by its device key goes to a storage node that volunteers, which fetches k shares, regenerates the missing numbers without the key, checks them against the signed share roots and stores them where the task says. The status page shows objects per number of copies, under-placed, unreadable and due; "blocked: X short above the floors" means no live server has room, and the community needs to add disk.

What the hub knows of an object is what the storage servers tell it, and it takes no single server's word. An object's descriptor, and the k and n it is counted by, are the ones most of the servers that hold it report, a vote a server. A row that says another k and n, or a share number that pair has no room for, is left out and the object is counted with the conflicts; where no majority says one pair the object is not counted as placed. Where the servers report different sizes for an object's shares, the hub plans with the middle one.

A task that failed, or that its worker let run out, is tried again after ten minutes. Each further failure of the same object in the last six hours doubles that wait, up to three hours, and the objects none of whose tasks failed lately are planned first: an object that cannot be repaired does not keep the workers from the ones that can.

To drill it on a live network, drop one share on purpose, as the service user beside the running agent:

```bash
sudo -u redundanet3 /var/lib/redundanet3/bin/redundanet storage drop --storage-path /mnt/storage STORAGE_INDEX SHARE_NUMBER
```

The census reports the loss within seconds and the hub issues a task at once. `redundanet object check CAP` from any device of the owner prints the storage index and the holders to pick from.

The other way round, an object with more complete shares than n (a server that came back after its shares were made again elsewhere) shows as "with surplus" on the status page. The hub hints at one holder, which asks the others itself and gives its copy up once every share number stays complete without it. Before it asks, the holder marks the copy as going, and from then on it tells every other device what it holds without that copy. So two holders of the same share number that are hinted at the same moment do not each give their copy up on the word of the other: at least one of them is asked after it marked, and then both may keep the copy until the next hint finds one of them alone. A holder that kept its copy takes the mark away, and a holder gives up one share at a time. A holder takes the word only of storage servers it has seen in the manifest for a week without a break, and the hub hints on those alone. So for a week after a storage server is added to the manifest, or put back on it, the copies it duplicates stay where they are. Under [a retention lock](#the-retention-lock) the week is the lock's days. Nothing is lost by it: surplus is disk space, not data.

## Diagnostics from a member

Ask the member for `redundanet diagnostics`: a zip with versions, the manifest revision, the service state, hubs and peers as counts, the backup sets with each folder as label plus hash, restore tests, error kinds and counts, a disk check and the last log lines with paths, URLs and addresses replaced by pattern (a path whole, by a short hash; the host name of a Linux journal is left out). It works with the agent down. Nothing is ever uploaded automatically; the member sends it by hand.
