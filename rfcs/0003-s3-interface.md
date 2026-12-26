# RFC 0003: An S3 interface on the agent

A backup tool that speaks S3 stores into RedundaNet through the agent on the
same machine.

- Status: Closed on 22 December 2026. Steps 1 to 4 are built and released (3.0.65 to 3.0.68); what was left open is under "The steps, in order", and what later releases added to the interface is under "Since this document was closed"
- Version: 4
- Date: 2026-12-22; brought up to the released agent 3.0.92 on 2026-12-26
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RedundaNet backs up folders with its own agent. Many people already back up
with a tool of their own, and nearly all of those tools speak one protocol
to their storage: S3. This RFC gives the agent an S3 interface on the
loopback address, so that such a tool stores into RedundaNet and goes on
doing what it does.

A bucket is one more backup set of the device. Its keys are the files of a
snapshot, and its bytes are objects encrypted on the device and erasure
coded onto other members' storage servers, as a backup's are. So what the
network does for a backup it does for a bucket without being told: repair
without the owner, the restore test, the two-phase cleanup, the conversion
to another k-of-n, and restore on a new device from the recovery phrase.

The hard part is that an S3 client changes one object at a time and expects
each change to hold, while a backup publishes once, at its end. The answer
here: a bucket is a tree that never changes, plus a short list of the
changes made since, kept in the device's root record. A change costs one
write of the root, between a tenth and a quarter of a second on the test
network. In the background the list is folded into a new tree.

Two builds were tried on a test network with restic and rclone on 18
December 2026. The second is this design, and its measurements are below.
Nothing of it is released.

Version 2 records the maintainer's answers to the eight questions version 1
ended with. The first step is now two, each a release of its own, and one
command went into another.

## Who it is for, and what it is not

It is for a member who already backs up with restic, or copies with rclone,
and wants those copies on the network: encrypted on their machine, spread
over other members' servers, repaired without them. Other tools that write
to S3 come after they have been tried. Velero has been, on a cluster, for
a namespace's objects and the files of its volumes
([RFC 0005](0005-devices-that-come-and-go.md), `docs/kubernetes.md`). Kopia
as a tool of its own was to be the next and has not been tried.

It is not an object store for applications. Every object is encrypted,
coded and sent to several servers before the client hears "OK", so a small
object takes a few tenths of a second and a large one takes what the uplink
takes. There is no public access, no link to hand to someone else, no
sharing between members, and none of S3's versioning, object lock,
lifecycle rules, access policies or events. Devices of one member share a
bucket as RFC 0004 describes.

RFC 0001 retired the SFTP frontend and the FUSE mount of RedundaNet 2, and
lists sync, shared folders and multi-writer collaboration among its
non-goals. All of that stands. A mount is for a person to work in. This is
for a backup tool to put away what it has already packed. One device writes
a bucket, as one device writes a root.

## Decided before the design

The maintainer answered six questions on 18 December 2026.

| Question | Decision |
| --- | --- |
| Which networks | Every network: the community network and any other. |
| When a client hears "OK" | When the object is on the network: its shares on the storage servers and its name in a root the servers confirmed. Never for bytes that are only on this machine. |
| Which clients first | restic and rclone. |
| Who reaches the interface | Programs on the same machine. Access from the LAN is a later step that a member opts into. |
| Deleted data | It counts against the allocation as long as any deleted data does: 30 to 44 days. |
| History | A bucket keeps its earlier states for 7 days, unless the member sets another number for that bucket. |

## What a member does

```bash
redundanet s3 on
```

turns the interface on at `127.0.0.1:4471` and prints an access key and a
secret key. The tool is given the address and the two keys:

```bash
export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...
restic -r s3:http://127.0.0.1:4471/laptop init
restic -r s3:http://127.0.0.1:4471/laptop backup ~/Documents
```

For rclone it is a remote of type `s3`, provider `Other`, with that
endpoint. The tool makes its bucket itself.

| Command | What it does |
| --- | --- |
| `redundanet s3 on [--addr 127.0.0.1:4471]`, `s3 off` | The interface on or off, kept with the agent's settings and not a flag of the service. When the port is taken, `on` says so and names `--addr`. Off closes the port and folds what waits; the buckets stay on the network and in `restore list`. |
| `redundanet s3 status` | The address, and for each bucket its keys, its bytes and its last change; how many changes wait for a fold, and when the last fold was; whether a cleanup waits for `--force`. |
| `redundanet s3 key [--new]` | The key pair. `--new` replaces it. |
| `redundanet s3 history BUCKET [--days N]` | The earlier states the bucket keeps. `--days` sets for how many days it keeps them, as `backup retention --days` does for backups. |
| `redundanet s3 copy BUCKET NEW [--at STATE] [--device DEVICE]` | A new bucket that is an earlier state of one, or a bucket of another device of the member. No bytes move. |
| `redundanet s3 set-back BUCKET --at STATE` | The bucket becomes what it was at that state. |

The trial had none of these commands: it took a flag on `redundanet agent`
and requests of its own. Later releases added `s3 make`, `s3 share`,
`s3 unshare`, `s3 attach`, `s3 detach` and `s3 ready`; `docs/cli.md` has
every one.

restic still encrypts with its own password, and RedundaNet encrypts what
restic sends once more. The recovery phrase brings the bucket back on a new
device; only restic's password opens what is in it.

## What binds the design

Read in the released agent of the day (3.0.63), or measured. These were the
ground the design stood on. Building it changed three of them: one package
now writes the root and publishes nothing over a root of the device that
does not open (step 1); a member's roots are answered in pages (step 2); and
the restore test has a pass of its own through buckets (step 3).

| Fact | What it means here |
| --- | --- |
| The root record holds when it was written, the capability of the index, and a note. It is decoded strictly: an unknown field is an error. The note is free text that nothing reads (`internal/engine`). | A new field would lock every older agent out of the root. The note is the one place for something new. |
| A root is written whole, to every storage server, and is confirmed by a majority of them. A server keeps the highest version and the ten before it (`internal/store`). | Whatever the root carries travels to every server on every change. It has to stay small. |
| A server answers with the highest root of every device of the member in one message of at most 1 MiB (`internal/shareproto`). | The roots of all of a member's devices together must fit, or none of them is read. |
| A server takes a root only from the device it names. | A bucket cannot have a root of its own without a change on every storage server. |
| A backup run reads the root, adds its snapshot to its own copy of the index and publishes that. A conversion does the same (`internal/backup`, `internal/rebalance`). | That works while they do not write at the same moment. An interface that writes the root several times a second takes no turns. |
| A backup run that finds its own device's root and cannot open it goes on as if the device had no backups yet (`internal/backup`). | What it then publishes names none of the earlier snapshots. Nothing causes this today. A root that an older agent cannot open would. |
| A listing carries a version and is decoded strictly (`internal/snapshot`). | An older agent stops at a listing it does not know. Its cleanup then deletes nothing, which is the safe side. |
| Storing an object takes from a third of a second to a second on the test network, however small it is. Writing the root takes a tenth to a quarter of a second. | A change must not cost a new listing, and less still a path of them up to the top. |
| The restore test walks the files that the device's own scans recorded (`internal/restore`). | A bucket has no scan. The test needs a way of its own through buckets. |

## The design

```
root of the device (signed, on every storage server)
 |- index ---> snapshot of set "docs"       ---> tree of a backup
 |        \--> snapshot of set "s3:laptop"  ---> tree of the bucket
 \- note  ---> the tail: put a/b, delete c, part 3 of upload u, ...
```

### A bucket is a tree and a tail

A bucket named `laptop` is the set `s3:laptop` of the device. Its state is
two things.

**The tree** is a snapshot like a backup's: a listing per folder, where a
key `data/3f/3f9a` is the file `3f9a` in the folder `3f` in the folder
`data`. The tree is made of immutable objects, in RFC 0001's sense: a
change never touches it.

**The tail** is the list of changes made since the tree was written: this
key now has this content, that key is gone, an upload in parts began, a
part arrived. The tail is kept, compressed, in the note of the device's
root, under a prefix that carries its version. One change takes 110 to 230
bytes of it.

A change is answered "OK" when three things are true: the object's bytes
are on the network, as after a backup's `Put`; the change is in the tail;
and the root that carries the tail is confirmed by a majority of the
storage servers. So a change is as safe as a snapshot is, by the same
quorum. Changes that arrive while a root is being written go together into
the next one: in the trial 261 changes took 121 roots.

The agent holds tree and tail together in memory, so a client reads what it
just wrote. After a crash or a restart the agent reads its root, as it does
for a backup, and has the tail again. Nothing on the device's disk is
needed for it: a lost data directory loses no change.

The tail has two limits. At the soft one, 16 KiB, a fold begins in the
background. At the hard one, 32 KiB, a write waits for the fold, and the
tail is never longer than that: a group of changes that would pass it is
split. If the fold fails, the waiting write is refused with `503 SlowDown`,
which S3 clients try again. A fold also begins when the buckets were quiet
for two minutes, and when the oldest change in the tail is an hour old.
There is no fold when the agent stops: stopping took 0.02 seconds in the
trial, with changes waiting.

### One writer of the root

A new package, `internal/head`, is the only code on a device that writes
the device's root. It reads the root under the rule a backup run reads it
by (enough servers answered, and none returned an older root than this
device confirmed). Without the interface it reads the root again for every
change, as step 1 built it. With the interface on it reads the root once
and from then on holds the index and the note, since the interface changes
the root too often to read it each time.

- A backup run hands it a function that adds the run's snapshot to the
  index as it is now.
- A conversion hands it the snapshots it rewrote, by their names, and each
  takes the place of the one it was made from only if that one is still
  there.
- The interface hands it a new tail, or a fold: new snapshots for buckets,
  and the tail cut by what they now hold.

Every root it writes carries the note as it is at that moment. With the
interface off, the head carries the note it found, unread: turning the
interface off drops no waiting change, and neither does a release that has
the head and no interface.

The head refuses to publish over a root of its own device that it cannot
open. That closes the case in the table above for good, whatever the cause.

### The fold

A fold turns the tail into a new tree without stopping the writes.

1. Under the lock, briefly: copy the listings that changed, and note the
   state of each.
2. Without the lock: store the new listings, children before their parent,
   the children of one folder at the same time. Writes go on, into the
   tail.
3. One root write: the index gains the bucket's new snapshot, and the tail
   loses exactly the changes the new tree holds. What arrived during step 2
   stays in the tail.

A folder that changed again during step 2 is not marked as written. A fold
that finds its bucket's snapshot replaced under it (a conversion did that)
gives up and begins again from the new one: the tail still holds every
change, so nothing is lost.

On the test network a fold took 2.5 to 10.7 seconds, the longest during a
large upload. While folds ran, 46 roots were written beside them, the
slowest in 0.44 seconds.

A bucket is folded once when it is made: `CreateBucket` writes an empty
tree and its snapshot before it answers. From that moment the bucket is in
the index, where every other part of the agent, and every other device of
the member, finds it.

### An object

- A body is cut into chunks of 4 MiB, each stored as an object of the
  engine. The body is read from the client at the pace the network takes
  the chunks, so the client is not left waiting in silence at the end. A
  body of 256 bytes or less is kept in its listing entry, as a tiny file
  is.
- The entry of an object carries what S3 answers besides the bytes: the
  ETag (the MD5 of the body, or S3's form for an upload in parts), the time
  it was stored, the content type, the standard headers a client may set
  (`Cache-Control`, `Content-Disposition`, `Content-Encoding`,
  `Content-Language`, `Expires`) and its `x-amz-meta-` headers.
- A listing of a bucket carries entry version 2, which is version 1 plus
  that field. A listing of a backup stays version 1, byte for byte, so an
  unchanged folder still costs nothing. The trial put the field into
  version 1 as an optional one. With a version of its own an older agent
  says why it stops, and it stops at an empty bucket too.
- What a client says about the body is checked before the object is named:
  the SHA-256 the request was signed for, `Content-MD5`, and a checksum
  sent after the body (CRC32, CRC32C, CRC64NVME, SHA-1, SHA-256). A body
  in S3's own chunks, signed or not, is taken.
- A copy inside the device names the same content again. No bytes move: a
  copy took 0.09 seconds, and rclone's move of a file 0.2.
- A key is at most 1024 bytes, each part between slashes at most 255, with
  no empty part and none that is `.` or `..`. A key that ends in a slash is
  a folder with no bytes.
- **A name is an object or a folder, not both.** S3 allows the keys `a` and
  `a/b` side by side; here the second is refused with `409` while the first
  exists, and the first while the second does. Neither restic nor rclone
  does this.

### Listings and memory

Listing a bucket, and asking for one key's headers, are answered from
memory. A folder's listing is read from the network the first time it is
needed and kept in a file of the data directory, so a restart reads from
the disk: in the trial 22 listings came from the disk and none from the
network. Memory is bounded: past a number of names, folders with no change
waiting are dropped, the ones used longest ago first, and read again when
asked for.

A folder with many names is stored in pages and not as one listing, so
that a change writes a page and not the folder ("Listings in pages, as
built"). In memory and to a client it is one folder either way.

`ListObjects` and `ListObjectsV2` take a prefix, the slash as delimiter, a
page size and a place to go on from, and answer in S3's order.

### Uploads in parts

Beginning an upload, each part and giving one up are changes in the tail
like any other, so an upload goes on after a crash: in the trial an upload
of three parts was continued after two kills of the agent, and the object
equalled its parts. A fold moves the uploads that are still open into a
set of their own, `s3:.uploads`, which holds one snapshot and is not shown
in `restore list` or on the page (a bucket's name cannot begin with a dot).
An upload nobody completes is dropped after six days.

### History, a copy, setting back, taking over

Every fold makes a snapshot, and the bucket keeps: the newest; the last of
each hour for a day; the last of each day for its history days, 7 unless
set; and the last state of a deleted bucket for the same days. They are
ordinary snapshots: `redundanet restore` lists them, browses them and
writes one out as a folder. From 3.0.88 a bucket keeps as well what it
held before a key was deleted or given other content, in a hidden set of
its own: RFC 0005, "A state before a removal, with a build".

Because a bucket is a pointer to a tree, three more things cost one change
each, and no bytes:

- **A copy.** A new bucket points at the tree of another bucket, now or at
  an earlier state. In the trial a copy of a restic repository of 57 MB
  took 0.16 seconds, and `restic check --read-data` read every pack of it.
- **Setting back.** The bucket itself points at one of its earlier states.
  What it was just before is kept for the history days, like the last state
  of a day. (The trial dropped it when both fell in the same hour.)
- **Taking over.** A bucket of another device of the member, one that was
  lost or retired, becomes a bucket of this device: its last tree, with
  that device's own tail applied, read from that device's root with the
  member's key. It is folded before it is answered. Uploads in parts that
  were open on the other device are not taken over. If the other device is
  in fact alive, the two buckets go separate ways from there: it is a copy.

This is not S3's versioning. A client cannot ask for an older version of a
key through S3.

### Deletion and the allocation

A bucket's bytes count against the member's allocation as a backup's do.
When the allocation is used up, a write is refused with `403
QuotaExceeded`, and what was half stored is named nowhere.

A `DELETE` removes the name at once. The bytes go later, by the rules every
deleted byte follows, and none of them is shortened here: the bucket's
history lets go of the object after its days, the weekly cleanup then
sends the delete token, a server takes a token only for an object untouched
for 7 days, and purges it 30 days after. So what is deleted through S3
counts for 30 to 44 days more, 37 to 44 with the default history. On a
network with a retention lock it is the lock's days in place of the 30.
`restic prune` therefore frees its space that much later.

### What the rest of the agent does with a bucket

| Part | What it does |
| --- | --- |
| Cleanup | Counts as reachable what any root's note names, for every device of the member, as it counts what snapshots name. It also asks the servers to take a delete token away from such an object, as it does for a snapshot's. A note it cannot read stops it, and nothing is deleted. In the trial the reachable set grew by exactly the 3 objects that only the tail named. |
| Repair | Nothing new. The hub schedules repair for objects and does not know what they belong to. |
| Restore test | A pass of its own through the buckets, on a quarter of the test's time: it goes on from where the last test stopped in each bucket, reads listings from the network, reads each object whole and compares its MD5 with the ETag. In the trial one test read back 58 objects, 163 MB, none failed. A statement to a hub counts them and names nothing. |
| Conversion | A bucket's snapshots are converted like any other and published through the head. The interface sees its bucket's snapshot replaced, and builds its state again from the index and its own tail. |
| Restore | `restore list`, `browse` and `start` read a bucket as a set. A restic repository written out by `restore start` was read by restic as it stood. |
| Status page, diagnostics | Bucket names and keys are treated as paths are: neither carries them. The allowlists of `internal/collector` and `internal/diag` stay as they are. |
| Hub, storage servers | Nothing new for the hub. A storage server gains the paged answer below and nothing else: the tail is inside the root's ciphertext. |

### The roots of a member, in pages

Today a root is well under a kilobyte, and one message holds the roots of
more than a thousand devices. With a tail of up to 32 KiB in each, about
thirty devices that use the interface at the same moment would fill it, and
then no device of the member reads any root: backups stop for all of them.

So the storage server answers a member's roots in pages, the way it already
answers the list of a member's shares: the request says after which device
to go on, and the answer says whether more follows. A server of a release
before the pages does not see the two new fields of the request and answers
the old way, with every root in one message, which is then the one page.
Built in step 2, as its record below says.

### The requests

| | |
| --- | --- |
| Answered | `ListBuckets`. `CreateBucket`, `HeadBucket`, `DeleteBucket` (an empty one), `GetBucketLocation`. `ListObjects`, `ListObjectsV2`. `PutObject`, `GetObject` with ranges, `If-Match` and `If-None-Match`, `HeadObject`, `DeleteObject`, `DeleteObjects` (up to 1000 keys), `CopyObject`. `CreateMultipartUpload`, `UploadPart`, `ListParts`, `ListMultipartUploads`, `CompleteMultipartUpload`, `AbortMultipartUpload`. |
| Answered "there is none" | `GetBucketVersioning`, `GetObjectLockConfiguration`. |
| Refused, `501` | Every other setting of a bucket or an object (access lists, policies, lifecycle, tags, CORS, website, events, replication). A conditional write or copy. A part copied from another object. A delimiter other than the slash. |
| Refused, `403` | A request that is not signed. A request signed in its address (a presigned link). |

Buckets are addressed by path (`http://127.0.0.1:4471/BUCKET/KEY`), not by
host name. A bucket's name is 3 to 63 lower-case letters, digits, dots and
hyphens. What the network cannot do at the moment (no storage servers in
reach, a root that is not confirmed) is a `503`, which clients try again;
there is no local spool, by the second decision.

### The guard on the port

- The interface listens on a loopback address and refuses to start on any
  other. Access from the LAN is its own step, with its own design.
- Every request is signed, with Signature Version 4, by the one key pair of
  the device. The signature must cover the host, and the request's time
  must be within 15 minutes of the machine's. There is no anonymous
  request and no answer to a browser's cross-origin question, so a page in
  a browser on the same machine can neither sign a request nor read an
  answer.
- The key pair is made on the device and kept in the data directory, for
  the owner alone, as `api.token` is. It guards the port. It encrypts
  nothing: the member's keys do that, as for a backup.
- A program that runs as the same user reads the key pair, as it reads
  `api.token`. That is the local API's limit too.
- The signing and S3's chunked bodies are the agent's own code, about 430
  lines, pinned by known-answer tests. No SDK and no new dependency comes
  into the module, and no cgo.

## Older agents, and the order of release

A device of the member that runs an older agent, or a device that goes back
to one, must not harm a bucket. Tried with the released 3.0.63 beside
buckets of the trial build: it lists their snapshots, it cannot browse or
restore them, and its cleanup stops with "nothing deleted". That is the
safe side, and it is the strict decoding that gives it.

What an older agent would do wrong is on the device that has the buckets:
its backup run writes the root without the note, which drops the waiting
changes, and it thins a bucket's snapshots by the backup's retention.

So the work ships as three releases, each on every device before the next.

1. **One writer of the root.** The head: a backup run and a conversion
   publish through it, every root carries the note that was found, and
   nothing is published over a root that does not open. Nothing else
   changes, so a fault that shows after it is a fault in it.
2. **Every device reads it.** Entry version 2, read and not yet written;
   retention that leaves `s3:` sets alone; a cleanup that counts what notes
   name; conversion and restore of bucket sets; the paged roots. No
   interface. On a network without buckets nothing differs: a root without
   a note encodes as it does today.
3. **The interface**, off until `redundanet s3 on`: planned for the early
   channel first and the stable one four weeks later, and released on the
   stable channel at once ("Step 3 as built").

The updater keeps one earlier binary, so a device on the third release
rolls back to the second at worst, and both of the earlier ones carry the
note. Going back by hand to an agent before the first, on a device that has
buckets, is not supported: it loses the changes that wait, and in time it
drops a bucket's snapshots by the backup's retention. The docs say so.

Because a bucket is in the index from the moment it is made, with a listing
of version 2, an older cleanup on another device of the member stops from
that moment too, and starts again when that device has updated.

A folder in pages has a listing of version 3, and the same holds for it
one release later: every agent reads pages before any device writes them
("Listings in pages, as built").

## What was tried

Both builds ran on a test network of four storage servers at 2-of-4, the
client a virtual machine behind a slow line, on which a backup stored about
0.6 MiB of data a second, with restic 0.18.1 and rclone 1.60.1.

The first build kept every change of the last five minutes in the root, up
to 128 KiB, and stopped all writes while it folded. It passed the client
tests and showed why not to build it: the root grew to 47 KB and was sent
whole to every server on each change, a small upload took 1.2 seconds, a
fold blocked every write for about 4 seconds, and one stop of the agent
took 51 seconds.

The second build is the design above, less what "Changed since" lists.

| What | Result |
| --- | --- |
| restic: init, backup of 52 MiB, check with every pack read, restore, second backup, forget and prune, check | All passed, the restore identical. Backup 84 s, which is the line's time; check with every pack read 17.5 s; restore 13 s. |
| The bucket written out by RedundaNet's own restore, then read by restic | 57.5 MB in 44 s; restic restored every file from it, identical. |
| rclone: 212 files, 29 MB | Up in 47 s (57 s in the first build). Check: 212 matching. A second sync sends nothing. Back in 18 s, identical. 200 deletes in 5.5 s. |
| One request, the median | Upload up to 256 bytes 0.11 s; up to 100 KB 0.39 s; delete 0.21 s; download 0.61 s. Listing and headers come from memory. An object of 8 MB: 17 s up, 8 s back. |
| The tail, with limits of 8 and 16 KiB | Longest 17.1 KiB, a little over its limit. In a burst of 200 small files, 3 writes waited about 4 s each. |
| The tail, with limits of 16 and 32 KiB | Longest 29.6 KiB. No write waited. |
| The agent killed with changes only in the tail, three times | Nothing lost. |
| A backup run of the device in the middle of S3 writes | Both kept. |
| A copy of a bucket, and setting one back | 0.16 s and 0.14 s; restic checked both with every pack read. |
| Memory held to 100 names, 211 files written and then compared | All matching. |
| A bucket taken over from another device; a conversion from 2-of-4 to 2-of-3 with a bucket | Passed in tests that run the real engine in one process. Neither on the test network. |
| The whole test suite with the race detector | Passed, 40 packages, none skipped. |

**Changed since the second build, and so not tried:** entry version 2 in
place of an optional field; a bucket folded when it is made; a tail that is
never longer than its hard limit; a taking over that is folded; a setting
back that keeps what it replaced; the roots in pages; the commands. Entry
version 2 and the roots in pages have been built and tried since, in step 2,
and the rest in step 3.

**Not tried at all:** a storage server off during writes; a current rclone;
clients on Windows and macOS; a bucket of 100,000 keys or more; memory
bounded at that size; a second real device. None of these was tried in
step 3's build either: they are its exit, with released binaries, and
"The exit of step 3, as tried" has what came of them.

## Limits, said plainly

- **It is slow per object.** A third of a second for a small one on the
  test network, and a large one sends n over k times its size up the line.
  Tools that pack small files into large ones, as restic does, suit it.
  Tools that store millions of small objects do not.
- **Sustained small writes wait.** A fold takes seconds, and the tail holds
  about 150 to 300 changes. More small changes than that per fold, for
  long, and writes wait for folds.
- **A folder with very many keys is read whole.** It is stored in pages,
  so a change writes the page it is in and no longer the folder ("Listings
  in pages, as built"). The first use of the folder after a start still
  reads every page, 32 at a time, and the folder is in memory whole
  while it is in use. Up to 3.0.76, and on a device that does not write
  pages yet, a folder is one listing of about 200 bytes per key, written
  again by every fold that touched it.
- **Small objects cost more than they hold.** What a fold replaces is
  deleted data, and counts against the member's allocation as long as any
  deleted data does: 37 to 44 days. With a folder as one listing that used
  an allocation of 1 GB up with 58,531 objects of 11 bytes ("The exit of
  step 3, as tried"). In pages the same objects cost about 400 bytes
  of allocation each where they cost 7 kB, which is still far more than 11
  bytes: every fold writes a page for each folder it changed, the listings
  above it and the index.
- **A device is meant to have a few buckets.** Each adds up to about thirty
  snapshot records to the index, which every fold and every backup writes
  again.
- **A name is an object or a folder.** See above.
- **One device keeps a bucket.** Another device of the member reads it
  through `restore`, takes a copy, or attaches to it and writes through
  the device that keeps it (RFC 0004).
- **Deleted space comes back after 30 to 44 days**, or after the lock's
  days.
- **History is by the hour and the day**, and for the days set. It is not a
  version of every write. From 3.0.88 there is, for an hour, the state of
  the moment before a key was taken away, and from 3.0.89 for a day
  (RFC 0005).
- **No interface without the network.** A laptop that is offline lists its
  buckets and writes nothing.
- **Loopback only, one key pair.** A NAS that should take backups from
  machines that cannot run the agent waits for the LAN step. Machines
  that run it attach to a bucket the NAS keeps (RFC 0004).
- **The machine's clock matters.** A request more than 15 minutes off is
  refused. This stopped the trial once, on a virtual machine whose clock
  had fallen behind.
- **A cleanup still refuses to delete more than half** of what a member
  holds without `--force`. Deleting one very large bucket can meet that,
  about a week later, when the bucket's history has let go of it. `s3
  status` and the page then say that `backup cleanup --force` is needed.

## Alternatives considered

| Alternative | Why not |
| --- | --- |
| Publish a snapshot for every change | A change would cost the path of listings up to the top, the index and the root: several seconds and four objects or more. |
| The first build: all changes in the root, a fold every five minutes | Measured above. The root must stay small, and a fold must not stop the writes. |
| A flat index of keys in place of a tree | Nothing that exists could read it. Restore, cleanup, conversion and the restore test would each need a second way through the data, and a bucket written out by `restore` would not be a folder its tool can read. |
| A root for each bucket | A server takes a root only from the device it names. It would change every storage server, and multiply what the roots message carries. |
| A new field in the root | Strict decoding locks older agents out of the root, and a backup run on one of them would publish an empty list of snapshots. |
| "OK" once the bytes are on the device, upload afterwards | Fast, and it tells a backup tool its data is safe while it sits on the disk it is meant to protect. The second decision rules it out. |
| An S3 server library, or an SDK | The part of the protocol that is needed is small, and the module stays one static binary without cgo and with nothing new to trust. |
| SFTP, WebDAV or a mount | Retired with RedundaNet 2, for people and not for tools. Backup tools share S3. |
| A backend of our own inside restic or rclone | One tool each, in their repositories and on their schedule. S3 reaches both and the next ones. |
| The interface on a hub or a storage server, for others to use | The member's keys would sit on someone else's machine. Hosts see only ciphertext; that stays. |

## The steps, in order

Each ends with something that runs.

The maintainer closed this document on 22 December 2026, as it stands.
Steps 1 to 4 are built and released. Of the exit of step 3, Windows was
not tried. Step 5 was not waited for. What step 6 lists is not planned:
each would be a decision and a document of its own. A bucket shared by a
member's devices, which came after, is RFC 0004.

1. **One writer of the root.** `internal/head`, with a backup run and a
   conversion publishing through it, and a hard rule in `CLAUDE.md`: only
   `internal/head` writes a device's root, and every root it writes carries
   the note. No format changes and nothing new travels. Exit: the gate on
   the three systems; in a test, a backup run and a conversion that publish
   at the same moment both keep their work; on a test network, a note that
   another build wrote is still in the root after a backup run, a
   conversion and a restart; then the release on every device of the live
   network, with a scheduled backup and a restore test passed on each.
2. **Every device reads it.** The second release above, with its docs.
   Exit: on a test network the cleanup counts what a note names; a member
   with forty devices and full notes reads its roots, and a storage server
   on the release before is asked the old way; a device on a release
   before this one refuses its cleanup beside a bucket that a trial build
   made, and deletes nothing.
3. **The interface, by command.** `internal/s3`, the `s3` commands, a page
   `docs/s3.md` and the changes to the CLI, backups, configuration and
   security pages, and three more hard rules: loopback only; "OK" only
   when the network holds the change; no bucket name or key on the status
   page or in the bundle. Planned for the early channel; released on the
   stable one, in 3.0.67. Exit, with
   released binaries on a test network: the restic and rclone cycles above
   with current versions, from Linux, macOS and Windows; everything under
   "not tried" tried; the agent killed in the middle of each kind of
   change. Tried on 21 December 2026, all but Windows, and the largest
   bucket stopped short of 100,000 keys.
4. **The page.** Buckets on the agent's page in its ten languages: what
   each holds, the key pair, history, a copy, setting back, and the word
   when a cleanup waits for `--force`. Exit: a member sets up restic from
   the page alone.
5. **The stable channel.** Planned for after the maintainer's own devices
   had run restic against the early release for four weeks with a weekly
   `restic check --read-data` and no failure. It was not waited for: the
   maintainer released step 3 on the stable channel on 18 December 2026.
6. **Later, each its own decision:** Kopia, after a trial of its own, and
   other tools after theirs; access from the LAN. Listings in pages stood
   here and were built when the exit of step 3 showed what a folder as one
   listing costs ("Listings in pages, as built").

## Step 1 as built

Merged on 18 December 2026 and released the same day, in 3.0.65.

- **`internal/head`** has two calls. `Read` gives the device's index as the
  storage servers hold it. `Publish` takes a change as a function: under
  one lock it reads the root, applies the function to the index the root
  names, stores the index and writes the root, with the note of the root
  before. A change that changes nothing writes nothing.
- **It reads the root for every change.** Version 2 of this document had it
  read once and hold the index. That is for the interface, in step 3. For a
  backup run and a conversion one more reading costs a second, and this
  release then differs from the one before by as little as can be.
- **A backup run and a conversion** read through it and publish through it,
  and their own code for the root is gone. The agent makes one head where
  it starts its jobs. A test reads the module's sources and fails when a
  package other than the head, the engine and the share protocol calls
  `PutRoot`.
- **A fault of the released agent is closed.** A backup run and a
  conversion may overlap, and each published the list of snapshots it had
  read when it began. The new test of that overlap, run against the code
  of 3.0.63, fails: the snapshot a backup run published during a
  conversion is gone from the index after the conversion's next root.
- **Nothing is published over a root that does not open**, by a backup run
  or a conversion. The run stops before it stores anything and says so.

Tried:

- The gate, with the race detector: 40 packages, none failed.
- In tests with the engine's fake: 24 changes made at the same moment are
  all kept; the note is carried, by a head made later too; nothing is
  written on an unsure reading, over a root that does not open, or by a
  change that fails.
- In a test on the real engine, in one process: a backup run published in
  the middle of a conversion from 2-of-4 to 2-of-3 is kept, both converted
  snapshots are under the new encoding, the note is in the last root, the
  next conversion converts what the third snapshot still held under the
  old encoding, and a restore reads it.
- On a test network, with a build of this branch: a trial build left a
  note of 417 bytes in the root, naming a bucket and an object that no
  snapshot named. After a backup run, a conversion run that walked 61
  snapshots and had nothing left to rewrite, a restart and a second backup
  run, the trial build read the same note, and the object back, byte for
  byte.

Not recorded here: the part of the exit that is on the live network.

## Step 2 as built

Merged on 18 December 2026 and released the same day, in 3.0.66.

- **Entry version 2.** A listing has version 1 or version 2. Version 2 is
  version 1 plus one field on the entry of a file, `object`: the ETag, the
  time it was stored, the content type, the standard headers by their
  names, and the member's own headers. A header that S3 gains later goes
  in by its name, so the record keeps its fields. Refused, when a listing
  is written and when it is read: version 1 with the field, version 2 with
  the field on a folder or a link, and any other version, with the words
  that a newer agent wrote the listing. A backup's listing encodes as it
  did, byte for byte, and a known answer pins both versions.
- **Nothing writes version 2 yet.** A conversion that stores a listing
  again keeps its version.
- **Sets named `s3:`.** Retention keeps every snapshot of such a set.
  `backup add` refuses a new set with such a name; one that exists is still
  backed up, and the log says at each start that its snapshots are no
  longer thinned. The set `s3:.uploads` is left out of `restore list` and
  of the page. The snapshot a backup run compares with, and the one a
  restore test samples, is a backup's.
- **The tail's form**, in `internal/tail`. A note is the prefix `s3t1:`
  and, in base64, the deflated deterministic CBOR of a list of records. A
  record has the operation, the bucket, the key, the time, the id of an
  upload, the number of a part, flags, and one entry of a listing.
  Whatever a change names is in that entry: the capability and the chunks
  of a file are objects, the capability of a folder is a listing to walk.
  So a change of one object, a copy of a folder and a change too large for
  the tail (stored as a listing of one entry, which the record names as a
  folder) have one form, and a new kind of change is a new word and not a
  new form. The operation's word and the flags are the interface's: this
  step carries them and does not read them.
- **A note is read strictly.** An unknown field, bytes after the list,
  another prefix, `s3t2:` too, are errors, never an empty tail. An empty
  note names nothing. A known answer pins the encoding.
- **The cleanup** reads the note of every root, for every device of the
  member: it counts the objects and walks the listings. A note it does not
  read stops the run before anything is listed or deleted, and the error
  names the device. An object reached first as the bytes of a file is
  still walked when a listing names it as a folder.
- **The roots in pages.** The request for a member's roots has two new
  fields: that the asker reads pages, and the device to go on after. A
  server answers pages of at most 512 KiB of roots, never fewer than one
  root, in the order of the devices' keys, and says whether more follow.
  An asker that does not set the first field is answered as before. A
  server of a release before does not see the fields, because a message of
  the protocol is read without refusing what it does not know, and answers
  with every root at once: there is no second request and nothing to fall
  back from. A client gives all the roots of a server or an error, and
  pages that do not move on are an error.
- **Not in this step:** anything that writes a note, and the restore
  test's pass through the buckets, which compares with an ETag that only
  the interface writes. A conversion converts what the snapshots name:
  what only a note names waits for the fold and the conversion run after
  it.

Tried:

- The gate, with the race detector: 41 packages, none failed. Five tests
  are skipped, the five that were before, each behind a variable of the
  environment.
- In tests: both versions of a listing against their known answers; a
  device with thirty states of a bucket and the uploads' set, through a
  backup run with a retention of one day, a restore of the bucket as a
  folder, a restore test and a cleanup; a conversion from 2-of-4 to 2-of-3
  of a bucket, its listings still version 2 and its restore the same; a
  cleanup that counts what its own and another device's notes name, takes
  a delete token away from such an object, and deletes it once no note
  names it; a cleanup that deletes nothing beside each of six notes it
  does not read.
- Forty devices of one member, each root with a note of 32 KiB, 1.3 MiB on
  every server: read whole, in three requests to a server, in a test that
  runs the real engine, hub and transport in one process. An asker of the
  release before is answered in one message when the roots fit one, and
  fails as it did when they do not. A server that answers as the release
  before does is asked once.
- On a test network, with a build of this branch and a hook made for the
  trial that wrote what the interface will write: a bucket's snapshot of
  three listings of version 2 and one object, and a note of 295 bytes that
  names one more object. The cleanup's reachable set went from 635 to 640
  objects, and its log counted the one object that only the note names.
  `restore list`, `browse` and `start` read the bucket, and the file
  written out had the SHA-256 of what was stored. A backup run left the
  snapshot and the note as they were.
- There the four storage servers ran the release before, 3.0.64, and were
  asked with the new request: four of four answered.
- There, the released 3.0.64 on the same device, beside that bucket: it
  listed the snapshot, could not browse it ("directory entry version 2 is
  not 1"), and its cleanup, as a dry run and as a real one, stopped with
  "nothing deleted".

Not tried on the test network: the forty devices. Forty such roots there
would stop the released agent of that member from reading its roots at
all, which is what this step is for and why it is released before the
interface.

## Step 3 as built

Built on 18 December 2026, on 3.0.66, and released the same day in 3.0.67,
on the stable channel at the maintainer's decision and not on the early one
first, as steps 3 and 5 had planned. The exit was tried three days later
with the released binaries, and is the section after this one.

- **`internal/s3`** is the interface: the requests and their signatures,
  the tail and its fold, uploads in parts, history, a copy, a setting back
  and a taking over, the restore test's pass, and the service that keeps
  the setting, opens the port and answers the commands. The setting, the
  address, the key pair and each bucket's history days are in `s3.json`
  in the data directory, for the owner alone.
- **`internal/head` holds the root for it.** While the interface is on,
  the head reads the root once and keeps it; every change of the
  interface, every fold and every backup run or conversion of the device
  is a change to that one index, made one after the other, and a root
  that gains a snapshot loses from its note what the snapshot now holds,
  in the same write. No other package writes a root, as before.
- **The commands** are those of the table above, over the local API,
  which has no request that changes state by GET.
- **A restore test reads the buckets** on a quarter of its time, and a
  device with buckets and no backup set is tested by that pass alone.
- **Three hard rules** are in `CLAUDE.md`, and the page `docs/s3.md` with
  the changes to the other pages.

What the design did not say, and the build decided:

- **`s3 on` looks at the binary the agent kept from before its last
  update.** A device put back to an agent older than 3.0.66 would not read
  its buckets' listings and would thin their history by the backup's
  retention. So `on` refuses while `redundanet.old` is older than 3.0.66
  or does not say what it is, names the file, and writes no setting. A
  device installed at 3.0.66 or later never has such a file.
- **A long entry is wrapped.** The record of a change carries the entry
  of its object. An entry over 1 KiB, which is an object of many chunks or
  with much metadata, is stored as a listing of one entry, and the record
  names that listing. The tail's form did not change: 3.0.66 counts what
  such a record names as it counts any listing, and a test reads the note
  with the code of step 2.
- **Metadata is bounded.** More than 2 KB of the user's metadata, or 8 KB
  of the headers that are kept, is `400 MetadataTooLarge`, before the body
  is read.
- **What a setting back replaces is kept in a set of its own,**
  `s3:.kept.NAME`, for the bucket's history days. The bucket is folded
  before the change, so that what it was is a snapshot, and after it,
  before the command is answered, so that `history` shows both at once.
- **A state being pointed at is pinned.** A copy or a setting back of an
  earlier state names a tree that only that state's snapshot names. The
  fold before a setting back thinned that very snapshot out when it was
  the older one of its hour, and until the next root nothing named the
  tree: a cleanup of another device at that moment could have taken it.
  The first run on the test network showed it. Now the state stays in the
  index until the change that names its tree is in a root, and a test runs
  another device's cleanup after every root of a setting back and a copy.
- **`s3 off` folds; a stop of the agent does not.** The interface may
  stay off, and then the snapshots hold everything. When that fold cannot
  be made, the interface is off all the same and the root goes on
  carrying what waits, through backup runs, until it is on again.
- **History days are the device's.** They are in `s3.json` and are not
  taken over with a bucket: the new bucket has 7 until it is told.
- **The allocation is asked for a new object and a new upload in parts,**
  not for each part, a copy or a delete. The answer is kept for five
  minutes.

Tried:

- The gate, with the race detector: 42 packages, none failed. Five tests
  are skipped, the five that were before, each behind a variable of the
  environment.
- In tests on the engine's fake, 43 new ones: the requests and their
  answers, signatures against known answers, bodies sent in chunks; a
  tail that never passes 32 KiB, with a storage that fails in the middle;
  a bucket folded when it is made; changes that go on during a fold;
  uploads in parts through a fold and a restart; listings read as they
  are needed; history by hour and by day; a copy, a setting back, a
  taking over; a conversion from 2-of-4 to 2-of-3 with a bucket; a backup
  run and a bucket in one root; the cleanup beside every state of it; the
  interface on, off and on again, with a fold that cannot be made; every
  address that is not loopback refused; a log read at its most talkative
  after every kind of request and failure, with no bucket and no key in
  it. The tests of `internal/s3` and `internal/head` pass on one processor
  and on four.
- On a test network of four storage servers at 2-of-4, with a build of
  this branch on a virtual machine, restic 0.18.1 and rclone 1.60.1:

| What | Result |
| --- | --- |
| Off, on, where it listens | Off after the install, no port. Beside a kept binary of 3.0.65, `on` refused and named the file. `0.0.0.0` and the machine's own address refused. On: the port on loopback only, the setting for the owner alone. The bucket of the second trial build, 11 keys and 60 MB, was read. |
| restic: init, backup of 319 files and 28.7 MiB, check with every pack read, restore, second backup, forget and prune, check | All passed, the restore identical. Init 6 s, backup 55 s, check 34 s, restore 25 s, second backup 7 s. |
| rclone: 319 files | Up in 44 s. Check: 319 matching. A second sync sends nothing. Back in 41 s, identical. |
| The agent killed with 34 changes only in the tail | All there after the start. |
| Killed in the middle of one upload of 30 MB | The object is not there, as for any upload that was not answered. Sent again in 93 s, the same SHA-256. |
| Killed in the middle of an upload in parts | The open upload was read from the tail at the start; rclone ended it and sent the file again in 41 s, the same SHA-256. |
| A stop with changes waiting | 0.02 s. Nothing folded, nothing lost. |
| A copy of restic's bucket | 4 s. restic checked the copy with every pack read. |
| 50 deletes, then a setting back to the state of that hour | 3.4 s. The 300 files were back, and `history` showed at once the state and what the bucket was when it was set back. A copy of what it was: 0.1 s, the 250 files. |
| A backup run beside the buckets | Published, and the change that waited was kept. |
| A restore test | Its pass read 27 objects of 4 buckets, 181 MB, all as stored, beside the 47 files of the backup sets. |
| A new key pair | The old one was refused at once. |
| `s3 off` with 3 changes waiting | Folded in 2.4 s; none waited at the next `on`. |
| The log of it all | No line of the interface named a bucket or a key. |
| The released 3.0.66 on that device afterwards | Listed the buckets, browsed one, and its cleanup, as a dry run, would delete nothing. |

Not tried, which is the exit of this step and needs released binaries:
clients on macOS and Windows; a current rclone; a storage server off
during writes; a bucket of 100,000 keys or more, and memory at that size;
a second real device, and a taking over on the test network; the agent
killed in the middle of a fold, a copy, a setting back and the deletion
of a bucket.

## The exit of step 3, as tried

Tried on 21 December 2026 with the released 3.0.76 and nothing else: on two
Linux virtual machines the agent as its own updater had installed it, and
on a Mac (macOS 27.2, Apple silicon) the released binary with a data
directory of its own. One device used the test network of four storage
servers at 2-of-4. The tests that need two devices of one member used a
second test network, three storage servers at 1-of-2, with a member made
for the trial.

| What | Result |
| --- | --- |
| restic 0.18.1 on Linux: init, backup of 319 files and 26.9 MiB, check with every pack read, restore, second backup, forget and prune, check | All passed, the restore identical. Init 4 s, backup 88 s, check 7 s, restore 6 s, second backup 11 s, check 12 s. |
| rclone 1.60.1 on Linux: 319 files | Up in 77 s. Check: 319 matching. A second sync sends nothing. Back in 9 s, identical. |
| The same two cycles with the current tools, restic 0.20.0 and rclone 1.76.1, on Linux and on macOS: 91 files, 10 MiB | All passed on both, restores and copies back identical. Names with spaces, `+`, `&` and letters outside ASCII came back as they went. |
| One of the four storage servers stopped for five minutes: a restic backup, 20 small writes and an rclone copy of 110 files, then a check with every pack read and a restore, the server still off | Every write was told OK, and the restore was identical. The copy took 114 s, about twice what it takes with four servers. With the server back, the check and the restore passed again. The shares that server missed, of about 22 objects, are a repair's to fill in: a hub leaves an object that never had all its shares alone for 24 hours, so this was not seen. |
| Killed in a fold: four times 0.3 to 0.7 s into one of about a second, twice just after one began by itself in a burst of 480 writes from 8 writers, four times just after one | 1,271 keys had been told OK, and all were there after every start. Killed inside a fold, the changes still waited in the root, up to 230 of them and 16.6 KiB, and were folded later. 4 keys were there that had not been told OK: written, the answer lost with the agent. |
| Killed in `s3 off`, which folds | The interface came back off when the setting had been written, on when it had not. The changes were in the root either way. |
| Killed in a copy, 13 times, 0.05 to 1 s in | 9 times there was no copy, 4 times the whole copy, which restic checked. Twice of those the command was cut off and the copy was there. The bucket it was copied from was untouched each time. |
| Killed in a setting back, 11 times, 0.2 to 2.1 s in | 4 times the bucket was what it had been. 7 times it was what it was set back to: 6 times the command had answered before the kill, once it was cut off. Whole each time: 310 or 320 keys, compared name by name and size by size. |
| Killed while a bucket of 120 keys was emptied and deleted, twice; killed in the request that deletes an empty bucket, three times | The bucket was there with 88 and with 43 keys, and the same deletion again ended it. The empty bucket was gone each time. |
| Killed in one upload of 12 MB, and in the same upload in parts | The object was not there. Sent again, the same SHA-256. The upload in parts that was begun stays open, and `s3 status` counts it. |
| A second device of the member | It listed the first device's buckets from the servers' roots. RedundaNet's own restore wrote restic's bucket out there; restic checked the folder with every pack read and restored 88 files, identical. Its cleanup, as a dry run, found 98 of the member's 100 objects reachable. |
| A taking over: the first device killed for good with 91 changes, 16 KiB, waiting in its root | The second device took both buckets over, in 1.8 and 1.6 s. restic there found both snapshots, checked every pack and restored 89 files, identical. The other bucket had its 85 keys, the 5 written last among them. A backup, a prune and a check from the second device passed, and its cleanup would delete nothing the buckets name. |
| A bucket of 100,000 keys: files of 11 bytes in 100 folders of 1,000, sent by rclone 32 at a time | **Stopped at 58,531 keys** after 27 minutes, with `403 QuotaExceeded`: the test member's allocation of 1 GB was used up, by listings and not by the keys, which hold 644 kB. Every key that was stored compared equal to its file. A listing of all of them took 0.9 s. A fold took 3 s on average in the first third of the run and 7 s in the last, 17 s at most. |
| Memory with that bucket | 32 MB before, up to 193 MB while it was written, 144 MB after. After a restart: 30 MB, the buckets answered in 5 s, the first listing of every key 3.7 s, 100 MB after it. |
| The log of the interface on the Mac | No line named a bucket or a key. |

**What used the allocation up.** A fold writes again the listing of every
folder it changed, and of the folders above them. The listing it replaces
is named by nothing, unless it is the hour's last, and is then deleted
data like any other: it counts until a cleanup may delete it and the
storage servers have purged it. rclone filled many folders side by side.
The folds of the run's last 19 minutes, 155 of them, wrote 2,792 listings
of 263 MB: 18 listings and 1.7 MB a fold, a listing of 1,000 keys being
196 kB. With 242 folds in the whole run that is about 0.4 GB, or 7 kB of
allocation for a key of 11 bytes, held for 37 to 44 days. The device's
cleanup, as a dry run, counted 4,547 objects that nothing names among the
5,806 the member holds. restic's cycles on the same device cost nothing of
the kind: a few large packs, spread over folders. "Listings in pages, as
built" is what was done about it.

Not tried: Windows, left open at the maintainer's decision, where the
tests of `internal/s3` run in CI and no tool has stored through the
interface; a bucket of 100,000 keys to its end, which the test member's
allocation did not allow with a folder as one listing, and which was
tried again in pages ("Listings in pages, as built"); the two-device
tests at 2-of-4.

Seen on the way, and not changed here: `backup cleanup --dry-run` prints
"would be deleted: 0" whatever it found. That number counts the deletions
the servers accepted, and a dry run asks for none. The number to read is
"garbage".

## Step 4 as built

Built on 18 and 19 December 2026, on 3.0.67, and released in 3.0.68.

- **A view of the page**, `S3` in its menu on a device that has the
  interface (`s3view.go` in `internal/api`, the template beside the other
  views, the texts in the ten dictionaries). It adds no route: reading is
  a GET of the view, which asks the interface for its status and, for one
  bucket, its history, and every change is one of the page's forms with
  the session's token, as for a backup set. The view of one bucket is the
  same view with `?bucket=NAME`; a form on it returns to it, and to
  nothing whose name is not a bucket's.
- **What it shows**: the interface on or off with its address, and why it
  is on and no port is open when that is so; the buckets with their
  objects, bytes, last change and history days, and the number of changes
  that wait for a fold, worded as changes not yet in the history; one
  bucket with its history days, its states newest first, a copy and a
  set-back; and the word when a cleanup waits for `--force`, with the
  command, which on a storage node is the node's.
- **The key pair is in no page that is merely read.** A form asks for it
  (`Show the key pair`, `New key pair`, or the form that turns the
  interface on, as the command prints the pair when it does), and the one
  page read after that form shows it, with the lines that set up restic
  and rclone filled in. A second read shows none of it. The page's own
  refresh neither shows it nor uses the asking up, and the pair is read
  from the settings when the page is drawn: no copy of it waits in the
  server between the form and the page.
- **The lines for the tools** are in the shell of the system the agent
  runs on (PowerShell on Windows), and rclone's is written `key=value`.

Decided here, beyond the plan:

- **A secret key does not begin with a hyphen.** A key pair's secret is 30
  random bytes in the URL alphabet of base64, and one in 64 of those
  3.0.67 made begins with a hyphen. rclone 1.60.1, given such a key as a
  word of its own (`secret_access_key VALUE`, as the docs wrote the line),
  stops with `unknown shorthand flag`. A new key is drawn again until it
  begins otherwise, the page and the docs write rclone's line with `=`,
  and `key --new` replaces a key of the old kind.
- **Taking over a bucket of another device stays a command.** It is not in
  the plan's list for the page, and it wants a device's key typed in.
- **A deleted bucket is not in the list.** Its view is still at its
  address while it has states, says that the bucket was deleted, and a
  set-back from it brings the bucket back.
- **The page says "changes not yet in the history"**, and does not show
  the tail's bytes or the uploads in parts that are open: `s3 status`
  does.

Tried on a test network, with the branch's build in place of the released
agent of a Linux client and curl with a cookie jar as the browser: the
view off, the refusal of an address that is not loopback, of a form
without the token, from another origin and without a session; turned on
from the page; restic 0.18.1 `init`, a backup, `check --read-data` and a
restore that was identical, with nothing but the two lines the page gave;
rclone 1.60.1 with the page's line; from a bucket's view, more history
days, a copy of the bucket as it is, a set-back that took a backup away
(restic saw two snapshots where there were three, and `check --read-data`
passed), a set-back to what that one had replaced (three again, restore
identical), and a deleted bucket set back; a new key pair, after which
restic with the old one was not let in; turned off from the page; and the agent's log, which
named no bucket and no key. The view itself was looked at in a browser
with made-up data, at desktop width and narrowed to a phone's.

Not tried: the view in a browser on a device with real buckets; Windows,
where the PowerShell line is checked as text only; the page of a storage
node over an SSH tunnel; a cleanup that really waits (the word is shown
from a made-up status in the tests); the nine translations were not read
by speakers of those languages.

One thing the trial showed about history, which the page does not change:
states of the same hour are thinned to the last, so within the hour a
backup was made in, the state from before it is there to go back to only
until the next fold. A copy made from the page keeps a state for as long
as the copy is kept.

## Listings in pages, as built

Built on 21 December 2026, on 3.0.76, because of what the exit of step 3
showed: a folder was one listing, every fold that touched it wrote it
again whole, and what it replaced counted against the allocation for
weeks.

- **A folder with many names is stored in pages.** A listing has a third
  entry version, 3: a listing of pages, with nothing but pages in it. A
  page names another listing, the last name in it and how many entries it
  holds. That listing is of version 1 or 2, as a folder with few names has
  alone, or a listing of pages again. A folder that fits one page is one
  listing, byte for byte what it was, so a small folder, a backup and
  every bucket there is are as they were.
- **A change writes the page it is in**, and the listings of pages above
  it: for a folder of 1,000 keys, a page of about 64 entries and a listing
  of about 16 pages, where it was a listing of 1,000 entries.
- **Where the pages are cut is the writer's affair.** A reader holds a
  page to what the listing above it says: the name it ends with and the
  number of its entries. It holds the pages of a level to one kind and one
  version, the names to their order across the pages, the depth to 16
  listings of pages, and the folder to the 16 million names one listing
  has room for. It does not ask where the cuts are, so they can be moved
  without a new version. This writer cuts by the names themselves: a name
  ends a page when the first 6 bits of its SHA-256 are zero, which is one
  name in 64, and a page has 256 names at most. A listing of pages is cut
  the same way on 12 bits of the name each page ends with, the one above
  it on 18. So the same names give the same pages whatever order they
  came in, a name that comes or goes changes the page it is in and no
  other, and a fold that makes a page again makes the same bytes. A test
  with known answers pins the cuts.
- **A page is stored packed**: deflated, behind the mark `rnz1:`. An
  entry is mostly the names of its fields and words the next entry has
  too, and a packed page is about a quarter of it. The listing that stands
  for the folder is not packed, so that an agent from before the pages
  meets a listing whose version it can say. A listing is read in either
  form wherever it is met. A packed one inflates to 64 MiB at most, and
  bytes after it are an error.
- **A fold stores a page only when the bucket does not name it already.**
  The gateway knows the listings each folder is stored as by the SHA-256
  of their bytes, from reading the folder or from the fold that wrote it.
  A page that a fold stored and whose root was not confirmed is not among
  them: nothing names it, and a cleanup may take it.
- **Everything that reads a folder reads pages** (`Unpaged` in
  `internal/snapshot`): the interface, `restore` and the page's restore
  view, the restore test, and the cleanup, which walks a page as it walks
  a folder. A conversion stores every page again under the new encoding,
  packed as it found it. A folder is listed whole or not at all: a page
  the servers do not give is the folder that does not list, the cleanup
  stops at it and deletes nothing, and a restore names the folder among
  its exceptions.
- **What is wrong with a page is said by its number.** The name a page
  ends with is a key, and the log names none.
- **What stays one listing:** a folder that fits one page; the top
  listing of a bucket's snapshot, which has one entry; the list of
  uploads in progress; a change that travels as a listing of one entry. A backup run writes each folder as one listing
  too. It writes a folder once a run and not once a change, so it gains
  less, and it is a decision of its own. Every agent reads a backup's
  folder from pages all the same.

**The order of release.** Every agent from 3.0.77 reads pages. A device
writes them when the earlier agent its updater keeps beside it reads them
too, or when it keeps none (`pagesGuard`, beside the guard of the
interface, which asks that binary the same way). So a device that updates
to 3.0.77 goes on storing a folder as one listing, and begins with pages
at its next update; a device installed at 3.0.77 or later begins at once.
A device that may not write pages reads them, and stores such a folder as
one listing again at its next change to it. An agent from before 3.0.77 on
another device of the member stops its cleanup at a folder in pages, with
nothing deleted, and cannot browse or restore that folder until it has
updated itself: the safe side, as with entry version 2. Nothing is
converted: a folder that is one listing becomes pages at the first fold
that changes it on a device that writes them.

**Measured.** In process, over the engine's fake: 20,000 keys of 11 bytes
in 20 folders of 1,000, written 16 folders at a time. The 93 folds stored
126.7 MB of listings with a folder as one listing and 6.6 MB in pages,
6,334 bytes a key against 328, in 3,000 listings where there were 1,441.

**On a test network.** The same day, with a build of this change on a
Linux device of a test network that is 1-of-2 over three storage servers,
and the bucket the exit of step 3 did not finish: 100,000 keys of 11
bytes in 100 folders of 1,000, sent by rclone 1.76.1 32 at a time.

| What was tried | What happened |
| --- | --- |
| The 100,000 keys | **All stored**, in 23 min 55 s, about 70 keys a second, with no warning and no error in the agent's log. 427 folds stored 15,053 listings of 30.1 MB together and found 53,930 pages stored already: 301 bytes of listing a key, where the first run wrote about 7 kB. At 58,404 keys, where the first run had stopped: 16.8 MB of listings in 245 folds, where it was about 0.4 GB in 242. |
| What the storage servers hold for it | 81.0 MB of shares written during the run, in 31,002 share files. As an allocation counts them that is 40.5 MB, 405 bytes a key, with each share's own overhead, the index and the roots in it. (This row first said 91.8 MB and 459 bytes: that measure had also counted the growth of the storage servers' own index files, which no allocation counts.) |
| The bucket read | Every key listed in 1.0 s, and in 1.3 s after a restart, from the listings the device keeps on its disk. `rclone check` against the source: 100,000 matching, no difference. A key read, one written, one deleted. |
| The first listing with no listing on the device's disk | 1,908 listings from the network: 70 s with 8 pages read at a time, 38 s with 32, which is what `Unpaged` reads now. |
| RedundaNet's own restore of the bucket | 100,000 files in 101 folders, the source but for the key the test had written and the one it had deleted. |
| The device's cleanup, as a dry run | Walked the three roots through the pages: 2,097 objects reachable, and 13,591 that nothing names among the 15,688 the member holds. |
| Memory | 29 MB before, 244 MB when the last key was written. After a restart 31 MB, and 161 MB after the first listing of every key. |
| The buckets from before, their folders one listing each | Read as they were. A key added to a folder of 80 names: the folder is in pages after the fold. restic 0.20.0 on its repository of before: a backup, `check --read-data` over 8 packs and a restore, every file identical. |
| The agent killed 8 times while 8 writers sent keys into four folders | 668 keys were told OK and 668 are there, with 25 more that were stored and not answered. 200 read back: none differs. The folders grew to about 170 keys each, in pages. |
| The released 3.0.76 on another device of the member | Lists the snapshots and browses a folder that is one listing. Of a folder in pages it says "snapshot: directory entry version 3 is not 1 or 2: an agent newer than this one wrote the listing", and its cleanup stops there with nothing deleted. |
| The device put back to the released 3.0.76 | The interface starts and shows the buckets. A request into a folder in pages is answered `503 ServiceUnavailable` with that sentence; a folder that is one listing and restic's repository answer as before. Forward again, everything is as it was left: 100,000 keys, restic's `check --read-data` clean. |
| The released 3.0.76 kept beside the build as `redundanet.old` | The log says that the interface stores a folder as one listing until the next update, and why. A key added to the folder of 81 names: the fold stores the folder as one listing, and the device put back to 3.0.76 lists it and reads the key. With no agent kept beside the build, the next change stores the folder in pages again. |

The fold stores more listings than it did, each much smaller: about 35 a
fold where it was 18, of 2 kB each on average where a listing of 1,000
keys is 196 kB. Not tried: a folder of 100,000 keys or more held
directly, macOS and Windows with this build, a conversion on a network.

**What is left.** A fold still writes a page for each folder it changed,
the listings above it and the index, and what it replaced still counts
for 37 to 44 days: small objects cost more than they hold, by less. A
folder is read whole and kept in memory whole. A folder of one page and
the listings of pages are not packed. A backup's folders are one listing
each.

## What this changes in RFC 0001

Version 5 of RFC 0001 carries each of these.

- The root record carries a note, as the code's has since the engine was
  built; RFC 0001 does not list it. The note gains its first use.
- "Single writer" becomes code on the device too: one package writes the
  root.
- The index is written by a fold as well as by a backup.
- Directory entries gain version 2, for buckets only, and version 3, a
  listing of pages, which a page may be stored packed under.
- The restore test walks buckets by a pass of its own.
- `GetRoots` reads a member's roots in pages.
- The non-goals stand. An S3 interface for backup tools on the same machine
  is added to the functional requirements; SFTP and the mount stay
  retired.

## The questions of version 1, as decided

Version 1 ended with eight questions. The maintainer answered them on 18
December 2026, and the text above follows the answers.

| | Question | Decided |
| --- | --- | --- |
| 1 | Two releases, or one? | Three: the one writer of the root alone, then what every device must read, then the interface. A fault traces to one change, and going back is safe at every point. |
| 2 | The tail's limits | 16 and 32 KiB, with a member's roots answered in pages. The pages are on every storage server before the interface reaches the stable channel. |
| 3 | Entry version 2 for a bucket's listings, or an optional field in version 1? | Version 2. |
| 4 | The port | 4471, next to the local API's 4470. `--addr` sets another. |
| 5 | The commands | As in the table, with the interface a setting of the agent. `s3 keep` is gone: `s3 history BUCKET --days N` sets the days. |
| 6 | History | The last state of each hour for a day, then of each day for the days set. |
| 7 | The cleanup's half rule | Unchanged for buckets. `s3 status` and the page say when `backup cleanup --force` is needed. |
| 8 | The third tool | Kopia, after a trial of its own. It writes many small files, which is where this design is weakest, and it has not been tried here. Tools that run on a NAS wait for the LAN step. |

## Since this document was closed

Added on 26 December 2026, against the released agent 3.0.92. The interface
as this document designed it stands; these came after, each recorded where
it was designed.

- **A bucket shared by a member's devices** (3.0.78, the page in 3.0.79):
  one device keeps a bucket, and the member's other devices attach to it and
  write through that device ([RFC 0004](0004-shared-buckets.md)).
- **Kubernetes and seats** (3.0.80 to 3.0.86): a container image and a
  chart that back up a namespace with restic, a bucket that a device waits
  for and never makes (`--s3-attach`, `s3 ready`), identities made ahead for
  devices that come and go and hold no key of the member, a bucket lent with
  such a seat, a lending that only reads, and Velero and any labelled pod on
  seats ([RFC 0005](0005-devices-that-come-and-go.md),
  `docs/kubernetes.md`).
- **The state before a removal** (3.0.88, and kept for a day from 3.0.89):
  before a key is deleted or given other content, the keeping device makes
  an entry of what the bucket holds, in a hidden set of its own, whenever the
  key holds something no entry has. A removal whose entry cannot be made is
  refused.
- **A storage node that holds no key** (3.0.92) has no S3 interface: it has
  nothing to encrypt an object with
  ([RFC 0006](0006-a-storage-node-without-the-key.md)).

Still not built, and not planned: access from the LAN, S3's own versioning
and object lock, and a link to hand to someone else. Still not tried:
Windows, and Kopia as a tool of its own.
