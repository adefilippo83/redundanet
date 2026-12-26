# RFC 0004: A bucket shared by a member's devices

One device keeps a bucket. The member's other devices write and read it
through their own agents.

- Status: Implemented. Steps 1 to 3 are built and released: step 2 in 3.0.78, its exit tried with released binaries, and step 3, the page, in 3.0.79. Step 4 was a list of later decisions: what a cluster needs became RFC 0005, and the other three are not built
- Version: 3
- Date: 2026-12-22; brought up to the released agent 3.0.92 on 2026-12-26
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RFC 0003 gave the agent an S3 interface on the loopback address. A bucket
there belongs to one device: the device that made it is the only one that
writes it, and a program on another machine cannot reach it.

Some backups are made by several machines into one place. Three laptops
and a home server back up into one restic repository, so that a file they
all have is stored once. A backup tool for a group of servers runs as
several programs on several machines, and they read what each other wrote.

This RFC lets several devices of one member use one bucket, and it does so
without putting the S3 port on a network. A bucket is two things: the
bytes of its objects, and the list that says which name points at which
bytes. Every device handles its own bytes: it encrypts them, codes them and
stores them on the storage servers, as it does today. The list stays where
it is, in the root of one device, and only that device writes it. That
device **keeps** the bucket. Another device is **attached** to it: it
hands the keeping device the small change, "this name now has this
content", and answers its program OK when the keeping device says the
network holds it.

So one device still writes a root, the interface still listens on loopback
on every machine, and no bytes of an object pass through the keeping
device. What is added is one kind of question between two devices of the
same member, on the connection they already have.

The core was tried on 21 December 2026 in one process, with a real hub,
real storage servers, the native engine and the real transport. Its
results are below. What was built from it since is released: "The steps,
in order".

## Who it is for, and what it is not

It is for a member whose backup is made by more than one machine:

- several machines that back up into one repository of a tool such as
  restic;
- a tool that runs as several programs on several machines and expects
  them to share a bucket, as the backup tools of container clusters do;
- a machine that checks or restores what the others stored, with the tool
  that stored it.

It is not sharing between members. Two members still learn nothing of
each other.

It is not collaboration. When two devices write one name, the change the
keeping device takes last is the one that stays. There is no lock, no
merge and no copy kept of the one that lost. RFC 0001 lists sync, shared
folders and multi-writer collaboration among its non-goals, and all of
that stands: this is for backup tools that put away what they packed.

It is not access from the LAN. A device that cannot run the agent, such as
an appliance with a built-in S3 client, still waits for that step of
RFC 0003.

It is not a boundary inside a member. Every device that holds the member's
key already reads every bucket of that member, through `restore` and
`s3 copy`, and can delete the member's objects through the two-phase
deletion. Sharing a bucket decides who may change its list of names through
the keeping device, and nothing more. The boundary came after this
document: a seat holds no key of the member, and a bucket shared with every
device of the member is not a seat's. A seat is lent a bucket, and in no
other way ([RFC 0005](0005-devices-that-come-and-go.md)).

## Decided before the design

The maintainer decided three things on 21 December 2026.

| Question | Decision |
| --- | --- |
| An agent beside every program, or one agent that programs on other machines call | An agent beside every program. The interface stays on loopback on every device. |
| For one kind of machine, or for all | For all. Nothing in the design is about containers. |
| Which first: this, or what a cluster of containers needs on top of it | This. The rest is a later document. |

## What a member does

On the machine that stays on:

```bash
redundanet s3 on
restic -r s3:http://127.0.0.1:4471/family init
redundanet s3 share family
```

On each of the others:

```bash
redundanet s3 on
redundanet s3 attach family
restic -r s3:http://127.0.0.1:4471/family backup ~/Documents
```

Each machine has its own address and its own key pair, for its own
programs. Nothing of them leaves the machine.

| Command | What it does |
| --- | --- |
| `redundanet s3 share BUCKET [--device DEVICE ...]` | On the device that keeps the bucket: the member's other devices may attach to it. With `--device`, only the ones named. |
| `redundanet s3 unshare BUCKET [--device DEVICE ...]` | Takes that back. A request that is being answered ends; the next is refused. |
| `redundanet s3 attach BUCKET [--from DEVICE]` | On another device: the bucket is answered by this device's interface too. Without `--from` the device looks for the bucket in the roots of the member's devices, and asks for `--from` when two of them have one of that name. |
| `redundanet s3 detach BUCKET` | The bucket is no longer answered here. Nothing on the network changes. |
| `redundanet s3 status` | Also: for a bucket this device keeps, the devices it is shared with and how many changes they made; for one it is attached to, the device that keeps it and whether that device answers. |

`DEVICE` is what `redundanet open DEVICE` takes: a name this device knows,
or a device's key. A storage node that holds its member's key can keep a
bucket; its commands are `sudo redundanet3 s3 ...`. A storage node paired
without the key has no S3 interface
([RFC 0006](0006-a-storage-node-without-the-key.md)).

A device does not attach to a bucket whose name one of its own has.
Making, deleting, copying and setting back a bucket, and its history, stay
with the device that keeps it.

## What binds the design

Read in the released agent (3.0.76), or measured.

| Fact | What it means here |
| --- | --- |
| A stored object belongs to the member. Its descriptor is signed by a device certified for the owner, and a server takes a share from any device of the owner (`internal/object`, `internal/shareproto`). | A device can store bytes that another device's root names. |
| Every device's cleanup counts what every root of the member names: the index, the snapshots and the note (`internal/cleanup`). | An object that only the keeping device's root names is referenced for every device. |
| A server refuses a delete token for an object touched in the last 7 days on its own clock, and a store from any device of the member is a touch (`internal/store`). | Bytes stored a moment before their change is made are safe from a cleanup that runs in between. |
| A server takes a root only from the device it names (`internal/shareproto`). | No other device can write the keeping device's root. The change has to be asked of it. |
| A device already answers its member's other devices: its status and a few actions, behind `redundanet open DEVICE`. The transport reaches a client device through the hub's rendezvous, directly or through the relay, which forwards packets it cannot read (`internal/shareproto`, `internal/transport`, `internal/hub`). | The question needs no new connection, no new port and no new trust. It needs a new type beside the two there are. |
| A message between devices is at most 1 MiB (`internal/shareproto`). | A listing is answered in pages, and an entry that names thousands of chunks needs a way of its own. |
| The gateway has one place where a body is stored, one where a change is made and one where an entry's bytes are read (`store`, `commit` and `read` in `internal/s3`). | The split falls where the code already has a seam. |
| The tail is at most 32 KiB and a change takes 110 to 230 bytes of it (RFC 0003). | The devices that write a bucket share one tail. |
| A device that never wrote a root has none, and the roots are how a member's devices are found (`internal/engine`). | An attached device with no backups of its own leaves nothing on the network. |
| The manifest lists no client device. | Nothing is signed when a device attaches. |
| A root stops counting 30 days after its device was revoked (`internal/cleanup`). | The bucket of a lost keeping device is taken over before then. |

## The design

```
machine 1                                 machine 2
  restic --S3, loopback--> agent A          agent K   (keeps "family")
                            |   |             ^  |
            encrypted bytes |   +-- change ---+  | root: index and tail
                            v                    v
                     ------------- storage servers -------------
```

### A bucket is bytes and a list

RFC 0003 made a bucket a tree and a tail in the root of a device. Both are
lists of names. The bytes they name are objects of the engine, which
belong to the member. This RFC changes nothing of either. It lets a device
that is not the bucket's own do the first half of a write and ask for the
second.

### A write on an attached device

1. The program sends the object to the agent on its own machine. The
   request is signed with that machine's key pair and checked there, with
   the body's checksums.
2. The agent stores the body: chunks of 4 MiB, encrypted, coded and sent to
   the storage servers. A body of 256 bytes or less is kept for the entry.
3. It makes the entry: what names the bytes, the size, the ETag, the
   headers. An entry over 1 KiB goes into a listing of its own, stored by
   this device, and the change names that listing, as in RFC 0003.
4. It asks the keeping device to make the change.
5. The keeping device checks the question (below), sets the time of the
   change by its own clock, and makes it as it makes its own: into the
   tail, and into a root that a majority of the storage servers confirm.
   Changes from several devices that arrive together go into one root.
6. It answers. Only then does the attached device answer its program OK.

When the answer is an S3 error, the program hears that error: `409` for a
name that is a folder, `404` for an upload that is gone, `503 SlowDown`
while the tail waits for a fold. When no answer comes, the program hears
`503` and asks again. The bytes of step 2 are then on the network with no
name. The same request again names them, and stores nothing twice. If it
never comes, a cleanup deletes them after the servers' seven days.

The attached device keeps nothing to send later. A change is told OK from
the network or it is not told OK.

### A read

The attached device asks the keeping device for the entry of the key. With
the entry it reads the bytes from the storage servers itself, whole or a
range, and decrypts them. A `HEAD` is the entry alone. A listing is asked
in pages of at most 1000 names, each with what a listing shows: the size,
the ETag and the time, and not what names the bytes.

The keeping device answers from memory, as it does for its own programs,
so a device reads what any device was just told OK for.

### Uploads in parts

Beginning an upload, a part and giving one up are changes like any other.
The parts' bytes are stored by the device that received them. The upload
and its parts are the keeping device's state, in its tail and its tree, so
an upload goes on after a restart of either device, and a part may come
from one device and the next from another. To complete, a device asks for
the upload's parts, checks the list its program sent against them and
hands over the one change that names the object.

### The question between the devices

It is one more type in the protocol a device already answers its member's
other devices with. There are four questions:

| Question | Answer |
| --- | --- |
| Make these changes to the bucket | Nothing, or an S3 error. |
| The entry of this key | The entry, or none. |
| A page of the listing: prefix, delimiter, where to go on from, how many | The names with size, ETag and time, the folders rolled up, and whether more follow. |
| This upload | Its key, its headers and its parts. |

In the trial a change was 270 to 280 bytes on the way there and 1 to 3
bytes back. The question for an entry was 24 bytes.

An entry is as long as the object has chunks: 118 bytes for each, so the
entry of an object over about 35 GiB does not fit one message. The keeping
device then answers with the name of the listing that holds the entry, and
the attached device reads that from the network.

A question is bounded on both sides. The asking device stops waiting when
its program's request ends. The keeping device gives a question a time of
its own, which the protocol does not have today for the requests it
serves.

### Who is answered

A device answers a question about a bucket when all of this is true:

- the asking device is certified for the same member, which the connection
  has verified;
- the bucket is one of this device's own, and it is shared with the asking
  device;
- for a change: it is the change of an object or of an upload in parts, in
  that bucket. Making a bucket, deleting one and pointing one at another
  tree cannot be asked.

A device started with `--no-remote` answers none of its member's devices,
and so keeps no bucket for them.

The list of devices a bucket is shared with is kept in a file of the
keeping device's data directory. It is not on the network. A device that
lost its data directory shares again.

### When the keeping device is away

Writes, reads and listings on an attached device are answered `503`, which
S3 clients try again. The bucket is whole on the network all the while:
`restore` on any device of the member lists and reads its snapshots.

A restart of the keeping device loses nothing. It reads its root, which
holds every change it answered OK for, and goes on. Its data directory is
not needed for that.

### When the keeping device is lost

Another device of the member takes the bucket over with the command RFC
0003 has for it: `redundanet s3 copy BUCKET NEW --device LOST`. It reads
the lost device's last tree and tail from the lost device's root, with the
member's key, and from then on keeps the bucket. It shares it, and the
other devices attach to it with `--from`.

This is a person's command, on purpose. If the device was not lost but
only out of reach, there are two buckets from that moment and they go
separate ways. A device that takes over by itself would make that happen
on a bad network.

### The cleanup, deletion and the allocation

Nothing changes. The objects are the member's. The cleanup of every device
counts what the keeping device's root names, and deletes in two phases
what no root names. The allocation is counted for the member, whichever
device stored the bytes, and an attached device refuses a write for a
used-up allocation before it stores anything.

### What the keeping device carries

- **The tail.** Every device's small changes go into one tail of 32 KiB,
  and a fold makes room. More devices fill it sooner.
- **The roots.** It writes them all. Changes that arrive together share
  one.
- **The listings in memory**, bounded as today.
- **No bytes of the other devices' objects.**

It should be a machine that stays on: a server, a storage node. On a
laptop the bucket is away whenever the laptop sleeps.

### What is shown, and what is not

`s3 status` and the agent's page show an attached bucket with the device
that keeps it. The log of both devices carries counts, codes and the other
device's short name, and no bucket name and no key, as RFC 0003 has it.
The status page and the diagnostics bundle carry counts.

## Older agents, and the order of release

Nothing that is stored changes. The keeping device writes the tail's form
and the listings of RFC 0003, with the same words for the same changes, so
every released agent reads its root as before: the cleanup counts it,
`restore` lists it, a take-over reads it. There is no release that every
device needs first.

The keeping device and the attached devices need the release that has the
question. An older device that is asked answers that it does not know the
request, or that it is not a storage node, and the asking device says that
the other runs a version that does not offer this yet. The agent already
says so for the remote view.

## What was tried

On 21 December 2026, with trial code on top of 3.0.76, in one process: a
hub, two storage servers of two members under 2-of-4, and six client
devices, each with the native engine, its own head and its own S3
interface. Five devices were one member's and one another's. The devices
found each other through the hub and spoke over the real transport. The
interface of the attached devices was asked over HTTP, signed, as a tool
asks it. It ran with the race detector, and on one processor and on four.

| Tried | Result |
| --- | --- |
| A stores three objects, one of them of 21 chunks; B and the keeper read and list them; a range through B | The same bytes everywhere. Only the keeper has a root. |
| B deletes what A stored; A copies an object; A writes a name that is a folder | Gone for all; no bytes stored for the copy; `409` from the keeper, heard by A's program. |
| An upload in parts begun by A, a part from A and one from B, completed by B | The object equals its parts at the keeper. |
| A device of the member the bucket is not shared with; a device of another member | `403`; refused before the question is read, `503` for its program. Nothing written. |
| The cleanup of A, of B and of the keeper | 31 objects reachable, 31 listed, none deleted. |
| The bytes stored, the change lost on the way | `503`; the key is not in the bucket; a cleanup counts the bytes as garbage and the servers refuse to delete them as recent; the same request again makes the object. |
| The keeper's interface off | `503` for a write and for a read through A and B. |
| The keeper starts with an empty data directory | Every key it answered OK for is there. |
| A and B write 60 objects at once | All 60 in 0.6 to 0.9 seconds, in 2 to 29 roots. |
| One small object, bytes never stored before: at the keeper, and through A | 22 to 60 ms either way. The difference is within what two runs at the keeper differ by. |
| A and B write one key at the same moment | Both hear OK. The key is there once, with the bytes of one of them, the same on every device. |
| The keeper is lost; another device takes the bucket over; A and B attach to it | The same keys, the same bytes; a write through A is read through B; the cleanups delete nothing. |
| The keeper's tail at 4 KiB, 300 objects from A and B at once, the keeper stopped in the middle and started with an empty data directory | All 300 told OK, after 33 to 105 answers of `503` tried again; every one read back with its bytes; again after one more start of the keeper. |

Not tried:

- A network. The times above are of one machine. Across the internet a
  change adds a round trip to the keeping device, and through the hub's
  relay it adds the relay's.
- restic, rclone or any other tool against an attached device.
- An entry too long for one message, and a listing of a folder with very
  many names through an attached device.
- A keeping device that is also a storage server, and one under a
  bandwidth cap.
- Listing the uploads in progress through an attached device.
- Windows.
- The commands and the page. The trial named the bucket in its code.

The trial sent whole entries in a listing. This design sends what a
listing shows.

## Limits, said plainly

- **One device is the bucket's single place.** While it is away nothing is
  written, read or listed through the others. Tools try again; a person
  waits.
- **Its loss is mended by hand.** A person takes the bucket over on
  another device and attaches the others to it.
- **The devices share one tail.** RFC 0003's limit on sustained small
  writes is now for all of them together.
- **They share the folders too.** What a fold replaces counts against
  the member's allocation as deleted data does (RFC 0003, limits).
  Several devices that write small objects into one bucket use the
  allocation up sooner than one. A folder is stored in pages since, so
  what a fold replaces is a page and no longer the folder.
- **The last change wins.** Two devices that write one name are not told.
- **A read asks first.** Every `GET` and `HEAD` through an attached device
  is a question to the keeping device before any byte is read.
- **Times are of two clocks.** The order of changes is the keeping
  device's. The time an object shows is of the device that stored it.
  Nothing in the design reads it.
- **It does not separate a member's devices.** See what it is not, above.
- **Bytes without a name count against the allocation** for the 30 to 44
  days deleted data does, when a change was lost and never asked again.
- **A device with no network has no bucket**, attached or not.

## Alternatives considered

- **The S3 port on the network**, with TLS and a key pair for each client.
  Programs on other machines then need no agent. Every byte passes through
  the one device, and is readable between the program and that device
  unless every client is set up for TLS. It is still the answer for a
  machine that cannot run the agent, and stays a later step of RFC 0003.
- **Every device writes its own part, and a reader joins them.** No device
  to be away. Every listing reads every device's root, a delete of what
  another device wrote needs a record that outlives it, two writers of one
  name need a rule that every reader applies alike, and all of it is a new
  form in the root that every older agent stops at.
- **One identity on several machines.** Two processes that write one root
  lose each other's changes. The head exists to make that impossible.
- **The attached device writes the keeping device's root.** A server takes
  a root only from its own device, and it would be two writers again.
- **The hub keeps the list.** It would see names and what opens the
  objects. The hub holds no key and reads nothing.
- **The attached device answers OK and sends the change later.** A program
  would be told OK for a name the network does not have.

## The steps, in order

Each ends with something that runs.

1. **The ground.** No code. The exit of RFC 0003's step 3, which was then
   still to be tried, and one thing more: a bucket taken over on a test network,
   which so far passed only in tests. Exit: both, with released binaries.
   Tried on 21 December 2026: "Step 1 as tried", below.
2. **The shared bucket, by command.** The question in the member's
   protocol with its rules and its bounds; `share`, `unshare`, `attach`,
   `detach`; `status`; the docs. The hard rules below go into `CLAUDE.md`.
   Exit, with released binaries on a test network: restic from two
   machines into one repository and `restic check --read-data` from a
   third; rclone the same; the keeping device killed in the middle of each
   kind of change; the keeping device away and back; a take-over and the
   others attached again; one device reached only through the relay; an
   agent of the release before, asked; everything under "not tried"
   tried. Planned for the early channel first and the stable one once
   this exit was met; the maintainer released it on the stable channel,
   in 3.0.78, on 22 December 2026. Built: "Step 2 as built", below. Its
   exit was tried that day with the released binaries: "The exit of step
   2, as tried".
3. **The page.** Shared and attached buckets on the agent's page, in its
   ten languages. Released in 3.0.79 on 22 December 2026: "Step 3 as
   built", below.
4. **Later, each its own decision:** an attachment that only reads; reads
   while the keeping device is away, from its root; a hand-over that needs
   no person; what a cluster of containers needs on top (an image, and
   identities for devices that nobody pairs by hand), in a document of its
   own. That document is RFC 0005, built and released (3.0.80 to 3.0.86):
   an image, and seats, one of which can be lent to read only. The other
   three are not built: an attachment between a member's own devices that
   only reads, reads while the keeping device is away, and a hand-over
   that needs no person.

The hard rules of step 2:

- A device answers a question about a bucket only for a bucket of its own
  that it shared with the asking device, and only to a device of its own
  member. The changes it makes for another device are those of an object
  and of an upload in parts.
- An attached device tells its program OK only after the keeping device
  answered that the network holds the change. It keeps no change to send
  later.
- The S3 interface listens on loopback on every device, attached or not.
  Nothing here is a reason to change that.
- No bucket name and no key in the log of either device.

## Step 1 as tried

Tried on 21 December 2026 with the released 3.0.76. The record is in RFC
0003, "The exit of step 3, as tried"; what bears on this document is here.

- **A bucket was taken over on a test network.** Two devices of one
  member, each a released agent, on a network of three storage servers at
  1-of-2. The first device was killed for good with 91 changes still
  waiting in its root. The second took both of its buckets over with
  `s3 copy BUCKET BUCKET --device DEVICE`, in under two seconds each.
  restic there found both snapshots, checked every pack and restored every
  file, identical, and went on with a backup and a prune. Nothing that had
  been told OK on the first device was missing.
- **A device of the member reads another's bucket**, as "What it is not"
  says: the second device listed the first one's buckets and wrote one out
  with `restore`, before any taking over.
- **A kill leaves a bucket whole.** The agent was killed 41 times in or
  just after a fold, a copy, a setting back, a deletion and an upload.
  Every key that had been told OK was there after the start, and a copy
  or a setting back had either happened or not. A device that keeps a
  bucket for others can be restarted at any moment.
- **Of the exit of RFC 0003's step 3, one thing is open, and one was
  mended.** Windows was not tried, at the maintainer's decision. The
  bucket of 100,000 keys stopped at 58,531, when the test member's
  allocation was used up by the listings that folds had replaced.

That last finding was a limit of RFC 0003 that a shared bucket makes
tighter: the more devices write small objects into the folders of one
bucket, the more often its listings are written again. It was mended
before step 2 rather than carried into it: a folder is stored in pages,
and with a build of that change the same 100,000 keys were stored on a
test network at about 400 bytes of allocation each where they had cost 7
kB (RFC 0003, "Listings in pages, as built"). What is left of it is in
the limits of both documents.

## Step 2 as built

Built in December 2026 as the design above says. What follows is where the
code decided something the design had left open, or does it another way.

**The question.** One type more in the protocol between a member's devices
(`bucket`), which carries the question and reads nothing of it. The
question and its answer are the S3 interface's own records, with a version:
a device refuses a version it does not know (`501`), and both are decoded
strictly, since a change is an entry that goes into a listing and a field
one side does not know must not be dropped on the way. A known-answer test
pins both.

**Who is answered** is decided in one place, before anything is read of
the bucket: the bucket is on this device's list of shared buckets, for
every device or for the asking one. A bucket that is not shared and a
bucket that is not there are answered alike (`403`), so a device learns
nothing of the buckets it was not given.

**What is made.** A put, a deletion, and the three changes of an upload in
parts, in the bucket the question names. Everything else is refused, and
so is a change in a form the device's own requests do not make: an entry
that is not an object's (a folder, a link, a name of its own, bytes it
does not name), metadata over the bounds of a request's headers, a flag
other than the one for a wrapped entry, a part or a completing put for an
upload of another bucket. The listing of a wrapped entry is read and held
to the same form. Several changes in one question are deletions, which is
what a tool's deletion of many keys sends; when one of them is refused the
attached device asks each by itself, so each key gets its own answer.

**The bounds.** A question carries at most 1,000 changes of at most 16 KiB
each. A listing's answer ends at 384 KiB and says more follow, so a page
through an attached device may hold fewer keys than were asked for, as S3
allows. An upload's parts and a bucket's uploads in progress come in
answers of that length too. The keeping device gives a question two
minutes; it ends before that when the asking device closes its side, which
it does when its program's request ends, when the bucket is taken back,
and when the keeping device's interface is turned off. The asking device
waits fifteen seconds longer than the two minutes and no more, whatever
its program's patience.

**The entry too long for a message.** An entry over 900 KiB, an object of
about 30 GiB, is answered as the name of a listing of that one entry,
which the keeping device stores for the answer and the attached device
reads from the network. The listing is used again for a day. Nothing names
it, so a cleanup takes it after the servers' seven days, and until its
purge it counts against the allocation as deleted data does. The design
said "the listing that holds the entry"; the folder's own listing would
have meant telling a stored page from a folder changed in memory, and this
does not.

**The list of what is shared** is `s3-shared.json` in the data directory,
beside `s3.json` and not in it: an agent from before this, saving its
settings, would drop what it does not know. It is read strictly. A file
this version does not read is left as it is, the device shares nothing and
is attached to nothing, and `s3 status` says why; its own buckets are
answered as before. A bucket that is deleted is taken off the list.

**The commands** are as the table above says, with these additions.
`share` without `--device` is for every device of the member, the ones
added later too, and `unshare --device` on such a bucket is refused with
the two commands that do it. `attach` asks the keeping device once before
it attaches: a device that does not answer is attached to, with a warning,
one that says the bucket is not shared with this device is not, and
neither is one from before this or one started with `--no-remote`. `attach` with another `--from` moves the
attachment, which is how the others follow a take-over. On an attached
device a tool that makes its bucket is told the bucket is there, deleting
the bucket is `403`, and `copy` refuses its name.

**The status** counts, for a bucket a device keeps, the changes each
device made since the agent started. For a bucket a device is attached to
it asks the keeping device for one name when its last word is older than
thirty seconds, or five after a failure, and waits three seconds: the page
reads the status each time it is shown.

**What it is tested on.** Two and three devices of one member on the
engine fake, each a whole service with its interface listening, asking
each other through the protocol's own framing over a stream of the
process: every kind of request through an attached device against the
same request on the keeping device, an upload in parts with parts from
both and a restart of each in the middle, the keeping device away, its
interface off, a bucket taken back in the middle of a question, a
program's request that ends in the middle of one, more than sixty
questions that must be refused, and the log of both devices read for a bucket's name
or a key.

**Tried on a test network, with builds of this change.** On 22 December
2026: three devices of one member on a network of three storage servers at
1-of-2, two Linux machines and one macOS, restic 0.20.0 and rclone 1.76.1.
One of the Linux devices reached the keeping device through the relay
alone, for all of it. These were builds of the change and not released
binaries, so this is not the exit.

| What was tried | What happened |
| --- | --- |
| An agent from before, asked | `attach` was refused: the device runs a version that keeps no bucket for the member's other devices. |
| restic from two machines | The repository was made through an attached device. A backup from each machine went into it, and `restic check --read-data` on the third device, which had written nothing, found no errors. Each machine's snapshot was restored on another device, identical. Second backups, then a forget and a prune from the attached device and a check on the keeping one. |
| rclone the same | 69 files and an upload in parts (23 MB in parts of 5 MB) from the attached device and from the keeping one into one bucket: check, a sync that sends nothing, a copy back, metadata, a ranged read, a copy made by the server, 60 keys deleted in one request. Each one's files read through another device were identical, and the whole listing, with sizes and hashes, was the same on the three devices. |
| A bucket of 100,000 keys | Listed through an attached device in 26 s, over the relay, and in 5 s on the keeping one: the same listing. |
| The keeping device killed | 44 times, under changes of every kind through an attached device: 14 times 5 to 22 seconds after it answered again, 30 times 1 to 4 seconds after. 531 changes were told OK (348 puts, 69 deletions, 85 copies, 29 uploads in parts) and 66 were refused. Every key told OK was there with its content, every key told deleted was gone, and every upload in parts read back whole, on both devices. A change that came while the device was starting again waited for it and was told OK, or was refused. |
| The keeping device away and back | With its interface off, the attached device answered `503` at once, with that reason. With its agent stopped, `503` after 12 to 45 seconds, the time the device waits for a connection, and `restore list` on the attached device listed the bucket all the while. Back, the first write was told OK, with no restart of the attached device. |
| A bucket taken back | From one device of two: `403` on that one, the other went on. In the middle of an upload in parts of 40 MB: the upload ended with `403`, and went through once the bucket was shared again. |
| A take-over | The keeping device was killed for good with 41 changes waiting in its root and an upload in parts open. An attached device detached, took both buckets over and shared them, and the third attached with `--from`. Everything told OK in both rounds of kills was there, restic found no errors on either device, and both listed the same. With the lost device back, two devices had a bucket of the name, and `attach` without `--from` named both. |
| `--no-remote` | Such a device refused to share, an `attach` to it was refused in its own words, and it went on writing through the device that keeps the bucket. |
| A bandwidth cap | 100 kB/s both ways on the keeping device: a backup through the attached one and a check passed. |
| The logs | Of the three devices, for the whole trial: no line names a bucket or a key. |

The trial changed two things. An `attach` to a device started with
`--no-remote` went through with a warning, and is refused now. And the
documents said a device is named by the start of its key: that is so only
for a device this one knows, as for `redundanet open`.

**Not tried** with these builds: released binaries, and a keeping device
that is a storage server. Both were tried since ("The exit of step 2, as
tried"). An entry too long for a message on a network, which takes an
object of about 30 GiB while the tests make the limit small, and Windows
are not tried, at the maintainer's decision.

**Limits this adds.**

- A device put back to an agent from before this does not know the bucket
  it was attached to and answers that there is none. A tool that makes
  the bucket it does not find would make one of that device's own. Once
  the device is updated again its own bucket is the one its tools are
  answered with, and `s3 status` says so and how to mend it.
- An object over about 30 GiB that is read through an attached device
  costs a listing of up to 1 MiB a day on the network.
- The page showed none of this until step 3.

## The exit of step 2, as tried

Tried on 22 December 2026 with the released 3.0.78 on every device: two
Linux laptops, a Mac, and a storage node, all of one member, on a test
network at 1-of-2 whose fourth storage server the node is. restic 0.20.0
and rclone 1.76.1. One laptop reached the keeping laptop through the
relay alone, for all of it, and the storage node through the relay at
first and directly after.

| What the exit asks | What happened |
| --- | --- |
| An agent of the release before, asked | A device on 3.0.77 was asked by one on 3.0.78: `attach` was refused, in the words for a device whose version keeps no bucket for the member's others. On the 3.0.77 device its own buckets were answered as before. |
| restic from two machines, checked from a third | The repository was made through an attached laptop, in a bucket the other laptop kept. A backup from each went into it. `restic check --read-data` on the Mac, which had written nothing, read every pack and found no errors, and the Mac restored each laptop's backup, identical. |
| rclone the same | 69 files and an upload in parts (23 MB in parts of 5 MB) from each laptop into one bucket: check, a sync that sends nothing, a copy back, metadata, a ranged read, a copy made by the server, 60 keys deleted in one request. Each one's files read through the other laptop and through the Mac were identical, and the whole listing, with sizes and hashes, was the same. The bucket was shared with one device by name: the Mac's `attach` was refused until it was shared with the Mac too. |
| The keeping device killed in the middle of each kind of change | A laptop that kept the bucket, 16 times, 6 to 20 seconds after it answered again, under puts, deletions, copies and uploads in parts through the other laptop: 328 changes were told OK and 8 were refused. Every key told OK was there with its content, every key told deleted was gone, and every upload in parts read back whole, on both devices. |
| The keeping device away and back | With its interface off, the attached device answered `503` at once, with that reason. With its agent stopped, `503` after 12 to 45 seconds, and `restore list` on the attached device listed the buckets all the while. Two seconds after the agent started again a write was told OK, with no restart of the attached device. |
| A take-over, and the others attached again | The keeping laptop was killed for good with 27 changes waiting in its root and four uploads in parts open. The other laptop detached, took both buckets over and shared them, and the Mac attached with `--from`. Everything told OK under the kills was there, restic read every pack on both devices with no errors, and both listed the same 392 keys. Writes went on from both. With the lost laptop back, two devices had a bucket of the name, and `attach` named both and asked for `--from`. |
| One device reached only through the relay | The keeping laptop, by the laptop that wrote through it: the restic and rclone cycles, the kills and the time away were all over the relay. |
| A keeping device that is a storage server | The node made two buckets and shared them with every device. Both laptops and the Mac attached. restic: the repository made through a laptop, a backup from each, every pack checked from the other laptop and from the Mac. rclone from both laptops as above, each one's files read through the other, identical. Then the node's agent was killed 12 times under changes through a laptop: 242 were told OK and 3 refused, and everything told OK was there, read through both laptops, with the same listing of 438 keys on the three devices and the node. |
| A keeping device under a bandwidth cap | 100 kB/s both ways on a keeping laptop: a backup through the attached one and a check of every pack passed. |
| A folder of very many names through an attached device | A bucket of 100,000 keys, listed whole in 21 s through an attached device, over the relay, and in 2 s on the keeping one: the same listing. |
| The uploads in progress, through an attached device | One was begun on each laptop and left open. Each laptop listed both. |
| A bucket taken back | The Mac's writes and listings were answered `403`, with the reason, and went through once the bucket was shared again. |
| The logs | Of the four devices, for the whole of it: no line names a bucket or a key. |

Not tried, at the maintainer's decision of that day: an object of about
30 GiB, whose entry is too long for one message, and Windows.

**What the exit showed.** One put, of about 700 changes made while a
keeping device was killed 36 times, was not told OK and was in the bucket
all the same. The keeping device had made the change and was killed before
its answer left. The attached device cannot tell that from a change that
was not made, and answers `503`. So "an answer that is not OK means the
change was not made", which RFC 0003 says of a device's own bucket, is not
so on an attached device, and the documents say so now. Nothing follows
for the data: nothing told OK was missing, and a tool's second try settles
the rest. A put and a delete asked twice through an attached device left
what the first left. The completing of an upload in parts, asked again
after it had gone through, was answered `404 NoSuchUpload`, with the
object there. In a round made for it, 120 puts under 8 kills, four were
answered `503` and none of the four was there.

The first round counted one copy more as told OK than the bucket held. It
was a copy of a key whose own put had been refused: the tool had nothing to
copy and called that done. The check holds a copy to its source since.

## Step 3 as built

The S3 view of the agent's page (RFC 0003, "Step 4 as built") shows and
changes what the four commands do, in the page's ten languages.

- **On the device that keeps a bucket**, the bucket's view has a part for
  the member's other devices: not shared, shared with every device, or
  shared with the devices listed, each with the changes made for it since
  the agent started and a form that takes the bucket back from that one.
  A form shares it, with every device or with one, and another takes it
  back from all. A bucket every device has offers no form for one device:
  there is nobody to add, and taking one out is refused by the agent. The
  list of buckets says in a word with whom each is shared, in a column
  that is there once a bucket is shared.
- **On the other devices**, the view lists the buckets the device is
  attached to below its own: the device that keeps each, whether it
  answers, and the reason when it does not, as `s3 status` has them, with
  a form that detaches. A form attaches a bucket by its name; the device
  that keeps it is found, or chosen. An attached bucket has no view of
  its own: its history, a copy and a set-back are the keeping device's.
- **A device is chosen** from the ones this device knows, which are the
  ones it paired and the member's storage nodes the manifest lists, by
  name and the start of its key, or given by its whole key. The page
  reads no name and no start of a key from a text field: a text that is
  not a whole device key is refused before anything is asked, so that a
  slip never shares a bucket with every device.
- **A refusal is in the agent's words**, as on the rest of the view, but
  one: an `attach` that names no device, where no other device or more
  than one has a bucket of the name, is answered by the command with its
  flag, and by the page with what the form has (`WhichDevice` in
  `internal/s3`). When more than one has it, as after a take-over, the
  page names them: a device its choice offers as the choice does, any
  other by its whole key, which the form's other field takes.
- **The same guards.** The four forms are forms of the page: the session,
  its token, no address that changes anything when it is read. The parts
  that the page refreshes by itself hold no field a person types into.
  A status asks the keeping devices for a word when its last one is old
  and waits three seconds at most, so a keeping device that is away does
  not hold the page.
- **A list that does not read** (`s3-shared.json`) is said at the top of
  the view, with the agent's reason.

Taking over a bucket of another device stays a command.

Tried: the page's tests, with a browser's session on a stand-in for the
interface, and the view in every language with every part shown. And on
22 December 2026 in a browser, with a build of this change on a Mac of
the test network and the released 3.0.78 on the other devices. A bucket
was shared from the page with a device given by its key, which attached
by command and wrote three objects: the page counted them by itself.
Then with the storage node, chosen by its name, taken back from that one,
shared with every device, and taken back from all. A key cut short was
stopped by the browser, and by the agent in the tests. A bucket was
detached and attached again from the page: with two devices having a
bucket of that name, the page named both, and with the one given by its
key the bucket was attached and a program wrote through it. With the
keeping device's interface off, the list said that it does not answer,
and why: at the next refresh for three buckets, and for the one just
written to once its last answer was 30 seconds old, which is when a
status asks again. The log of that agent names no bucket and no key.

The trial changed two things. An `attach` that could not tell the device
said only that none or more than one has a bucket of the name; it says
which of the two now, and names the devices. And in the list of attached
buckets a name and a device stay on one line beside a long reason.

Not tried: the page of a storage node, Windows, and the nine translations
read by speakers.

## What this changes in RFC 0003 and RFC 0001

- RFC 0003, who it is for: "no sharing between members or between devices"
  becomes "no sharing between members". Devices of one member share a
  bucket as described here.
- RFC 0003, limits: "One device writes a bucket" becomes "One device keeps
  a bucket", and "A NAS that should take backups from other machines waits
  for the LAN step" is true only of machines that cannot run the agent.
- The protocol between a member's devices had a message for a status and
  for a few actions, and for nothing else, so that what could not be asked
  could not be done. It gains the four questions above, each bound to a
  bucket the answering device shared.
- RFC 0001: nothing. Its non-goals stand.

## The questions of the draft, as decided

The draft ended with eight questions. The maintainer answered them on 21
December 2026, and the text above follows the answers.

| | Question | Decided |
| --- | --- | --- |
| 1 | The names | `share`, `unshare`, `attach` and `detach`, and "the device that keeps the bucket". |
| 2 | Whom `share` means without `--device` | Every device of the member. It is what machines that come and go need, and a device of the member reads the bucket by other means anyway. Since RFC 0005 that leaves out a seat, which is lent a bucket by name and is answered for no other; and no bucket is shared with a storage node that holds no key. |
| 3 | An attachment that only reads, now or later | Later, as a decision of its own. |
| 4 | Where the list of devices a bucket is shared with is kept | In a file on the keeping device. In the root it would be a new form that older agents stop at. A device that lost its data directory shares again. |
| 5 | `--no-remote` | It turns this off with the remote view. A device started with it answers none of its member's devices. |
| 6 | The entry too long for one message | The keeping device answers with the name of the listing that holds it. A message between devices stays at most 1 MiB. |
| 7 | Is the exit of RFC 0003's step 3 a condition for building this | Yes. It is step 1, before any code. |
| 8 | The channel of step 2's release | The early channel first, and the stable channel once the step's exit is met. |
