# RFC 0001: RedundaNet 3

One binary on Windows, macOS and Linux, with a native storage engine.

- Status: Implemented, but for what "What is not built" lists below. Released as RedundaNet 3, 3.0.0 on 5 November 2026; this version describes the program as of 3.0.92
- Version: 5
- Date: 2026-12-26
- Author: Alessandro De Filippo
- Discussion: https://github.com/adefilippo83/redundanet/discussions/132
- Gates passed: [G0, the transport decision](0001-g0-decision.md)

---

## What this version is

Versions 1 to 4, of October and November 2026, were a plan. This one says
what was built from it, as of the released agent 3.0.92: every section below
is in the present where the program does what it says, and names what the
plan asked for and the program does not do. `docs/` is the reference for how
to use the program; this document is the reference for why it is made the way
it is. The plan as it was drafted is in the history of this file.

**What is not built.** Each is named again where its section is.

- The invite signed by an active member and the inviter's confirmation (F3).
  The manifest has a place for them; no command makes one.
- A schedule for the bandwidth caps, and the two classes inside a cap (F8).
- The page suggesting the phrase check (F16b); the check is a command.
- The hub's manifest mirror and its join endpoint (F22). The agent has both
  client sides; the hub of this repository answers neither.
- The guide for a new community (F23). `COMMUNITY.md` has its outline.
- The tray application.
- A key held in the OS keystore; a storage service that runs with nobody
  logged in on macOS and Windows.
- A reminder before a manifest's signature runs out of age.
- The pending set of a backup run in progress, which a cleanup that looks the
  other way stands in for.
- The pause of a backup set that is being restored into, and a check of free
  space before a restore.
- A way for a device to take over the snapshots of a retired one.
- The check of a storage disk by the identity of its volume and the
  platform's volume events. The marker on the disk is what decides.
- Requests without an owner refused (the third step of shares keyed by
  owner).
- Content-defined chunking; extended attributes, ACLs and ownership in a
  snapshot.

**What is built and not active, or never tried.** Windows signing and macOS
notarization are in the release workflow and wait for their secrets. The
Windows and the Intel Mac builds have not run on the live network, and no
measurement of a Raspberry Pi 4 is recorded. No second community runs a network on the
binary. The gates G1, G2 and G3 were not run as gates.

**What went another way.** The control plane ran alone for days, not for
months, and the engine was in the first stable release. RedundaNet 2 ended on
one day. The live network's descriptor is built into the binary. A join
request is an issue on GitHub. A storage node is a Linux system service that
one step as root installs.

**What came after, each in a document of its own.** A quorum of maintainers
([RFC 0002](0002-maintainer-quorum.md)), the S3 interface
([RFC 0003](0003-s3-interface.md)), a bucket shared by a member's devices
([RFC 0004](0004-shared-buckets.md)), seats and Kubernetes
([RFC 0005](0005-devices-that-come-and-go.md)), and a storage node that holds
no key ([RFC 0006](0006-a-storage-node-without-the-key.md)). Built with no
RFC of their own: the one-line installers, pairing by a code, several hubs,
the retention lock, signed statements and the reports made of them, the
Raspberry Pi image.

---

## Part 1: Product requirements

### Summary

RedundaNet 3 is one binary that turns a group of people who trust each other
into a backup service for each other, on Windows, macOS and Linux, with no
Docker and no container. A member installs it, keeps a disk online, and gets
space on everyone else's disks in proportion to what they contribute. Files
are encrypted on the member's own machine and spread with erasure coding, so
no single node, and no single member, can read or lose anyone's data.

What stayed from RedundaNet 2: the social contract (membership is a pull
request reviewed by people), the Git manifest as the source of truth,
client-side encryption, k-of-n erasure coding, the hub as a dumb relay plus a
public status page, and the GPL-3 licence that lets any community fork the
repository and run its own network.

What changed: Docker and tinc went away, replaced by an in-process userspace
mesh that needs no privileges; the Python runtime and the gpg binary went
away, replaced by a single static executable with its own keys; and
Tahoe-LAFS was replaced by a native storage engine that knows who owns each
share, so usage is measured by servers instead of self-reported and quotas
are bounded by servers instead of trusted, repair works without the owner,
and there is no lease crawler to break. The binary never embedded or talked
to Tahoe. Members moved to the engine by backing their folders up again, and
RedundaNet 2 ended on 13 November 2026.

The promise in one line: a storage community you join with a pull request, run
from one binary, that no company can take away.

### Problem

This is why RedundaNet 3 was built. RedundaNet 2 worked, with 10 nodes, 6
members, 263k objects and no file lost in 19 months, but only for people who
already ran Linux servers. Every pain point below was hit on its live
network, not imagined.

**For a member**

- Linux only, root required, Docker required. The three candidates who would
  have joined from a Mac or a Windows PC could not.
- Joining took a GPG key on a keyserver, a form, an issue, a bot PR and a
  merge, then a CLI with four commands. The identity step alone lost most
  non-technical people.
- Backup was a Samba share plus a sidecar on the node. A laptop user had
  nothing to point at a folder.
- Restore on a new machine depended on a capability string the member had to
  keep somewhere. Nobody had tested a restore from scratch.

**For the operator**

- Every outage of its last year came from the plumbing, not the storage: the
  tinc network namespace trap, the compose override silently dropped, the disk
  that mounted empty, Compose v1 on a new OS.
- Tahoe-LAFS upstream has been dormant since December 2024. Its SFTP frontend
  never closed sessions, its lease crawler crashed on every restart and nobody
  collected garbage from September to October 2026, its dependencies were
  pinned by hand after a pyOpenSSL release broke every container.
- Quotas were on trust because the storage server did not know whose share it
  held. A usage report 11 days old was the normal state of one member.
- Repair needed the owner's client. If a member was away for months, nobody
  could repair their objects.
- The hub was a rendezvous that had to see real IP addresses, which a proxied
  host cannot do, so the network needed two hubs of two different kinds.

**For a community that wanted its own network**

- The quickstart said fork the repo and edit the manifest, and that was true,
  but the result was a Linux fleet with a Docker stack to operate, not
  something a club hands to its members.

The common cause was that RedundaNet 2 was a deployment of three excellent but
unrelated programs (Tahoe, tinc, Docker) glued by Python. The glue was where
the failures lived, and the glue was what forbade other platforms.

### Goals and non-goals

**Goals**, each with where it stands.

1. One binary per platform (Windows x64, macOS arm64 and x64, Linux x64,
   arm64 and 32-bit ARM) that installs on a computer without administrator
   rights and runs as a user service. Met. A storage node is a Linux machine
   and a system service under a user of its own: one step as root installs
   it, and from then on it updates itself.
2. A member joins with the app: generate a key, write down a recovery phrase,
   submit a request, wait for a human to approve. No GPG, no CLI, no Git
   knowledge. Met, with one thing the plan did not say: the request is an
   issue on GitHub, so joining takes a GitHub account.
3. Back up folders from any device, restore them on any device with the
   recovery phrase and the network's public descriptor, and no other secret.
   Met.
4. Contribute a disk and receive an allocation in proportion, measured and
   bounded by the storage servers, not by trust. Met.
5. Durability that is measured and repaired by the network itself, including
   for members who are offline for months. Met.
6. Keep the trust model: client-side encryption, hosts see only ciphertext,
   membership decided by people, identity owned by the member, no central
   server that can read, admit or expel on its own. Met.
7. Keep the fork story and make it real: a community starts its own network
   with one manifest and one hub, documented end to end. The program does it
   and test networks run so; the guide is not written.
8. Migrate the live network without a flag day and without losing a file.
   Not met as written. RedundaNet 2 ended on one day, 13 November 2026, eight
   days after 3.0.0; a member who had not moved by then backs up again from
   their own disks (see Migration).

**Non-goals**

- Public or anonymous networks. Members are people vetted by people; the design
  assumes it.
- Mobile apps. A phone backs up through a desktop or a NAS node, if at all.
- Real-time sync between devices, shared folders, or multi-writer
  collaboration. This is backup, one writer per root. A bucket of the S3
  interface that a member's devices share (RFC 0004) is still kept by one
  device, which makes every change.
- A hosted service, billing, or any revenue path. Communities fund their own
  hubs.
- Reading RedundaNet 2 share files with the engine. Migration was by
  re-upload (see Migration).
- A native GUI toolkit. The interface is a local web page served by the
  agent. A tray application was left for later and is not built.
- The SFTP frontend and the FUSE mount of RedundaNet 2. They went with the
  old stack; restore and the local page replace them. Since then the agent
  answers the S3 protocol on loopback for backup tools (RFC 0003), which is
  not a mount and not for a person to work in.

### Users and jobs to be done

Three kinds of people use the product, and they want different things from it.

| User | Who they are | What they need to do | What success looks like |
| --- | --- | --- | --- |
| Member | Six people on the live network, mostly technical; the next ones are friends of members on Mac or Windows | Join, keep a node online, back up folders, restore on a new machine, see that their data is safe | Joined in a day, a first restorable snapshot after the first evening, a restore test that works, never thinks about it again |
| Community operator | The maintainer, who reviews and signs join requests | Run the hub, approve and remove members, watch the status page, roll out updates, handle the member whose node is misbehaving | An update that cannot strand a node, a page that tells the truth, a member removal that is one merge |
| Forker | A LUG, a cooperative, an office, a large family | Start a network of their own with their own rules and keep it running without the original maintainer | A manifest, a hub and a first member in one afternoon, following one guide |

The member is the one the binary is for. The operator and the forker are served
by the same binary in hub mode plus the repository as a template.

A member has two kinds of devices: a storage node that stays on (a Raspberry
Pi, a NAS, an old PC) and client devices that come and go (a laptop). Both are
the same member, and a member with only a laptop joins as a client without
contributing disk, at the allocation the manifest gives them. A storage node
paired from a computer holds no key to the member's backups (RFC 0006); one
that makes its own identity is both kinds at once.

### Principles

The six principles of RedundaNet 2 stay, worded as tests a design must pass.
Three were added by the move to a product.

1. **Nobody can read your data.** Encryption happens on the member's device; a
   storage host, a relay, the hub and the maintainer see ciphertext and opaque
   identifiers. Test: a complete copy of every server disk plus the hub reveals
   no file name and no content.
2. **Any node can die.** Erasure coding with k-of-n chosen by the community;
   the network repairs itself. Test: with n minus k servers down, every object
   is readable; when they come back or are replaced, the network returns to
   full placement without human action.
3. **No central authority.** Identity is a key the member generates;
   membership is a file in Git that people review; the hub cannot admit, expel
   or impersonate anyone. Test: a hub fully compromised can delay traffic and
   lie on a web page, nothing else.
4. **Any hardware, behind NAT.** Home routers, no port forwarding, slow
   uplinks. Test: two members both behind NAT exchange data; a relay carries it
   when hole punching fails.
5. **Verified members, not anonymous.** People approved by people, and the
   rules that rest on that trust are stated. Every member is admitted by a
   revision of the manifest that the operators signed, and the request is a
   public issue. The plan's own test, a manifest that says who vouched for
   whom with a signature for each vouch, is not built.
6. **Boring operations.** One binary, a service that restarts itself, an update
   that rolls back on failure, a status page that tells the truth. Test: an
   operator can leave for a month.
7. **No privileges.** (new) A computer installs and runs the agent as an
   ordinary user. A Linux storage node takes one step as root, which makes a
   service user that owns everything after it. Nothing in the design needs a
   kernel driver or a TUN device.
8. **Fairness is enforced, not assumed.** (new) Servers know whose bytes they
   hold and refuse writes past a bound of twice a member's budget by default;
   the member's own client stops at the budget itself; the usage on the status
   page comes from servers, not from self-reports, so a member over budget is
   visible to everyone. Test: a member who removes the client check from their
   build is refused at the bound and shown over budget on the page.
9. **Your community, your network.** (new) A fork writes its own manifest,
   signs it with its own operator key and runs its own hub. The plan said that
   nothing in the code would point to the original network; that changed, for
   the sake of an install with nothing to paste: the live network's
   descriptor is one value in `agent/internal/version`, every command takes
   another network's descriptor in its place, and a fork that builds its own
   binary changes that value. On an unmodified binary a fork takes its
   updates from the original release chain, which can ship code but never
   change the fork's membership. Test networks have run on unmodified
   binaries for weeks; no second community has.

### Functional requirements

Numbered so the design can refer to them. Each says what the program does;
where the plan asked for more, the line says what is not built.

**Identity and membership**

- F1. The app generates the member's key on first run and shows a recovery
  phrase once; the phrase and the network's public descriptor restore identity
  and data on another device, with no other secret.
- F2. A member authorizes additional client devices without a change to
  the manifest, by a pairing code or by certifying a request. A storage
  device is a manifest entry, so adding or replacing one is a request the app
  fills in.
- F3. Joining is a request the app fills in (name, member key, contribution,
  first storage device if any) that lands as a reviewable change to the
  manifest; a human signs and merges it. Not built: the invite signed by an
  active member that the plan put in the request.
- F4. Leaving, or removal by operators, is a manifest change; the member's
  shares are deleted after a grace period the community sets.
- F5. Every device verifies the manifest's origin before applying it; a
  compromised hosting account cannot add a node silently. One operator key
  signs on the live network; a quorum of several is built and set on no live
  manifest yet (RFC 0002).

**Network**

- F6. Devices reach each other without open ports, with direct paths when NAT
  allows and a relay otherwise; no privileges required.
- F7. Only devices listed in the manifest, or certified by a listed member, can
  connect.
- F8. Bandwidth limits per device, upload and download, so a backup never
  saturates a home uplink. Not built: a schedule for them.

**Storage**

- F9. A storage node contributes a directory on a disk of the member's choice;
  the app refuses to run storage on the wrong disk, and a disk that disappears
  while running is reported, never replaced by the system disk (the October
  2026 incident is impossible).
- F10. Allocation per member = contribution less the community reserve, times
  k/n, computed from the manifest; the client stops at it, servers refuse
  share bytes past `quota_headroom` times the matching budget, and the status
  page shows usage as servers count it.
- F11. Placement puts the n shares of an object on n distinct servers where
  the network has them, never on fewer than k, and on distinct members where
  possible.
- F12. Every object is checkable and repairable from k shares by any node,
  without the owner's keys.

**Backup and restore**

- F13. A member picks folders; the app backs them up on a schedule,
  incrementally, deduplicated within the member's own data by whole file and
  fixed 64 MiB chunk, with snapshots.
- F14. Snapshots are retained by a policy the member sets (by default
  everything for 7 days, then one a day for 30 days, one a week for 12 weeks,
  one a month for 12 months); pruned objects are deleted from the grid.
- F15. Restore any snapshot, whole or by folder or file, on any device of the
  member, from the recovery phrase and the network's public descriptor, with
  no other secret.
- F16. Two checks, kept apart on purpose. F16a: a sample restore the app runs
  on its own every week (the plan said every month) from the device's stored
  keys, on any device that backs up, headless ones included, reported to the
  status page. F16b: "check my recovery phrase", the command `identity
  check`, which the member starts on the device itself and which proves the
  paper copy without restoring anything. Not built: the page suggesting it
  once a quarter.
- F17. Excludes by pattern; a share's upload resumes where it stopped; moved
  and renamed files are not uploaded again.

**Health and operations**

- F18. Each device reports liveness, free space, and a census of what it
  holds; the hub aggregates them into a public status page that shows counts
  of objects per number of copies, never individual objects.
- F19. The network repairs under-placed objects without human action, and
  converts after a k-of-n change on the owners' own devices, without anyone
  else's action; the status page shows progress.
- F20. Self-update from signed releases, with a health check and automatic
  rollback to the previous binary; the manifest can require a minimum version.
- F21. A local page on each device shows status, backups, restores, the log
  and settings; the CLI drives the same API.
- F22. The hub mode runs in the same binary: relay, census collector, status
  page, and a mailbox for pairing. Not built: the manifest mirror and the
  join endpoint. The agent asks a hub for both, and the hub of this
  repository answers neither.

**Fork kit**

- F23. Not built as the plan wrote it: one guide that takes a new community
  from an empty repository to a running hub and a first member. `COMMUNITY.md`
  has its outline, and what a fork needs is as the plan said: a GitHub
  repository with Actions, a server for the hub, an operator key, and either
  the original release chain or its own release key and build. Which network
  an install joins is the descriptor built into the binary, or another one
  given to `network join`.

### Non-functional requirements

The numbers came from the network of RedundaNet 2: a Raspberry Pi 4 with a
USB disk, a 2 GB virtual machine, an uplink of 0.5 Mbit/s at one member, 263k
objects then and a million as the design point. Where a row was a target and
was never measured, it says so.

| Area | Requirement |
| --- | --- |
| Platforms | Windows 10+ x64; macOS on arm64 and x64; Linux x64, arm64 and 32-bit ARM. One static binary per target, no cgo, no runtime to install. The Windows and the Intel Mac builds pass CI and have not run on the live network |
| Privileges | A computer installs, runs and updates the agent as an ordinary user: a per-user service that starts at login, and at boot on Linux with lingering. A Linux storage node takes one step as root. No kernel driver, no TUN device |
| Footprint | Targets, not measured as written: agent idle under 100 MB RSS and under 1% CPU on a Pi 4. A storage node indexes its shares in SQLite and answers a census query without walking the disk. The Pi 5 is the board that was measured; a Pi 4 never was |
| Throughput | Upload bounded by the member's uplink and download by the holders' uplinks, not by the app. Measured at G0: AES-256-GCM seals 1.7 GB/s on one core of a Pi 5 |
| Transfers | A share's upload resumes at segment granularity across restarts and network changes; a download that lost its servers is read again; backoff on a dead peer; a switch between relay and direct path resumes the transfer within seconds |
| Durability | With k-of-n = 2-of-4 and placement on distinct members, any two servers lost at once lose nothing; repair is scheduled within a minute of a server being counted dead and completes at the speed of the slowest surviving uplink, provided the reserve covers the lost server; when no server has room, the page says so |
| Consistency | A member's root advances only by its own signed versions; two devices of one member never overwrite each other's snapshots (one root per device, one writer per root) |
| Availability | Reads need k servers up; writes need n distinct servers up, or the write is marked under-placed and repaired later; every hub down means no new connections for peers without a direct path, no repair scheduling and no status page until one returns; stored data and existing direct connections are untouched |
| Security | Ed25519 identities, authenticated encrypted transport, per-object keys, authenticated encryption on every segment, signed share ownership, signed releases verified before install |
| Privacy | Servers learn storage indices, sizes, owner identities and timing; never file names, counts of files per folder, or content. The hub learns the census, which names storage indices and owners, and per-device liveness; it publishes only the projection listed under Health |
| Compatibility | The manifest schema is versioned; an agent refuses a manifest newer than it understands and updates itself; the share format on disk is versioned from day one; every signed record is deterministic CBOR under a domain of its own, pinned by known-answer tests |
| Observability | Structured logs: journald on a Linux node, and elsewhere one log file kept under 50 MB (the plan said ten files of 10 MB). `redundanet logs` and the local page show the last records; a status endpoint per node; the hub's status page is the only public surface |
| Supportability | `redundanet diagnostics`, or a button on the page, writes a bundle file the member sends by hand; nothing is uploaded. It works with the agent down. Its contents are an allowlist: versions, manifest revision, peers reachable, error kinds and counts, disk check. File and folder names count as secrets, as keys do: a path appears as a short hash |

### User journeys

Each journey is written as the member would tell it, as the program does it
today. The design sections say how each step works.

**First run.** I run one line in a terminal, or download the app for my
machine. It opens a page that shows me twelve words to write down and makes me
type three of them back. It installs itself as a service and opens the join
form with my key filled in. I add my name, what I contribute, and open the
issue on GitHub, where I need an account. The page says that I am waiting for
approval.

**Approval.** The operator sees a pull request with my name, my key and my
contribution, opened by the repository's workflow and checked by CI. They
read the request, sign and merge, and within five minutes my page says that I
am a member. I never touched Git.

**A storage node.** I run one line as root on a Linux machine, or boot a
Raspberry Pi from the image. It shows a pairing code. On my computer I type
the code and my twelve words: the node gets an identity that holds no key to
my backups, and I send the form once more so that the operator lists it.

**Backup.** I pick folders and a schedule, on the page or with `backup add`.
The first backup runs for two days on my uplink at the limit I set; the page
shows progress and the time left. From then on it runs every day, or as often
as every hour if I say so, and uploads what changed.

**Restore on a new laptop.** The old laptop is gone. I install the app, choose
"I already have a recovery phrase", and type the twelve words. It finds my
roots on the network and lists my devices and snapshots. I pick last Tuesday
and a folder, and get it back, with the hashes verified.

**My node dies.** My Pi's disk fails. The status page shows my node down and my
member's objects still readable; once it has been silent for three days, the
network's default repair window, the hub has other servers rebuild the shares
that lived on my disk. I replace the disk. The node does not take the empty
disk for its own: it remembers the marker of the old one and stores nothing.
I ask the operator to take the node out of the manifest, reset it with its
store wiped, pair it again and send the form for the new device, which stores
nothing until that change is merged and signed. No page of the documents
takes a member through this yet.

**I leave.** I ask the operator to remove me. After the merge my shares are
deleted everywhere after the grace period, my allocation goes back to the
pool, and my devices are refused at the door.

**Update.** A new release appears in the signed index. Each device downloads
it, checks it against the index, starts it on probation, and keeps it only if
it reaches the same peers and serves its page. One node's new version fails
the check and is dropped while the old one keeps running; the operator sees
its version on the status page.

**I start my own community.** I make an operator key, write a manifest with
my name as first member and my server as hub, sign it, run the hub mode
there, and print the network's descriptor. My members join with that
descriptor, and take updates from the original release chain unless I build
and sign my own binary. No guide takes me through it yet; `COMMUNITY.md` has
the outline.

### Success metrics

The plan's metrics, with what can be said of each on 26 December 2026. None
was read off as a gate, since the gates were not run.

| Metric | RedundaNet 2 | The plan's target | Today |
| --- | --- | --- | --- |
| Time from download to "connected" for a new member, excluding the human approval | Hours, Linux only | Under 15 minutes, backing up | One line to install and one page to set up; not timed with a new member |
| Members on macOS or Windows | 0 of 6 | 2 backing up; half of new members after | The maintainer backs up from a Mac; the Windows build has not run on the live network |
| Sample restores per member, run unattended by the app (F16a) | 0 | 1 per month | Every week on every device that backs up |
| Members who checked their recovery phrase in the last year (F16b) | 0 | Over half | Not counted: the check is a command, and nothing reports it |
| Usage figures older than 24 h on the status page | 1 member of 6 | 0 (server-reported) | The figures are the servers' own, from the census |
| Objects under-placed for more than 7 days | 12k of 263k | Under 0.1%, repaired without owners | Repair runs without owners; the status page has the count |
| Plumbing incidents per quarter (network namespace, mounts, compose, packaging) | 4 in its last two quarters | 0 | The plumbing is gone with the stack |
| Nodes stranded by an update | 0, thanks to rollback | 0 | Not counted; probation and rollback are what guard against it |
| Communities running their own network on the binary | 0 | 1 trial community | None; test networks only |
| Agent memory on a Pi 4 at 250k shares | 440 MB (Tahoe plus sidecars) | Under 100 MB | Not measured |

After a large server dies, repair moves its data at the service rate the
survivors' uplinks allow, which for a 1 TB node on home connections is
weeks, not days.

### Phases

The plan had four phases and a year. This is what each became; the dates are
under "The spike, and what followed".

**Phase 0, spike (done).** The transport, the language and the cipher were
decided with a prototype measured on the live network on 2026-11-01; the
record is the [G0 decision](0001-g0-decision.md). It also made the decision
that there would be no phase on Tahoe.

**Phase 1, the control plane, and phase 2, the native engine (done).** The
plan shipped the agent first as a control plane that carried no data, to
prove identity, signed manifests, NAT traversal and self-update on the live
network months before any byte depended on them, and the engine after. The
control plane went on two live nodes and a Mac with the first builds on the
early channel, on 2 November 2026, where it took signed updates by itself and
survived a deliberately failed one. The engine was built on it in the days
after, as the milestones M1 to M6 of the
[phase 2 plan](0001-phase-2-plan.md), and both were in 3.0.0 on
5 November 2026.

**Phase 3, migration (ended early).** Members were to re-upload at their own
pace over 120 days. RedundaNet 2 ended on 13 November 2026 (see Migration).

**Phase 4, product polish.** Built: device management (pairing, revocation,
another device's view), the reports of restore tests, and a quorum of
operators on the manifest, which the live network does not set yet. Not
built: the tray application, and the guide for a new community, which no
second community has tried.

What the plan did not have, and was built since: the S3 interface, buckets
shared between a member's devices, seats and the Kubernetes deployments, the
retention lock, signed statements, and a storage node that holds no key. Each
has an RFC of its own or a page under `docs/`.

### Risks

The plan's risks, and what became of each.

| Risk | What became of it |
| --- | --- |
| The rewrite takes two years and the live network gets nothing meanwhile | It did not: 3.0.0 came four days after the spike |
| The transport library churns or dies, or our own path-selection layer is harder than priced | The path layer was harder than priced: the punch and the search for a router's port are most of the transport section, and each was reworked against the live network's routers. The transport is behind an interface, on quic-go, with no patch carried |
| A bug in the native engine loses data | Open, as for any storage program. Integrity trees on every segment, a weekly restore test on every device and a scrub on every server are what would show it; the old grid is no longer there as a second copy |
| A deletion path removes live data: a race between a member's devices, a stale root view, a manifest slip | Open by nature. One invariant for deletion; server-side clocks; root quorums; two-phase deletion with a 30-day tombstone; never delete on manifest absence; a cleanup that is not sure deletes nothing |
| Server-side quotas are gamed by a member with many devices | Quotas are per member, devices are certified by the member key; servers refuse past `quota_headroom` times the budget; the status page shows per-member usage from servers |
| Windows: antivirus flags the binary, paths and locks differ | CI runs the test suite on Windows, and several fixes came from it. The Windows build has not run on the live network, and the binary is not signed |
| Signing costs recur and depend on two vendors' policies | Not paid: the binaries ship unsigned. The release key, not a vendor signature, is what agents trust |
| A backup looks complete when it is not: macOS privacy grants missing, Desktop and Documents held as cloud placeholders | A folder the service cannot read is refused as a backup set; skipped files are counted by reason; placeholders are skipped and counted. Without a Developer ID, a macOS grant may not survive an update |
| Relay cost grows with members behind symmetric NAT | The port search finds a direct path between several kinds of routers that a plain punch does not get through; a router that picks any port for every destination, and two that both pick out of a band, stay on the relay. IPv6 punched at every attempt where both sides had it |
| Loss of the recovery phrase loses everything | The phrase is shown once and verified by typing three words back; `identity check` proves the paper copy later; no escrow, by principle |
| One maintainer | Still one. Written design, CI that gates releases, and the quorum of [RFC 0002](0002-maintainer-quorum.md), whose people are not chosen |
| Both grids share each node's disk during the migration | Ended with RedundaNet 2. The old share directories stay on a node's disk until its owner removes them |

### The open questions, as they were settled

- Grace period before a removed member's shares are deleted: 30 days unless a
  manifest says otherwise, and the days of a retention lock when a manifest
  sets one with more.
- Default k-of-n: the live network is 2-of-4. A change of the two numbers is
  a transition declared in the manifest, which every device converts its own
  data for.
- Manifest signing threshold: `operator_quorum`
  ([RFC 0002](0002-maintainer-quorum.md)), built and not set on the live
  network, which has one operator.
- Segment size: 1 MiB; small files are one segment.
- Client-only members: the allocation the manifest gives, paid for by a
  sponsor or by the reserve.
- Name and versioning: RedundaNet 3, and the binary is `redundanet`.

---

## Part 2: Design

### Architecture overview

One binary, `redundanet`, runs in three modes: **agent** on every member
device (client role, storage role, or both), **hub** on a server (relay,
census collector, status page, mailbox for pairing), and **CLI**, which only
talks to the local agent's API. Everything a device does happens inside the
one agent process; there are no containers and no external daemons. The one
place the agent runs in a container is a Kubernetes pod, from an image that
holds the same binary and nothing else
([RFC 0005](0005-devices-that-come-and-go.md)).

![One binary, three modes: the hub introduces and relays, never stores or decides](images/0001-architecture.png)

Devices exchange data directly over QUIC and go through the hub's relay only
when NAT forbids a direct path; the manifest in Git is what admits a device,
and the hub never holds a key or a share.

The agent is six components behind interfaces, so that each can be replaced
without touching the others:

1. **Identity**: the member key, the device key and the certificate that binds
   them (see Identity and keys).
2. **Membership**: fetches the manifest, verifies it, derives the peer
   allowlist, the allocation table and the network parameters (see
   Membership).
3. **Transport**: a userspace mesh endpoint identified by the device key;
   direct paths through NAT when possible, the hub's relay otherwise;
   authenticated streams to any allowed peer, and nothing to anyone else (see
   Transport).
4. **Storage engine**: the native engine, a client library and a server that
   speak over mesh streams, behind an interface that keeps the jobs above it
   testable against a fake (see Storage engine interface, Native engine).
5. **Jobs**: backup, restore, restore test, cleanup and rebalance on the
   device, with their state in a local SQLite database; census, scrub and
   repair on a storage device (see Backup and restore, Health).
6. **Surface**: the local HTTP API with its web page, the updater and the
   service integration (see Local API, Service integration). Since
   [RFC 0003](0003-s3-interface.md) the agent also answers the S3 protocol on
   a loopback port, for backup tools on the same machine.

The hub reuses the same components: transport in relay mode, membership to
know whom to admit, and a status collector fed by census streams. It serves
no manifest and takes no join request: agents fetch the manifest from the
repository, at the address their descriptor names, and a join request is an
issue that a form on the website opens and a workflow turns into a pull
request.

The data path for a backup is: scan folders, split files into segments,
encrypt each segment with a per-object key, erasure-code it into n shares, send
each share to a distinct server over a mesh stream signed by the device, write
the snapshot as an object of the same kind, then publish a signed root record
that names the new snapshot and is confirmed by a majority of servers. Reading
is the reverse from any k shares. Servers never see a key, a name or a
plaintext byte.

### Identity and keys

A member is a 128-bit seed, shown once as a 12-word recovery phrase.
Everything else is derived from it or certified by it, so the phrase and the
public network descriptor restore a member on a new device, and no other
secret is needed.

| Key | Derived how | Used for | Lives where |
| --- | --- | --- | --- |
| Member signing key (Ed25519) | HKDF(seed, "redundanet/3/member/sign") | Member-level acts only: certifies devices, revokes devices, makes seats | Nowhere at rest: derived from the phrase when one of those acts needs it, then erased from memory |
| Member secret (32 bytes) | HKDF(seed, "redundanet/3/member/secret") | Derives the convergence secret, which dedups only within the member's own data, and the key that encrypts root records | Every device of the member with the `client` role, in its identity file |
| Device key (Ed25519) | Random per device | Transport identity on the mesh; signs every storage request, the device's own root record, the descriptors it uploads and the delete tokens it issues | That device only |
| Device certificate | Signed by the member signing key over (network name, device public key, member public key, roles, issued at, serial) | Proves to servers and peers that a device acts for a listed member, and in which role | Presented on connect; stored by servers beside every descriptor and root it vouches for |

The split is the point of the table. Everything a device does every day is
signed by its own key, so taking a device gives an attacker that device and
nothing it cannot be stripped of: it cannot certify a new device, revoke the
real ones, or write another device's root. The price is that certifying and
revoking need the phrase in hand, which is the right friction for the two acts
that change who the member is.

A certificate's roles are `client`, `storage`, `keyless` and `seat`. A
device with `client` holds the member secret. A storage node paired from a
computer has `storage` and `keyless` and holds no secret of the member
([RFC 0006](0006-a-storage-node-without-the-key.md)), and a seat, an identity
made ahead for a device that comes and goes, has the one role `seat` and
holds none either ([RFC 0005](0005-devices-that-come-and-go.md)). What
decides everywhere is the `client` role.

The manifest lists members by their signing public key. Servers accept a
request when the device certificate chains to a listed member and the member
is active; they never need to know a device in advance, which is what makes
adding a laptop a local act (F2) and not a pull request.

**Adding a device.** Three ways, and the seed travels in none of them.
Typing the phrase on the new device (`setup`, `identity init --from-phrase`):
it derives the member signing key, certifies its own device key, stores the
member secret and erases the rest. Pairing: the new device shows a one-time
code, and an existing device, after the member types the phrase there,
certifies the new one and hands over its identity and the network's
descriptor. Every frame of that exchange is sealed under a key made from a
one-time key agreement and the code's secret, and the two meet on the same
network or through a hub that relays the sealed frames. What is handed over
holds the member secret, but for a storage node paired without the key. And
by a file: the new device prints its device key, a device with the phrase
certifies it (`identity certify`), and the new device takes the certificate.

**Losing a device.** The member types the phrase on any device and revokes the
lost one. The revocation record is `{network, member, device key, serial,
revoked_at}` signed by the member signing key. The agent sends it directly to
every live storage server and to each hub; servers store it and refuse the
device from then on. A hub ends the channel the device has, refuses it
another, and sends what it keeps to every device that connects, so one that
was offline learns what it missed. The operator also adds the record to the
manifest, under `revocations`, where every device reads it for good.
Signatures a server accepted before `revoked_at` stay valid, so the
descriptors and roots the device wrote while it was trusted keep verifying
and repair keeps working.

What the holder of a lost device can still do is bounded and visible: read
what that member's devices can read, if the device holds the member secret;
and, until revocation lands, write and delete as that device. Deletion
is two-phase (see Health), so anything it deletes stays recoverable for 30
days from any other device of the member, and it can never overwrite another
device's root.

**Losing the phrase.** The data is unreadable to everyone, by principle; there
is no escrow. The app verifies the phrase by asking for three words at first
run. "Check my recovery phrase" (F16b), the command `identity check`, proves
the paper copy later: the member types the words, the app derives the member
key from them and compares it with the member key of the device's own
certificate, writes nothing, and erases them. The scheduled restore test
(F16a) never asks for the phrase, because a test that prompts every week
trains members to type their phrase into whatever asks for it.

**Where the phrase may appear.** The phrase is the one secret with no
revocation, so the app shows it or accepts it only on the device itself: in the
local page, which is served on `127.0.0.1` only, or in the CLI; on a headless
node both are reached through SSH, never in cleartext over the LAN. First run,
adding a device, revoking one and the phrase check all follow that rule. On a
storage node that holds no key the phrase is not typed at all: the commands
that take it stop before they ask.

**Key storage at rest.** The device key and the member secret sit in a file
readable only by the user the agent runs as. The file is not sealed where the
agent starts by itself, which is every install the installers, `setup` and
the Raspberry Pi image make: `identity init --passphrase` seals it, and the
agent then asks for the passphrase at every start. So what protects the key
at rest is the machine, and the documents say to encrypt the disk of every
device that holds it. Whoever owns such a device's disk can read the member's
data; the member signing key is never on it, so they still cannot certify,
revoke or reach other devices' roots. The plan's other answer, a key held in
the OS keystore (Keychain, DPAPI, the secret service), is not built.

**Display.** A member's identity is shown as a ten-group code of the signing
public key; operators compare it against the join request. PGP keys are not
part of an identity. The `legacy_pgp` field that carried a RedundaNet 2
member's PGP signature for continuity left the manifest in revision 10; the
parser still sets it aside so that an older revision reads.

### Membership: the manifest

The manifest is a YAML file in a Git repository, reviewed by people, and the
only source of truth. Version 3 of the schema separates the three things
RedundaNet 2 mixed in one node list.

```yaml
schema: 3
revision: 42              # raised by one with every change; agents refuse a lower one
network:
  name: redundanet
  encoding: {k: 2, n: 4}
  encoding_transition: null   # {from, to, deadline} while a k-of-n change converts
  reserve_percent: 15
  grace_days: 30          # before a leaving or removed member's shares are deleted
  retention_lock: null    # {days: N}: servers drop nothing in less than N days
  min_version: 3.0.0      # agents older than this update before connecting
  signature_max_age_days: 90
  quota_headroom: 2       # servers refuse an owner past this multiple of their budget on that server
  objects_per_gb: 1000    # object ceiling per allocated GB
  repair_after_hours: 72  # a server silent this long is dead and its shares are re-placed
  operator_quorum: 1      # how many operators sign the next revision (RFC 0002)
operators:                # keys whose signature makes a manifest take effect
  - name: alessandro
    key: <operator public key>
hubs:
  - name: hub-hetzner
    key: <device public key>
    relay: hub.example.org:4433
    tcp: hub.example.org:443      # the TLS carrier, for devices whose UDP is blocked
    status: https://status.example.org
members:
  - name: alessandro
    key: <member signing public key>
    contribution_gb: 1800
    joined: 2025-03-01
    status: active        # active | leaving
    leaving_since: null   # required when leaving
storage:
  - member: alessandro
    device: <device public key>
    name: falcon
    udp_port: 4433        # optional: the fixed port a member forwards on their router for a direct path
revocations: []           # signed device revocations, added by the operator
```

A client-only member carries `contribution_gb: 0`, `allocation_gb`, and
`sponsor: {member, gb}` naming whose contribution or the reserve that pays for
it. An unknown key is an error.

What is deliberately not in it: client devices (certified by member keys,
never listed), VPN addresses, since there is no VPN, and anything that names
a release. The keys of RedundaNet 2 left the file in revision 10; the parser
sets them aside so that an older revision reads.

**Signature.** A manifest takes effect when an operator signs it, not when it
is merged. The operator runs `scripts/sign.sh manifest` on the pull request,
which calls `redundanet manifest sign`: it signs `{network, revision,
issued_at, sha256 of the file}` with the operator key and writes
`manifests/manifest.sig` beside the manifest, and the same pair under the
revision's number, `manifests/revisions/NUMBER/`. Agents apply only a manifest
whose signature verifies against the operator keys they trust, whose revision
is higher than the last one they applied, and whose `issued_at` is within
`signature_max_age_days`. The operator signs the branch before the merge, and
CI shows the check red until the signature matches the file, so nothing
unsigned reaches main.

The operator key is an Ed25519 key kept offline, separate from any member or
device key; the live network has one, the maintainer's. Where a manifest sets
`operator_quorum`, the next revision takes that many operators' signatures,
counted against the operators and the number of the manifest in force and
never against those of the manifest being checked
([RFC 0002](0002-maintainer-quorum.md)). Agents pin the operator keys from
the network descriptor: the one built into the binary, or another network's,
given to `redundanet network join` or carried in an invite. They accept a
change to the `operators` list only in a manifest signed by the keys they
already trust, and a device that missed such a change asks for the revisions
in between and takes each in order on the same terms. A manifest older than
its maximum age keeps working: agents keep serving and keep their existing
connections, and refuse to admit devices they have not seen before. The
operator re-signs an unchanged manifest with one command. Nothing warns
before that day: the plan's reminder, a line on the status page and an issue
opened by CI, is not built.

Signing does not move the review out of Git. A pull request is still how a
change is proposed, reviewed and recorded; the signature is the operator's
statement that the merged result is the one nodes should run, and it is what
makes the repository account and the hub unable to change membership on their
own.

**Distribution.** Agents fetch the manifest and its signature over HTTPS
every five minutes, from the address in their descriptor, which for the live
network is the repository's raw URL. When that address does not answer, an
agent asks the hubs the manifest lists, each at its `status` address under
`/manifests/`. A mirror is safe because everything it serves carries a
signature the hub cannot make: it can only serve a stale copy, which revision
numbers and the maximum age bound. The hub of this repository serves no such
mirror; a network that wants one serves the files at that address itself.

**Joining.** The plan had a member's app sign an invite, the applicant's app
post a request to the hub, and the inviter confirm it. What is built is
plainer. The applicant's agent makes the identity, and `redundanet
join-request` opens the form on the website with the member key filled in.
The form opens an issue in the repository, so the applicant needs a GitHub
account. The repository's workflow checks the issue and turns it into a pull
request that adds the member; CI validates the manifest; the operator reviews
the request, signs and merges. The agent learns of it within five minutes.

Not built: the invite signed by an active member and the inviter's
confirmation. The manifest has a place for them, `vouched_by`, and `validate`
verifies one when it is there, but no command makes one, so the live manifest
records no vouch. What vouches for a member today is the operator's review of
a public issue.

A network other than the live one can also admit by invite: its administrator
hands out a line of text that holds the network's descriptor and a one-time
code, and `setup --invite` or `join-request --invite` sends the request to
the hub's `join` address. The agent has that side; the hub of this repository
does not answer it.

**Storage devices.** Client devices are certified locally and never listed. A
storage device is listed, because quotas and placement count it. The member
asks for it with the same form in its second mode (`join-request
--this-device` fills it in): the request carries the device's certificate,
which the member key signed with the storage role, and the workflow verifies
it against the member key in the manifest. A node that was set up again has a
new device key, so the member sends the form again and the operator lists the
new device in the old one's place.

**Leaving and removal.** A merge sets the member to `leaving` with
`leaving_since`, and `validate` refuses `leaving` without a date. The
operator removes the entry after the grace period; nothing checks that the
days have passed, because the servers count them on their own clocks whatever
the file says. A member can reverse a `leaving` within the grace period with
another merge, and their data is still there. An entry can also be removed at
once, which is what a disclosed phrase calls for: every server and hub then
refuses every device under that key within five minutes. One state table
governs every component:

| State | Connect | Read own data | Write, repair on their behalf | Shares on servers |
| --- | --- | --- | --- | --- |
| `active` | yes | yes | yes | kept |
| `leaving` | yes | yes, to take their data out | writes refused; repair on their behalf continues, so their data is still there if they return | kept until the grace has run on the server's own clock |
| absent from the manifest | refused at the handshake | no | refused | kept until the grace has run on the server's own clock (see Health) |

Where the manifest sets a retention lock, the grace is the lock's days when
those are more.

**Member keys do not rotate.** A member with a new phrase is a new entry, and
the old entry leaves, so the old data falls under the normal grace instead of
looking like a stranger's. This is the operator's practice: `validate` reads
one file and does not compare it with the revision before.

**Allocation.** allocation = contribution less the reserve, times k/n,
computed by every node from the manifest, so servers and clients agree
without talking, which is what lets servers apply it (see Ownership and
quotas). The input is the declared contribution as reviewed in the pull
request, not the disk a census sees. `validate` prints each member's
allocation, and warns when the allocations need more than the network
contributes after the reserve or when the reserve does not cover the largest
contribution.

### Transport

The transport is a userspace mesh inside the agent process: one UDP socket,
QUIC with TLS 1.3, the device key as the TLS identity, and the hub as
rendezvous and relay. No TUN device, no VPN subnet, no privileges. It replaced
tinc, the VPN addresses in the manifest and the two-hub arrangement that
RedundaNet 2 had because a proxied host could not see real addresses.

**Connecting to a peer.** Each device keeps one long-lived channel to every
hub the manifest lists and publishes there its address candidates, gathered four ways: host
addresses on its own interfaces, so two devices on one LAN connect directly
instead of hairpinning through the relay; global IPv6 addresses; the public
address and port the hub reflects back, STUN-style; a port the member has
forwarded by hand, listed as `udp_port` in the storage entry; and a mapping
requested from the router with PCP, NAT-PMP or UPnP where the router allows
it. The order matters, because the G0 measurements on the live sites put it
there: IPv6 punched at the first attempt between every pair that had it, the
public IPv4 mapping punched nowhere, since one site is symmetric and another
maps per destination port, and no router granted a mapping without the
member enabling port sharing first. Overlay networks a machine may also run,
such as Tailscale, are left out of the candidates, so another relay never
passes for a direct path. To reach a peer, a device asks the relay for the
peer's candidates, starts sending through the relay immediately, and attempts
a direct path at the same time (simultaneous open through both NATs). When
the direct path answers, traffic moves to it; when it dies, traffic falls
back to the relay. This is the model iroh and Tailscale implement. The spike
built it on quic-go and pion with quic-go's path API, so the move was a QUIC
path migration and the streams survived it: a live connection moved onto a
direct path in 25 to 140 ms and off a dead one 6 s after the last keepalive,
once a 30-line fix let quic-go send the probe for the new path while the old
one was congestion limited. The agent does not migrate. A session with a
peer holds up to two QUIC connections, one through the relay and one
direct, each with its own handshake between the two devices; a new stream
takes the direct one while it is alive and the relayed one otherwise, and a
request whose connection dies is made again by its caller, which resumes a
share from where the server has it. That needs no patch to quic-go and has
no limit on how often a path changes; what it costs is that a stream does
not survive the change, which the requirement allows: a path change resumes
a transfer within seconds at segment granularity.

**Punching.** When the hub hands two devices each other's candidates, both
send a few small packets to every one of them from their mesh socket, and
answer each such packet at the address it came from. An answer that echoes
the number of a punch this device sent confirms that address, and the side
the hub named the dialer then dials it. A router that gives a device
another public port for every destination makes its punch arrive from a
port the hub never saw: the device that receives it answers, and also sends
a punch of its own to that address, at most eight addresses in fifteen
seconds for one peer, because only the answer to its own punch tells it the
address. The addresses of a container runtime's bridges and a hypervisor's
host-only networks are not candidates: they are the same on every host that
runs the same software and lead to no peer.

**Measuring the router.** Built; the first step of making direct paths the
rule without a member touching a router. A hub may listen on a second UDP
port. To each device that connects over UDP it sends, from that port, three
packets to the address the channel comes from, before the device ever wrote
to the port; the device then asks the port from its mesh socket and is told
the address the question came from. From the two the device knows whether
its router lets an unexpected port in, and whether it gives one public port
to every destination, a nearby one or an unrelated one. One hub address
cannot tell a router that maps by destination address alone, which is rare.
The device shows the outcome on its page, and sends the hub labels and no
address: the status page lists each device as `open`, `easy`, `predictable`
or `hard`, with whether it has public IPv6. A device behind a router
measures two more things for the steps that follow. It opens four sockets
one after the other and asks the port from each: the differences between
the public ports they got say whether the router hands ports out in order,
which is what predicting a port needs, and whether a socket keeps its own
port number outside. And it asks its router, with NAT-PMP and UPnP and
without opening a port, for the address it holds outside: when that is the
address the hub sees, the router can be asked for a port (`public`); when
it is not, something beyond the router translates again and a port on the
router leads nowhere (`carrier`); a router that answers neither protocol is
`silent`. The device sends the differences and the word, never a port or
an address. The first label compared the channel's port with the probe's,
and a channel that has been up for hours got its port long ago, so a router
that hands ports out in order looked as if it picked unrelated ones: on the
live network three such routers showed as `hard`. The gaps between the four
sockets, opened within milliseconds, now decide: all between 1 and 16 is
`sequential`. A device also keeps the lowest and highest public port it was
seen at on its present address and sends the width, since a carrier that
shares an address gives each customer a band of its ports: unrelated ports
out of a band no wider than 2048, over eight or more of them, are
`confined`, and both count as `predictable`. It says when the four sockets
got more than one public address (`pooled`), which no search survives, and
whether anything answers the port control protocol at its well-known
address (192.0.0.9, RFC 7723), where a carrier's translator may grant what
the home router cannot. The probe packets carry a token
the hub gave over the authenticated channel, the hub answers nothing else
and never with more bytes than it got. Nothing in how devices connect
changes with this step.

**Searching for the port.** Built; it uses what the step before measured.
Two routers that both let in only a port they wrote to, one of which gives
another public port for every destination, never meet by punching at the
address the hub saw: the port that matters is the one the router gave
toward the peer, and nobody was told it. A session that has had no direct
connection for twenty seconds, on the side that dials, sends the peer a
message through the hub with its router's label, and the peer answers with
its own; the hub puts into each the public address it sees the sender at,
so a device can point a peer's packets at its own address only. What
follows depends on the two labels.

- One router keeps one public port (`easy`, or no translation at all) and
  the other hands ports out in order or out of a narrow band. The second
  device names the ports where its mapping toward the first may be, and the
  first sends a punch to each of them. Behind a router that counts, a
  device reads the counter (the public port of a socket opened that moment,
  told by the hub's second port) every time it begins writing to a peer's
  address, and the mapping is looked for from 32 ports under that reading
  to 16 over it, for the last three such readings, twice as wide after a
  search that failed. A mapping that is kept alive stays where it was made
  while the counter and the readings move on (on the live network one was
  found only after 45 minutes of searches that each doubled the width), so
  the device also names every port from the lowest it has been seen at up
  to where the counter stands, and the ports it was seen at above the
  counter when that has come round to the start of the router's block.
  Behind a router with a band it is the band, with a quarter of its width
  on either side, which each search that fails doubles, up to eight times.
  A router may pick out of a few narrow ranges far from each other (one on
  the live network uses two, 10,900 ports apart): the ports a device has
  been seen at are kept as up to four ranges more than 1,024 ports apart,
  the band's width is that of the ranges together, and each range is named
  with its own margin. One search never covers more than 1,024 ports.
- Both routers hand ports out in order. One device opens and measures,
  the other aims. The side that dials sends 160 punches to the ports the
  other router is about to hand out, in runs of 16. Every such punch goes
  to a port the device has not written to, so its own router gives it the
  next port of its counter; the device reads that counter before the first
  run and after each one, with an ask from a new socket that leaves
  between the punches, so it knows which of its own public ports each
  punch came out of, and for each run whether something else took a port
  in between. It tells the other device, through the hub, the runs and
  their ports. The other device reads its own counter, which says the port
  its next punch to a new destination will come out of, and sends that
  punch to the port the first device opened toward exactly that one:
  twelve punches after a reading, aiming one port further after every
  three for whatever its router gave away since the reading, then the next
  reading, six readings at most. A punch gets through when it leaves from
  the port its target was opened toward. Neither side guesses how many
  connections the household behind either router opened meanwhile: one
  measured it and the other reads it again every twelve punches. A run
  during which the first router gave ports to something else is told with
  how many (8 at most): its punches came out that many ports higher at
  most, the later ones of the run more likely than the first, and the
  second device moves its aim up by the likely number after one reading,
  by one more after the next and one fewer after the third.
- A device whose packets do not reach its router in the order it wrote
  them writes them one by one. Over a wireless link, packets to different
  destinations written within some twenty milliseconds of each other may
  be passed on in any order, and the router then numbers them in that
  order: the readings no longer say which punch got which port. The probe
  finds out by asking from four new sockets at the same moment, twice:
  ports that do not rise in the order of the asks mark the device. Such a
  device spaces every punch and every reading of a search 30 milliseconds
  apart, opens 96 ports in runs of 4 where another opens 160 in runs of
  16, and spaces its punches the same way when it aims. On the live
  network (3.0.28) a wired server and a wireless laptop behind the same
  router showed the difference: the server found a way to every peer,
  the laptop measured one run in ten exactly and found none to a peer
  behind another router that counts.
- One router hands ports out in order and the other picks each out of a
  narrow band. The first device opens as above, toward every port of the
  band the second names (the band with a quarter of its width on either
  side). The second
  cannot aim, since its router picks, so which punch got which port does
  not matter here: the first names every port its router gave out between
  its first reading and its last. The second sends one punch to each of
  those, and each has one chance in the band's width of leaving
  from the port its target was opened toward: about two searches in three
  find a way, and the next search is another draw once the routers have
  forgotten the mappings nobody answered. Measured on the live network
  (16 November 2026): one member's provider gives the household a block
  of 128 ports, each mapping a port of its own picked from the block, and
  the next block somewhere else when none is free. A search that wrote
  hundreds of punches used the block up, the rest came out of a block
  nothing was opened toward, and the next search named ports the router
  had left. So the second device asks from five new sockets where its
  router picks at that moment and names that first, with half its width
  on either side; it sends no more punches than the ports it named there,
  in an order that spreads any beginning of them over the whole. The first
  device reads its counter after every 64 punches and names what lies
  between two readings, so one lost answer, or a counter that came round
  between two of them, costs one stretch and not the search.
  Measured again on 17 November: about one such search in three found a
  way, not two in three. The blocks all begin at a multiple of 128, five
  ports do not show where a block begins and ends, and half of the margin
  around them lay outside it: half the first device's ports pointed at
  ports the router could never pick, and the second device sent more
  punches than the block had free ports. So when the five ports are in
  one block of 128 that begins at a multiple of 128 (or spread over a
  quarter at least of one of 256 or 512 that does), the second device
  names the block and no margin, sends a sixteenth fewer punches than the
  block has ports, and toward a router that counts names none of the
  ranges it was seen in before. Ports that fit no such block are named
  with the margin as before. With every punch aimed inside the block the
  odds are those of drawing a port against its target once for each free
  port: a little under two in three at best.
- A reading counts only when its socket came out at the public address
  the hub named for the channel, and a channel outlives a change of that
  address: the connection moves and nothing is said. On the live network a
  provider gave a home a new address in the evening; both its direct
  connections ended in the same second, and every search after that read
  nothing, until the agent was started again two hours later. So when
  three readings in a row come out at one other address, and the router is
  not one that spreads a household over several, the device takes that
  address for its own, drops the ports it was seen at before and asks its
  router again who holds it.

Each device writes into its log what it did and what the other said it did
(packets, runs, runs measured exactly, readings, and how far the counter
moved), so the log of one device shows both halves of a search. The first
version that searched (3.0.27) had both sides write to the other router's
next ports at once and guess the rest; on the live network that found no
way between two homes in five searches out of five, while one router gave
between 12 and 45 ports to other connections during each. A device of that
version is still searched that way, since it knows no other.

A punch that gets through is answered like any other and the session goes
on as after an ordinary punch. A search that finds nothing is tried again
after 1, 2, 5 and 15 minutes and then every hour; a device runs one search
at a time, and answers a peer's search at most once in five seconds. A
router that picks any port for every destination (`hard`), and two routers
that both pick out of a band, are not searched: they stay on the relay. Nothing is set on any router, and no port is opened on
one. The search is tested between two simulated routers on one machine,
with other connections taking dozens of ports a second on each router
meanwhile; what real routers do with
it is in the measurements above.

**When UDP is blocked.** Hotel, campus and office networks often allow only TCP,
and tinc fell back to TCP. The relay therefore also listens on TCP
(`--tcp`; the live hub uses 8443, the number of its UDP port), carrying the same end-to-end QUIC packets inside TLS, as Tailscale's DERP
does; a device that gets no UDP answer from a hub uses it, slower but
connected, and the local page says why. A channel that came up over TCP is
not left there: the agent tries the hub over UDP again, after fifteen seconds
and then at twice the wait each time, up to five minutes. Hubs are named by hostname with A and
AAAA records, and IPv6 candidates are gathered and tried like IPv4 ones.

**Wire identity.** Every connection is mutual TLS 1.3 with ALPN
`redundanet/1` and 0-RTT disabled. Each side presents an X.509 leaf whose
public key is its device key, self-signed, with the member-signed device
certificate in a critical extension under the project's OID
(1.3.6.1.4.1.67508.1.1, below its IANA private enterprise number), the
encoding libp2p uses for the same problem. Each side checks, in one verification
function with its own test suite: the leaf key equals the device key in the
certificate, the member signature on the certificate is valid, the member is
`active` or `leaving` in the signed manifest or the device key is a listed hub,
and the certificate is not revoked. The spike built this identity without the
extension, since it has no manifest; the extension is the one addition.

**Who may connect.** The handshake carries the device certificate. A
connection is accepted only if the certificate chains to a member whose status
is `active` or `leaving` in the current signed manifest, or if the device key is
a listed hub, and the certificate is not on the revocation list. Everyone else
is refused before any application byte. The allowlist is recomputed whenever a
newly signed manifest or a revocation arrives, and an existing connection to a
device that no longer qualifies is closed.

**Streams and messages.** ALPN `redundanet/1`. One bidirectional stream per
request, framed as length-prefixed CBOR messages; large payloads (shares,
segments) stream after the header. QUIC gives flow control and multiplexing;
a laptop that changes network resumes its transfers within seconds through the
path layer described under Connecting to a peer.

**Relay.** The hub's relay forwards packets between two authenticated devices
and sees only QUIC ciphertext, because the QUIC session is end to end between
the devices. The relay meters bytes per device for the status page and applies
the same allowlist. A community that outgrows one relay adds another hub entry
in the manifest. A device keeps a channel to every hub listed; a session
asks the hubs in turn for its peer and relays through one that has it, so a
hub that goes away costs a session one round of asking. The live network has
one hub.

**Bandwidth.** A cap per direction at the endpoint, in kilobytes per second,
set in the local page or with `backup limit` (F8): one token bucket for what
the device sends and one for what it receives, each with a second's worth of
burst. The caps cover the streams between devices, in both roles, and never
the channel to a hub, so a node under a tight cap still answers the census
and the hub. Not built: a schedule (2 Mbit/s up during the day, unlimited at
night), and the two classes the plan put inside the cap, with a quarter of it
guaranteed to serving other members' restores and repair. A device's own
backup and what it serves to others share one bucket today.

**The relay carries datagrams.** Relayed packets travel to and from the hub as
QUIC datagrams on the device's hub connection, with a bounded queue at each
end that drops rather than buffers, so a congested leg shows up as loss the
end-to-end connection reacts to instead of seconds of hidden queue; the
TCP carrier frames the same packets on a stream. The relay's own UDP
socket is sized for the hub's uplink, which is a sysctl on the hub.

**What the transport does not do.** It does not route IP packets, so a member
cannot reach another member's machine except through the storage protocol.
That is a feature: the attack surface of a node is the agent's request
handlers, not an operating system behind a VPN.

### Storage engine interface

Everything above the engine (backup, restore, cleanup, the restore test, the
S3 interface, the local page) is written against one interface, so the jobs
are tested against a fake engine and the engine against the jobs'
expectations. The interface is deliberately small and immutable-first.

```go
type Engine interface {
    Put(ctx, r io.Reader, size int64) (ReadCap, error)         // immutable object, deduplicated per member
    Get(ctx, rc ReadCap, w io.Writer, rng *Range) error
    Has(ctx, plaintextHash Hash, size int64) (ReadCap, bool, error) // already stored?
    Check(ctx, rc ReadCap) (*Health, error)                    // which servers hold which shares
    Repair(ctx, rc ReadCap) (*Health, error)
    Delete(ctx, rc ReadCap) error                              // owner-authorized, see Health
    PutRoot(ctx, root Root) (uint64, error)                    // this device's signed root record; the version it got
    GetRoots(ctx, member Key) (*Roots, error)                  // every device root of a member
    Census(ctx, since uint64) (*CensusDelta, error)            // what this node's server holds
    Usage(ctx) (Usage, error)                                  // the member's share bytes, as the servers count them
}
```

`Health` names servers, share numbers, and whether placement meets n distinct
servers and distinct members. `Root` is the signed record described under
Mutable state. Only one package calls `PutRoot`: `internal/head`, the one
writer of a device's root.

There is one implementation, the native engine, and a fake for tests with the
same contract. There was never a Tahoe adapter: the agent never ran, bundled
or spoke to Tahoe, and the old network's data reached the native grid by
re-upload from its sources (see Migration). That kept Tahoe's dormant
upstream, its pins and its patched crawler out of the binary from the first
release.

### Native engine: objects, encryption, erasure coding, shares

The native engine keeps Tahoe's good ideas (capabilities as access, convergent
encryption, k-of-n shares, integrity verified on read) and drops what the
community does not need (mutable files, leases, the introducer, Foolscap).

**Object.** An immutable byte string of any size, split into segments of 1 MiB
(the last one shorter). Files under 256 bytes are not objects; they are stored
inline in the snapshot entry.

**Key and storage index.** `key = BLAKE3_keyed(convergence_secret,
plaintext_hash || k || n || segment_size)` where the convergence secret derives
from the member secret, so an identical file uploaded twice by the same member
with the same encoding yields the same object and the second upload is a no-op,
while two members never learn they hold the same file. The encoding is part of
the key, as in Tahoe, so a re-encoded object is a different object: it never
lands on the old encoding's shares, dedup cannot mistake one for the other, and
a delete token can retire the old encoding alone.
`storage_index = BLAKE3("si" || key)[0:16]`: servers address shares by it and
cannot derive the key from it.

**Encryption.** AES-256-GCM, chosen at G0: on a Pi 5 it seals 1.7 GB/s on one
core against 0.4 GB/s for ChaCha20-Poly1305. The Pi 4, the slowest node the
design supports, has no AES instructions and was not measured; Go's software
AES-GCM there is still tens of times a home uplink, and the format header
carries a cipher id so ChaCha20-Poly1305 can be enabled for a network of such
nodes without a format change. Each segment is encrypted with AES-256-GCM
under the object key, nonce = segment index, additional data = (storage
index, segment index, object size). The key is unique per object, so the counter nonce can never
repeat under one key, and re-encrypting the same object produces the same
ciphertext, which repair and dedup rely on.

**Erasure coding.** Reed-Solomon over GF(2^8), systematic, k data blocks and
n minus k parity blocks per segment. Share i holds block i of every segment, so
a share is a sequence of blocks and any k shares rebuild every segment. A
segment costs n/k times its size on the grid; 2-of-4 is 2x, 3-of-6 is 2x with
a wider margin.

**Integrity.** For each share, the BLAKE3 hashes of its blocks form a tree
whose root is the share root. The object descriptor lists all n share roots and
the hash of the whole ciphertext. A reader verifies each block against the
share root before decoding and the decoded ciphertext against the ciphertext
hash, so a server that alters a share is caught on the first block.

**Descriptor.** A small CBOR record, public, stored in the header of every
share:

```
{ version, storage_index, size, segment_size, k, n, cipher,
  ciphertext_hash, share_roots[n], owner (member key) }
+ signature by the uploading device's key over the record
+ that device's certificate, which chains to the owner's member key
```

The record is deterministic CBOR and holds nothing that varies between two
uploads of the same object: no timestamp, no uploader. `descriptor_hash` is the
BLAKE3 hash of that encoding without the signature and certificate, so two
devices of a member that upload the same object produce the same descriptor
hash with different signatures, and either is accepted. A server that already
holds shares of an owner's object refuses a share of it with a different
descriptor hash, and `HasShares` returns the descriptor hash it holds for the
owner asked about. Two members' objects under one storage index sit side by
side, each under its own owner ("Shares keyed by owner and storage index"
below). When a server first saw an object is recorded in its index, not in
the descriptor. The record has version 1, or version 2 for an object whose
key came from the writing device's own secret, which a seat signs and no
other device does ([RFC 0005](0005-devices-that-come-and-go.md)).

The signature covers all n share roots at once. That one choice makes repair
possible without the owner: any node holding k shares can regenerate a missing
share, and the receiving server accepts it because its root is in the signed
descriptor. It also gives the server what it needs for accounting: a verified
owner for every byte it stores.

**Capabilities.** `rn:r1:<key>:<descriptor_hash>:<size>` is the read
capability: whoever has it can fetch, verify and decrypt the object.
`rn:v1:<storage_index>:<descriptor_hash>` is the verify capability: enough to
check and repair, not to read. Both are base32, both carry a version prefix so
the format can change. There are no write capabilities; objects are immutable
and mutable state is the root record.

**Share on disk.** `shares/<si prefix>/<si>/<share number>`, and for a later
owner under the same index `shares/<si prefix>/<si>/owner/<owner
key>/<share number>`: a header (magic, version, descriptor, signature, share
number), then the blocks, then the block hashes. The server keeps an index in SQLite (`storage_index, share_number,
owner, size, k, n, descriptor_hash, state, created, last_touched_at,
verified_at`), so the census and the usage per owner are queries, not directory
walks; a scrub re-reads shares at a rate that covers them monthly and
records `verified_at`. The index is rebuildable from the files. A marker
file ties a storage directory to its node, and the node keeps a copy of its
value outside the disk.

**Storage availability.** The store never creates its root: a missing mount
point recreated by a careless mkdir lands on the boot disk, which is exactly
the incident F9 names. The marker on the disk and the node's own record of it
must both exist and agree: a disk with another node's marker, a disk with
none where the node remembers one, and a directory that is not there are all
refused. The server checks before every request, and when the check fails it
refuses writes and answers reads with "unavailable" rather than "not found".
Repair treats the node as down, never as lost, until the dead window passes.
The plan's other check, the identity of the volume and the platform's volume
events, is not built: the marker is what decides.

**Share states.** A share is `partial` from its first block until the client
closes it, and `complete` once the server has verified every block against the
share root in the signed descriptor. A partial share is invisible to
`HasShares` and to the census, counts against the owner's usage so it cannot be
used to slip past a quota, can be resumed by offset by any device of the owner,
and is deleted by the server when no block has arrived for 7 days. A `PutShare`
for a share number the server already holds complete succeeds without moving a
byte. An object is present when at least k distinct share numbers are complete
across servers under one descriptor hash; with fewer than n it is present and
under-placed, and repair completes it.

### Ownership, accounting and quotas

A server knows the owner of every byte it holds, because the descriptor in
every share header is signed by a device certified for the owner's member key.
That one fact moves quotas from trust to measurement with a server-side bound,
and makes the usage figures on the status page come from servers instead of
from a meter each member runs.

**Who may store what.** A `PutShare` arrives on a stream authenticated by a
device certificate. The server checks, in order: the device chains to an
active member; the descriptor's signature is valid and its owner is an active
or leaving member; the descriptor's k and n are the manifest's encoding, or
the one its transition retires while the manifest carries the transition, and
its segments are no larger than the 1 MiB every writer makes them; the share
root matches
the descriptor; the owner is under the per-server cap on this server; the
server holds no share with that number for that owner's object, holds it
partial and this request resumes it, or holds it complete and answers success
without moving a byte. A share whose
descriptor hash differs from the one the server already holds for that owner
under that storage index is refused. A device may store shares owned by
another member only as a repair
worker, carrying a repair task signed by the scheduling hub that names the
storage index, the share number and this server, and is unexpired; a server
refuses any repair write for a storage index it holds a tombstone for. A
repair is for an object under an encoding a device may store under, or under
one that asks no more of the network than its own: no more shares than n and
no more bytes stored for each byte of the object. And a repair leaves a server
with no more share numbers of an object than placement gives one server when
as many of the listed servers are gone as the encoding survives,
ceil(n / max(S - (n - k), k)) for S listed servers: one wherever the manifest
lists 2n - k or more, never more than ceil(n / k). The server counts the
shares of the object it holds whole, whoever stored them, and refuses the one
that would be one more, when the put begins and again when it completes. An
owner's own device is held to the cap and to no such number. The
bytes are always accounted to the owner named in the descriptor, never to the
uploader.

**The budget.** A member's grid budget is allocation × n/k bytes of shares,
where allocation = contribution × k/n minus the reserve, so the budget equals
the contribution minus the reserve: a member may occupy on the grid what they
bring to it, less the community's safety margin (15% by default, kept for
repair during outages and for snapshots that overlap during pruning).

**What a byte of usage is.** A share is accounted at its size on disk: header,
blocks and hash list, rounded up to 4 KiB, so an object costs n times at least
4 KiB however small it is, and the inode and index row it takes are paid for.
Files under 256 bytes stay inline in directory objects and cost nothing
separately. A member also has an object ceiling of `objects_per_gb` per
allocated GB, 1,000 by default, so one home directory of small files cannot
fill a server's index; the backup reports the ceiling when it reaches it. Pack
objects that bundle small files would lower the cost but break per-object
convergent dedup, so they are left out.

**The reserve covers the largest server.** When a server at budget dies, its
shares must fit in the free space of the survivors, so `reserve_percent` must be
at least the largest storage node's share of the total contribution.
`redundanet validate` warns when it is not, with the two figures in
gigabytes, because a three-node network may knowingly accept it.

**Enforcement per server.** A server can count what an owner holds on it, not
on the others, so the server-side check is a bound and the exact check is the
client's. Each server allows an owner up to budget × (this server's
contribution / total contribution) × `quota_headroom`: shares go to servers in
proportion to their size, and the headroom, 2 by default, absorbs uneven
placement. A write beyond that is refused with a clear error, and the backup
pauses with the reason on the local page. The client asks every server for
the bytes it accounts to the owner before each run, sums them and stops at the
budget.

What that means, stated plainly: a member who removes the client check from
their build can store up to `quota_headroom` times their budget before servers
refuse, and the status page shows them over budget from the servers' own
numbers, which they cannot alter. In a community of vetted members that is
enough; making the server check exact would need every server to know every
other server's count for every owner, a coordination the design declines.

**Free space is a separate matter.** A server also advertises its real free
space and refuses writes when it is below a floor, whatever the quota says. A
server is eligible for an object when it is above the floor and the owner is
under the cap there. Placement uses eligible servers only: with n or more, the
object is fully placed; with at least k but fewer than n, it is written and
recorded as under-placed for repair to complete when room appears; with fewer
than k, nothing is written and the backup pauses with the reason, because an
object below k shares cannot be read.

**Client-only members.** A member with no storage node has
`contribution_gb: 0` and an explicit `allocation_gb` that the community grants
from its reserve or from a sponsor's contribution, recorded as `sponsor` in the
member entry. `redundanet validate` refuses a manifest whose allocations,
times n/k, exceed the total contribution, and warns when they exceed what is
left after the reserve. The formula does not change; the manifest is the
policy.

**Leaving.** A member marked `leaving` is refused new writes everywhere at the
next manifest sync, keeps read access during the grace period, and their
shares and roots are deleted on every server when the grace period ends, or
the days of the retention lock when the manifest sets one with more. A
removed member's devices are refused at the handshake.

### Shares keyed by owner and storage index

A server's object is the pair (owner, storage index). "One descriptor per
object" holds per owner. Two members' shares under the same index sit side by
side, each charged to its own owner, each deleted, purged and repaired on its
own. Since the index derives from a secret of the member, two honest members
never share one; a second owner under an index costs that owner budget and
nobody else anything.

**Why.** The first versions accepted one owner per storage index, and the
first one a server saw won. Nothing ties a storage index to an owner, and a
client names the index to every server in a `has` before it encodes and
uploads. A storage member that saw the index could sign a descriptor of its
own for it and begin a share on the other servers first; the owner's upload
was then refused on those servers, and on every retry, because the same file
gives the same index. A client never mistook such an object for its own: it
counts an object as stored only after it has fetched the descriptor and found
its own member key, size and encoding in it.

The storage index, the descriptor, the capabilities and every signed record
stayed as they were. The delete token and the repair task already named the
owner. Deriving the index from the owner instead was ruled out: it would have
given every stored object a new address.

**What it is made of.**

- *The server's index.* `shares` is keyed by (owner, storage index, share
  number), `tombstones` by (owner, storage index), and `removed` carries the
  owner. A removal recorded before the change has no owner, and the census
  reports it without one.
- *Share files.* The shares of the first owner under an index are at
  `shares/<si prefix>/<si>/<share number>`. A later owner's go to
  `shares/<si prefix>/<si>/owner/<owner key>/<share number>`, and the row
  records which of the two places it uses. The index stays rebuildable from
  the files, since each share's header holds its descriptor.
- *The share protocol.* `has` and `get` carry an optional `owner`. A member's
  own devices send their member key; a repair worker sends the owner its task
  names. A request without one is answered for the asking member's own object
  when there is one, otherwise for the only object under that index, and with
  `not-found` when two owners hold it and neither is the asker. `put` needs
  nothing: the descriptor names the owner. `delete`, `undelete`, `list` and
  `usage` act for the asking member only.
- *The census.* A removed share is reported with its owner. Added shares and
  tombstones carry it already.
- *The hub.* The collector's placement and tombstone tables and its repair
  tasks are keyed by (owner, storage index). The history per object is in a
  table of its own, `objects_owned`. A repair task is issued per owner's
  object, and a surplus hint names the owner.
- *The switch.* Whether a server accepts a second owner is a row of its own
  index, set once, not a setting of the process: the operator's `storage`
  command opens the same index beside the agent and must find what the agent
  decided.

**How it was released.** The change reached every machine by self-update,
with the previous binary kept for a rollback, so no version could leave
behind a store its predecessor cannot read. It took two releases, both on
13 November 2026.

1. *3.0.21 understood owners and changed nothing.* It rebuilt the tables
   under the wider key in one transaction and kept a unique index on the old
   key, so the previous binary's statements still held if it failed
   probation. Clients and repair workers started sending `owner`; the hub
   started keying by it.
2. *3.0.22 accepts a second owner.* A server begins to accept one only after
   its own update has passed probation, and drops the unique index on the old
   key at that moment, not at install: a candidate that fails probation
   returns a store laid out as before.

Not built: the third step, in which a request without an owner is refused and
the fallback above is removed. Every release since 3.0.21 sends the owner.

`go test ./internal/store -run TestIndexCopy -v` with `RN3_STORE_INDEX_COPY`
set to a copy of a node's `index.sqlite` still checks the table rebuild on a
real index, and `go test ./internal/collector -run TestPlacementCopy -v` with
`RN3_PLACEMENT_COPY` does it for a hub's `placement.sqlite`. Neither changes
the file it is given.

### Mutable state without mutable files: roots and snapshots

Tahoe's mutable files exist to let several uncoordinated writers update one
object. Backup has one writer per device, so all of that machinery is replaced
by a signed, versioned root record per device, and the rest is immutable
objects. In the agent that one writer is one package, `internal/head`: a
backup run, a conversion and the S3 interface hand it a change, and nothing
else writes a root.

**The root record.** One per device: `{written_at, index_cap, note}`, where
`index_cap` is the read capability of the device's index object and the note
is optional, encrypted as a whole under the root key derived from the member
secret so servers never see capabilities. The envelope `{network, member,
device, version, ciphertext}` is signed by the device key and carries the
device certificate. A server accepts it only from that same device, keeps the
highest version per (member, device) plus the previous 10 versions, and
refuses a lower one. Under a retention lock it also keeps the newest root of
each day for the lock's days. The note is where the S3 interface keeps the
changes that wait for the next snapshot
([RFC 0003](0003-s3-interface.md)); what a note names is referenced, as what
a snapshot names is.

Writes and reads use explicit quorums over the S storage servers listed in the
manifest. `PutRoot` sends to every live server and is confirmed when W
servers acknowledge it, W being a majority of S; the backup run is not marked
complete until then, and the agent keeps retrying the rest. `GetRoots` queries
every server, takes the highest version per device, and reports how many
answered. Any S minus W plus 1 answers are guaranteed to include one that holds
every confirmed root, so a backup run and a cleanup build on nothing less
(`Roots.Trusted`), and a root of this device that does not open is never
written over. Each
device also remembers the last version it confirmed and refuses to treat a
lower one as its own. A root that never reached W belongs to a backup that
never completed; the objects it alone references are protected by the 7-day
rule and the pending set under Deletion.

**The index object.** An immutable object listing the device's snapshots: for
each, the capability of its top directory object, the time, the folders it
covered, the byte counts. It is rewritten on every backup; old
versions become unreferenced and are deleted by the owner's cleanup job. A
listing has entry version 1, 2 or 3, decoded strictly; version 3 is a listing
in pages, for a bucket of many thousands of keys, so that a change rewrites
a page and not the whole.

**Directory objects.** A snapshot is a tree of immutable directory objects, one
per folder, each listing its children with an entry format that carries its
own version: name, kind, size, mtime, mode as defined under Backup and restore,
and either a read capability, a link target, or the inline bytes of a tiny
file. Because objects
are convergent, an unchanged folder produces the same directory object on every
backup and costs nothing new; only the path from a changed file up to the top
is rewritten. Partial restore walks the tree without downloading what it does
not need.

**Single writer, many devices.** Each device owns its root and never writes
another device's. A member's data is the union of their device roots; restore
on a new device lists every root of the member and picks from any of them.
Retiring a device is revoking it, which needs the phrase and no manifest
change. The root of a revoked device goes on keeping its objects alive for 30
days, the tombstone window, and for no longer: after that the cleanup leaves
it out, and the objects only that root referenced become garbage. That is
also how the root of a lost device goes. Not built: a way for another device
to take the snapshots of a retired one into its own index. A bucket of the S3
interface can be taken over by another device; a backup set cannot.

**What this buys.** No write collisions, no version negotiation, no mutable
share format, no server-side lease to keep a root alive. A root's liveness is
the member's active status; everything reachable from a root is live;
everything else is garbage the owner may delete (see Health).

### Backup and restore

The backup job is the product's main feature and is written against the
engine interface, never against the engine. It scans, deduplicates, uploads,
and publishes a root, with every step resumable.

**Scan.** For each configured folder, walk the tree honouring excludes. For
each file, look up the scan key defined under Change detection in the device's
local database;
a hit reuses the recorded capability without reading the file. A miss hashes
the file with BLAKE3 and looks the hash up in the local database first, so a
moved or renamed file costs a read and no upload (F17). If the
hash is new to this device, the job asks the engine with `Has`, a `HasShares`
query by storage index, so a file already uploaded by another device of the
member costs nothing.

The local database records, with each capability, the encoding it was
written with. A row whose encoding differs from the current one is a miss:
the file is hashed again and looked up under the current encoding. Rebalance updates the rows of every object it re-encodes before it
re-publishes. Without this rule a conversion reaches 100% and regresses at
the next run, which the network learned on RedundaNet 2 in 2026.

**Change detection.** The scan key is path, size, mtime, change time (ctime on
Unix, ChangeTime on Windows) and file id: inode and device on Unix, the file ID
on NTFS and APFS. Where no stable id exists, on FAT or a network share, the key
falls back to path, size and both times. Change time catches a file rewritten
in place with its mtime restored, which Tahoe's backupdb also checked.
Each run also re-hashes a rolling 1% of hits, oldest first, so a file that
defeats every timestamp is still caught within about a day of runs.

**Confirmation.** A file seen in the last snapshot is not asked of the
servers on every run: its root references it. But a server can lose a share,
or have reported one it did not hold, and below k shares only the owner's
device can store the object again. So each run also asks the servers for the
objects of the unchanged files they have not answered for in 13 days, oldest
first, one part in 14 of the known paths and at most 20,000 in a run. When
fewer than k shares are left, the device forgets what it remembered of the
object, hashes the file and uploads it. That is concluded only when enough
servers answered: an object placed in full survives the loss of n - k shares
and one server holds ceil(n / S) of them, so that many servers may be silent,
one on a 2-of-3 network. Waiting for every server would wait for ever where
one is switched off. With more silent, nothing is concluded and the file keeps
its turn. A wrong conclusion costs an upload of shares that turn out to be
surplus, which the hub releases.

**Per-file failures.** A file that cannot be read, because it is locked, its
permission is denied or it vanished mid-read, is skipped, counted, listed with
the reason and retried next run; it never fails the snapshot. A snapshot with
skipped files is published with the count, and the local page and `backup
list` show it by reason. Permission errors are counted apart,
because on macOS they mean the app lacks a privacy grant: a folder is checked
for access from inside the running service before it is accepted as a backup
set, and a folder that becomes unreadable is counted as skipped instead of
looking empty. Volume Shadow Copy is out of scope on Windows, since it needs
administrator rights; a file held exclusively open is skipped by the rule
above.

**File kinds.**

| Kind | Backed up as | Restored as |
| --- | --- | --- |
| Regular file | Content, size, mtime, mode | A file with its mtime and mode |
| Directory | A directory object | A directory, its mtime set after its children |
| Symlink | The link target as text, never followed | A symlink on Unix; on Windows when the account may create one, otherwise reported and skipped |
| Hardlinks | Each path as its own file; convergence stores the content once | Separate files |
| Sparse file | Its full content: holes are read as zeros and stored as data | A regular file, not sparse |
| Cloud placeholder (OneDrive online-only files on Windows, evicted iCloud Drive files on macOS) | Skipped and counted as "not on this computer", never pulled down | Not applicable |
| Device, socket, FIFO, Windows reparse point other than a symlink | Skipped and counted | Not applicable |

Mode is the POSIX permission bits; on Windows only the read-only attribute is
recorded and restored. Extended attributes, ACLs, resource forks and ownership
are not in version 1 of the entry format, which is versioned so they can be
added. Each platform ships a default exclude list for caches and the cloud
providers' own databases.

**Names.** A name is stored as the bytes the filesystem returned, with a flag
saying whether they are valid UTF-8. Restore maps names the target cannot
hold, such as invalid UTF-8 on Windows, reserved names like `CON`, trailing
dots or forbidden characters, to a deterministic escaped form and reports each
mapping. Names that collide on a case-insensitive or normalizing target are
detected before any write; one is renamed with a suffix and listed. A restore
with any mapped, renamed or skipped entry reports "complete with exceptions",
never plain "complete".

**Clocks.** Every age rule uses the clock of the server that applies it: the
7-day immunity runs from the server's own `last_touched_at`, tombstones and
grace periods from the server's own records. A root's `version` is a counter
the device persists, not a time; after a lost database it is recovered as the
highest version `GetRoots` returns plus one. Device certificates carry an
issue time and no validity window, so a Pi that boots without a real-time
clock cannot fail them. Snapshot times are the device's own clock and are shown
as such.

**Chunking.** Files above 64 MiB are split into 64 MiB chunk objects at fixed
offsets, and the directory entry holds the list of capabilities. Dedup is
therefore per whole file and per fixed chunk, not content-defined: an edit in
place re-uploads only the chunks it touched, but an insertion shifts every
later chunk, so a 2 GB file that grows at its start each day is uploaded again
each day. That is a deliberate choice for simplicity; content-defined
chunking would be a new version of the entry format. The
chunks bound the cost of a lost connection: on a 0.5 Mbit/s uplink a 32 MiB share takes about nine minutes, and
`PutShare` resumes by offset for a share the server already holds partially,
so no transfer restarts from zero.

**Upload.** Each object, a small file or one 64 MiB chunk, is read once into
a spool file on the device, and everything is computed from that copy: the
plaintext hash, the key, the ciphertext, the shares, the share roots and the
descriptor. A first pass over the spool computes the roots; a second
regenerates the identical blocks and sends them, so memory holds one segment at
a time and the disk holds 64 MiB per object in flight. If the plaintext hash
differs from the one the scan recorded, the file changed in between and goes
back to the scan queue, so an object can never sit under a key that does not
match its bytes. Shares go to n servers chosen by placement: distinct servers,
distinct members where the network has enough of them, then free space and
recent success. Fewer than n eligible servers means the object is written to
what is there if that is at least k, recorded as under-placed and left to
repair; fewer than k pauses the backup (see Free space under Ownership).
A run stores several files at the same time, up to eight and no more than
32 MiB of them together, within the bandwidth cap.

**Publish.** Directory objects are built bottom-up, the new index object is
written, and `PutRoot` publishes the new version. At the end of every run,
including an interrupted one, the job publishes what it has fully uploaded: a
snapshot of the subtrees whose every file is stored, marked partial and dated
by the scan's start. A first backup on a slow uplink therefore has a restore
point after its first evening, and its early objects are referenced by a
published root from then on. The next run continues from the queue in the
local database. Retention counts a partial snapshot like any other until a
complete snapshot of the same day exists, which replaces it.

**Retention.** A policy per device, with defaults: everything for 7 days, one
per day for 30 days, one per week for 12 weeks, one per month for 12 months.
Pruning drops snapshots from the index; deletion of what they alone referenced
is the cleanup job's work, with the rule that an object touched in the last 7
days on the server's own clock is never deleted, so a device that is mid-backup
cannot have the objects it is uploading or reusing removed by another device of
the same member running cleanup.

**Restore.** From any device of the member: list roots, pick a device and a
snapshot, pick folders or files. Directory objects are fetched down the chosen
path only. Each share number is asked of the holder that answers fastest,
and any k shares that verify are enough, so one slow or silent home uplink
does not hold a restore. Each file is
rebuilt from those k shares, verified block by block and
against the ciphertext hash, decrypted, checked against the key in its
capability by recomputing the convergent key from the plaintext, and only then
written with its mtime; a mismatch is reported and never written as the file.
A file that exists is left alone and the restored copy is written beside it
with `.restored` added to its name, unless the member asked to overwrite.

Writes are safe by construction. Each file is written under a temporary name
in its target folder and renamed when complete, so a half-written file never
carries the real name. Nothing is written outside the folder given, and a
symlink in the restored tree is recreated as a link and never written
through. Mode is
applied after the data and directory mtimes after their children; ownership is
not restored. Not built: the pause of a backup set whose folder is being
restored into, and a check of free space before the first write. A restore needs the recovery phrase and the network descriptor,
nothing else, which is the test of F15.

**Restore test.** Weekly by default and unattended (F16a): from the
device's stored keys, the app reads back the files that no test read for
longest, from the newest snapshot of every backup set, into a temporary
location, for ten minutes unless the schedule says otherwise, so that test
after test walks through everything the sets hold. It checks each file
against the key in its capability as every restore does, compares it with the
source file when that file is unchanged since the snapshot, and reports on
the local page; the status page shows per member how many weeks in a row have
passed. It runs on headless devices too, and reads a device's buckets of the
S3 interface in a pass of its own. Proving the paper copy is the separate, member-started phrase
check under Identity and keys (F16b).

**The local database is a cache.** If it is lost, the device rebuilds it from
its index object and by re-hashing local files; nothing on the grid depends on
it.

### Health: census, check, repair, rebalance, deletion

Durability is measured, not assumed. The pieces below replaced Tahoe's lease
crawler, the client-side sweep and the usage meter with a model where the
server knows what it holds and the network repairs itself.

**Census.** Each storage node streams `(storage index, share number, owner,
size, k, n, descriptor hash)` deltas of its complete shares since a generation
out of its SQLite index, plus its tombstone records, and every device sends
each hub a heartbeat every minute with its version, free space and storage
state. The hub keeps the grid-wide placement table and computes per-object
copies against each object's own n, under-placed objects, the objects whose
encoding differs from the manifest's, usage per member and per server. The
status page's usage column comes from servers. No single server's row decides
what an object is: its descriptor, and the k and n it is counted by, are the
ones most of the servers that hold it report, a vote a server. A row that says
another pair, or a share number that pair has no room for, is left out and the
object is counted with the conflicts, and where no majority says one pair the
object is not counted as placed. Where the servers report different sizes for
an object's shares the hub plans with the middle one.

**Check.** For one object, `HasShares` across servers against n, plus the
integrity state servers report. In the background every server re-reads its
shares at a bounded rate (full pass per month, under 1% CPU) and records
`verified_at`; a share that fails its hashes is removed, reported, and becomes
a repair task.

The re-read takes a month to reach every share, and a share whose file is not
on the disk at all need not wait for it: once a day a server looks whether
every row of its index has its file, without reading any, and drops the rows
that do not, which the census reports as removals. Only a file the disk says
does not exist counts. The marker is checked before and after the look, and
when more than a quarter of the index (and more than 16 rows) has no file the
server drops nothing and logs it: that is a wrong or damaged disk, not a wrong
index.

**Down and dead.** A server is down when its census heartbeat has been
missing for 10 minutes; its shares still count toward placement, because
home servers reboot and lose power. It is dead
after `repair_after_hours` without a heartbeat, three days by default, or at
once when the manifest retires it. Only shares on dead servers, shares that
failed an integrity check, and objects that never reached n are repaired; a
server that comes back from the dead counts again, and the surplus that repair
created is released as described below.

**Repair without the owner.** The collector on the scheduling hub turns
objects that need repair into tasks. An object that never reached its target
becomes a task only after a quiescence window of 24 hours short of it, so a
slow first backup that is still sending its shares is never repaired under the
client's feet; shares lost to a dead server or to a failed integrity check
become tasks at once. Each task names the storage index, the missing share numbers and
the target servers, carries an expiry, and is signed by the hub's device key;
the hub hands it to a storage node that volunteers as a repair worker. The
worker fetches the descriptor and k shares from holders, regenerates the
missing share numbers, verifies them against the signed share roots, and stores
them on the named servers, which check the task before accepting. The receiving
server accounts the bytes to the owner, and repair writes may exceed the
owner's budget and the per-server cap, using the reserve, but never a server's
free-space floor. When no live server has room above its floor, repair waits
and the status page says that it is waiting for a storage device, which tells
the community to add disk. The hub plans within what a server takes: an
object under an encoding the network does not repair gets no task, and no
task gives a server more share numbers of an object than the server would
keep. An object whose task failed is tried again after ten minutes, twice as
long after each further failure in six hours and up to three hours, and after
the objects none of whose tasks failed. The owner is never involved, so a member away for six
months stays fully placed. If no hub is up, repair pauses and durability is
unchanged in the short term.

**One scheduler.** Repair tasks come from one hub at a time: the first hub in
manifest order that is live. The others keep their collectors for the status
page and take over scheduling when the first has been gone for 10 minutes, so
two hubs never assign the same share twice.

**Surplus.** When a dead server returns, or two tasks overlapped, an object has
more than n complete holders. The hub lists the surplus, and a holder releases
its share only after it has itself confirmed, by asking them directly, that n
other servers hold complete shares under the same descriptor hash. A lying hub
can therefore waste a release request, never a needed share. Under a
retention lock a surplus share is given up only on the word of servers that
have been listed for the lock's days.

**Small networks.** A network with fewer storage servers than n places shares
on every server and doubles up the remaining share numbers, at most
ceil(n / S) per server, never on fewer than k distinct servers, and in a
repair never more on one server than that server takes (see "Who may store
what"). `redundanet
validate` refuses k greater than the number of storage servers and warns when n
is greater. The collector's target for an object is min(n, servers not dead),
so a two-member fork is not shown in permanent repair on its first afternoon.

**Rebalance.** When the community changes k-of-n, the hub lists the objects
whose census encoding differs from the manifest's. Re-encoding makes a new
object with its own key, storage index and descriptor, which only the owner's
devices can produce, so rebalance runs there, every six hours and on
`backup rebalance`, each device converting what its
own roots reference: fetch k shares, decode, re-encode under the new
parameters, upload, update its local database, re-publish the directory objects
and the index. The old objects become unreferenced and the cleanup job retires
them through the normal two-phase deletion, snapshot by snapshot as each is
converted. A change of encoding is declared in the manifest as a transition,
`{from, to, deadline}`; until the deadline, servers account shares in the old
encoding at zero, so a member near budget can convert without first deleting
anything. After the deadline old-encoding shares count again. The status page
shows the conversion as a progress bar. The live network changed from 2-of-3
to 2-of-4 this way, with a deadline of 17 December 2026.

**Deletion.** There are no leases and no expiry. An object lives while a root
of a listed member references it. Deletion is the one irreversible act in the
system, so it obeys one invariant and happens in two phases.

The invariant: nothing is deleted while any device of the member has uploaded
or referenced it recently, or can still publish a root that references it.
Three mechanisms carry it:

- Servers keep the clock. Every `PutShare` and every `HasShares` hit from an
  authenticated device of the owner sets a server-side `last_touched_at`, and
  the 7-day immunity is measured from that, not from the first upload. An
  object a device is reusing through dedup is therefore never old.
- A cleanup looks the other way too. A backup run references what it stores
  only when it publishes its snapshot, so a run longer than the 7 days is not
  covered by the immunity alone. Before a cleanup deletes anything, it asks
  the servers to take the delete token off every object the snapshots
  reference that a server holds under one, which they do within the 30-day
  window; and a device whose backup run took 6 days or more runs its cleanup
  at once when the run ends. The plan had a pending set here, the storage
  indices of a run in progress published to the servers every few minutes;
  that is not built.
- A cleanup that is not sure deletes nothing. It needs the root quorum above,
  stops when a root, a note or a directory cannot be read, and refuses to
  delete more than half of what the grid holds unless the reachable set is
  still about as large as at the last cleanup that completed.

The two phases: the owner's cleanup job, which needs the root quorum above,
computes the reachable set over all of the member's roots and their notes and
sends a delete token `{network, member, device, storage index, descriptor
hash, issued_at}` signed by the device key. A server refuses a token issued before
the object was last touched, so a captured token cannot delete a copy uploaded
again later. A server does not delete on it; it marks
the object tombstoned and stops serving it to anyone but the member's devices.
Any device of the member can clear the tombstone for 30 days, and the census
reports tombstones so the status page shows them. After 30 days the server
purges the share and keeps the tombstone record: repair writes for that storage
index are refused, an upload from a device of the owner clears it, and the
census keeps reporting it, so the collector never schedules repair for a
deleted object. The record goes when no server reports a share of that storage
index any more. Objects touched in the last 7 days refuse a token outright.
A holder that was offline during a cleanup still holds its share: the cleanup
lists what every server holds for the member, so the next one that reaches
that holder sends the token then. A late token is safe, because a server
refuses one issued before its own `last_touched_at`. Where the manifest sets
a retention lock, the 30 days are the lock's days when those are more.

Membership-driven deletion never acts on absence. A server that finds a
member `leaving`, or no longer listed, records `first_seen_missing` for that
member and purges their shares and roots only when its own clock shows
`grace_days` elapsed since then and the current manifest still marks the
member leaving or lacks them. A member who reappears, through a revert or a
mistaken merge, clears the record. A broken manifest on main therefore costs
availability for at most one sync and data never.

A corrupted or lost local database cannot cause a wrong deletion, because the
reachable set is computed from the grid, not from the local cache.

**What the status page says.** Per member: usage as servers see it, last
backup, last verified restore and the weeks in a row a restore test passed,
objects under-placed. Per device: version, how it is reached, and for a
storage device its shares, bytes, free space and last integrity pass.
Overall: one line (everything stored is fully placed; repairing or waiting
for a storage device; some objects need attention).

**The public projection.** The page and `status.json` are public, so what they
carry is a list, not whatever the collector holds. Public: per member, usage
against allocation and the dates of the last backup and the last
verified restore; per device,
the figures above; overall, counts of objects per number of copies. Kept on
the hub: storage indices, owners per object, per-device liveness and address
candidates. Kept on the member's own device: file names, folders and anything
inside a snapshot. A fork inherits the same list.

### Hub

`redundanet hub` is the same binary on a Linux server, listed in the manifest
by its device key. It is useful and untrusted at the same time: it cannot read
data, admit a member or impersonate a device, and the design is checked against
the case where it lies.

| Role | What it does | What it sees |
| --- | --- | --- |
| Rendezvous | Holds each device's address candidates and hands them to peers that want to connect | Device keys, IP addresses, liveness |
| Relay | Forwards QUIC packets between two authenticated devices when no direct path exists; meters bytes per device | Ciphertext and volumes |
| Status collector | Receives census streams from storage nodes and heartbeats from every device; keeps the placement table; schedules repair; renders the page and `status.json` | Storage indices, owners, sizes, versions |
| Mailbox for pairing | Passes the sealed frames of a pairing between two devices that are not on the same network | Ciphertext |
| Revocations | Keeps the signed device revocations it is sent, ends the channel of a revoked device, and sends the list to every device that connects | Public records |

Not built, of the plan's roles: the directory that mirrors the manifest and
the release index, and the join endpoint. Agents fetch both files from the
repository, and a join request is an issue (see Membership).

**Several hubs.** A network lists as many hubs as it likes; devices keep a
channel to all of them and ask them in turn for a peer. The status collector
runs on each, so the page is served by whichever is up; repair scheduling runs
on one of them at a time (see Health). The relay needs a public UDP port and a
TCP port, which a proxied platform may not offer, so a plain server is the
reference deployment. The live network has one hub.

**State.** SQLite for the placement table and its history; the hub's device
key is its only secret. Nothing on the hub is needed to recover any member's
data.

### Local API, CLI and UI

The agent serves an HTTP API on `127.0.0.1:4470` only; the CLI and the web
page are its only clients, and both are thin. There is no LAN binding. The
CLI signs its requests with a secret kept in the data directory, readable
only by the agent's user, and never sends it. A headless node is managed with
the CLI over SSH, or with the page through an SSH tunnel, which keeps every
byte encrypted.

**Another device of the member.** A member looks at one of their
devices from another: `redundanet open DEVICE`, or the link beside the device
on the page. The device looked at serves no page. The share protocol has two
requests for it, `view` and `act`, which every device answers for a device
certified for the same member and for no one else: `view` returns the status
the device's own page shows and its last log lines, `act` starts one of three
named things, a backup, a restore test or an update check. The asking device
draws the view inside its own page and session, so the loopback rule and the
browser guards below are untouched. Restore, settings, pairing and everything
that takes the phrase have no request and stay on the device itself.
`--no-remote` turns the answers off on a device. A seat and a storage node
that holds no key are answered nothing.

**Browser safety.** A page on loopback is still reachable by any website the
member visits, through forms that post to `127.0.0.1`. So `redundanet open`
prints a one-time link that sets an HttpOnly, SameSite=Strict session cookie;
the page lives under the session's own address, and its links are relative;
every state change also carries a per-session CSRF token; the API answers only
requests whose Host is `127.0.0.1` or `localhost` and, for posts, whose Origin
is the page itself; and no GET request changes anything. The page takes no
inline style or script. These are the guards Syncthing's interface has, and
the threat table lists the visited web page and another local user as
adversaries.

**Web page.** Server-rendered HTML with one small script of the page's own,
in the visual language of the status page and in ten languages. Before the
device has an identity it is the setup: phrase, roles, the join request. After
that it has seven views: Overview, Backups, Restore, Devices and network, S3,
Settings and Advanced, which holds the log and the diagnostics bundle. It is
the product's interface; the tray application the plan left for later is not
built.

**CLI.** `redundanet` with `agent` (runs the daemon), `service` (install,
uninstall, status), `hub`, `setup` (identity, service and join request in one
go), and client commands that only call the API: `status`, `backup`,
`restore`, `device pair` and `device revoke`, `s3`, `seats`, `update`,
`logs`, `diagnostics`, `open` (prints a one-time link that logs the browser
into the local page). Commands that do not go through the API: `identity`,
`join-request`, `network`, `node` (a Linux storage node's layout), `reset`,
the operator's `operator`, `validate`, `manifest`, `release` and `report`,
and `pod` and `migrate-node`. `docs/cli.md` has every one.

### Service integration, packaging and self-update

**Packaging.** One static binary per target, built in CI from one commit by
one script, `scripts/build-agent.sh`, which takes only the version:
`windows/amd64`, `darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`
and `linux/arm`. Release assets are an archive per target and a checksum
file. What agents trust is the release index, `releases/index.yaml` with
`index.sig`: every release, its channel, and per target the asset with its
hash and size, signed offline with a release key whose public half is in the
source of every build. The maintainer builds the tag again on the laptop with
the same script and signs only when every binary on the release equals the
one built there. The source can list several release keys and a quorum of
them; today it lists one. The release key rotates only through its own chain:
a rotation record signed by the current release key and published in the
index. Neither the manifest nor the operator key can name a release key, so
neither a repository account nor a stolen operator key can make a single
agent run a binary. If the release key is lost rather than stolen, there is
no automatic recovery: members install the next binary by hand, announced out
of band, which is the price of that separation. The key lives offline and CI
never holds it.

**Operating system signing.** Not active. The release workflow signs for
Windows and notarizes for macOS once the secrets for it exist, and they do
not: the binaries ship unsigned, the installers fetch them from a script, and
the index is the verification. A binary a member downloads in a browser meets
the system's warning: on macOS "Open Anyway" in System Settings, Privacy and
Security; on Windows SmartScreen's "Run anyway". The plan wanted both paid
for before the first device on another platform installed.

**Service.** On a computer, installed and run as the user, no administrator
rights:

- macOS: a launchd user agent in `~/Library/LaunchAgents`.
- Linux: a `systemd --user` unit, with lingering enabled where the system
  allows it so that it runs without a login.
- Windows: a Task Scheduler task at logon.

A storage node is a Linux machine. The one-line installer, run as root,
installs a system unit under a dedicated user, `redundanet3`, which owns the
binary it runs so that the updater can replace it; root keeps a copy of its
own at `/usr/local/bin/redundanet3` for the commands an administrator types.
The Raspberry Pi image is the same layout, installed ahead.

**Storage on a computer.** `setup --storage` makes a computer a storage
device under the user's own service. A launchd user agent stops at logout,
and a Windows logon task does not start until someone logs in, so such a
device stores only while its member is logged in. That is fine for a laptop
and wrong for an always-on machine. The plan's answer for those systems, one
administrator step that installs a LaunchDaemon or a Windows service under an
account of its own, is not built: the always-on machine is the Linux node.

Data lives in the platform's user directories (XDG on Linux, Application
Support on macOS, `%LOCALAPPDATA%` on Windows), and under `/var/lib/redundanet3`
on a storage node; the storage directory is wherever the member points it,
with the on-disk marker that ties it to the node.

**Self-update.** The agent checks the signed release index hourly, at the
address in its source. It accepts an index only when the quorum of its own
release keys signed it, or keys their rotation chain reaches, and only with a
revision at least as high as the last one it saw. A release is applied when
its version is above the running one and not marked withdrawn, and when the
manifest's `min_version` or the member's channel asks for it; `min_version`
selects among signed releases and never names a binary. A member may pick the
`stable` or `early` channel in settings; both are entries in the same signed
index.

The update runs in two stages, so a binary that cannot start can never strand
the node. The running agent stays in charge as supervisor: it downloads the
release, verifies it against the index, and starts the new binary in
probation with the storage and the local API handed over. The new binary must
pass the health check within two minutes: local API up, storage index
opened, and the hubs and peers the node reached before the update reached
again, a relative check that a fork's first member with no peers also passes.
Only then does the supervisor commit, by renaming the new file into place, a
rename that works on Windows for a running executable, and exit in favour of
the new version; the previous binary is kept as `redundanet.old`. If the new
binary crashes, hangs or fails the check, the supervisor stops it and carries
on. A candidate that ran out of time is tried again after a backoff, six
hours and then a day; one that exited or failed three times waits for
`redundanet update retry VERSION`, or for a manifest revision whose
`min_version` asks for it again. The version of every device is in its
heartbeat, so the status page shows it. The hub updates itself the same way,
with probation on the same ports.

### Security model and threat analysis

The model is the one RedundaNet 2 lived by, with two upgrades: servers
can verify ownership, and the transport authenticates devices instead of
hosts. Anonymity is not a goal and the document says so: a network observer
learns who talks to whom and how much.

| Adversary | Can | Cannot | Why |
| --- | --- | --- | --- |
| A storage host, curious or malicious | See ciphertext, sizes, owners and timing; delete or corrupt the shares it holds | Read a byte of content, alter a share undetected, forge a share's owner, inflate another member's usage | Per-object keys never leave the owner's devices; hash trees are verified on read; the descriptor is signed by a device certified for the owner |
| A malicious member | Fill their own quota with garbage, hammer servers with requests, as a storage member register a descriptor of its own under a storage index it saw announced, which costs it budget and holds up nobody's upload (see "Shares keyed by owner and storage index"), volunteer as a repair worker and do repair badly, which the receiving server catches before it marks the share complete | Read, delete or overwrite anyone else's objects; store shares of another member's objects without a signed repair task; store past `quota_headroom` times their budget; exceed their budget without the status page showing it; store under another name | Capabilities are the only access; delete tokens and roots are signed by a device certified for the owner; the per-device rate limit and the social process handle abuse |
| A compromised hub | See the metadata the collector sees, drop or delay relayed traffic, publish a false status page, hand out wrong address candidates, after which connections fail rather than being misdirected, issue repair tasks that place surplus copies of real objects, under an encoding the network repairs, no more share numbers on a server than placement gives one (one where the network lists 2n - k servers or more) and charged to their owners, which the census shows and the surplus rule removes | Admit a member or forge a manifest, revocation or release; read a share; impersonate a device; delete anything, including through a surplus release, which each holder confirms itself; withhold for good a revocation that the member's agent also sends to every storage server and the operator adds to the manifest | Manifests, revocations and releases carry signatures by keys the hub does not hold; revision numbers stop rollback; devices authenticate each other end to end. The hub holds no key but its own |
| An anonymous poster | Open a join request, which is a public issue anyone with a GitHub account can open, and have the workflow open a pull request for it | Be admitted: nothing takes effect until an operator has read the request, signed and merged | The jobs that run for a stranger's issue hold a read-only token; the job that opens the pull request takes only the manifest from them |
| A compromised repository account | Change the files on main; stop signed manifests from being published, which only delays changes; hand a first install through the one-line installer a binary of its choosing, since the script checks the archive against the index as served and not the index's signature | Change what any node runs: admit a member, change k-of-n, mark a member leaving; install a binary; read data; impersonate a device | Agents apply only manifests signed by an operator key pinned at join; release keys rotate only through their own chain; branch protection, review and 2FA stay as the first line |
| A stolen operator key | Sign a manifest: admit a member or a device, change k-of-n or allocations, mark members leaving, replace the operator keys | Install a binary; read data; delete anything inside the grace period, which servers measure on their own clocks | Release keys are separate; deletion waits for the grace on every server, time enough to notice a signed manifest nobody merged; a quorum of operators, where a manifest sets one, takes that many keys ([RFC 0002](0002-maintainer-quorum.md)), and the live network sets none yet: there, recovery is a new network descriptor sent out of band |
| A lost or stolen device | Read everything of that member when the device holds the key, which is what the member's own device is for, and nothing of it when it is a storage node paired without the key or a seat; write and tombstone as that device until revoked; after revocation, still decrypt any share of the member it obtains some other way, since the member secret is the same on every device and is not rotated | Certify devices, revoke the member's other devices, write another device's root, purge anything within 30 days of tombstoning it, act after revocation, read other members' data | The member signing key is never stored on a device; revocation needs the phrase and reaches servers directly; deletion is two-phase; a stolen phrase means a new identity |
| A compromised release pipeline | Put a malicious binary on a release | Have it installed by an agent | The index is signed with an offline key that CI never holds and whose public half agents already hold, and only after the maintainer's own build of the tag gave the same bytes; the index can withdraw a version |
| The network path | See QUIC flows to hubs and peers, their volume and timing | Read or alter anything | TLS 1.3 between device keys; the relay forwards ciphertext |
| A web page the member visits | Send requests to `127.0.0.1` from the member's browser | Change a setting, certify a device or start a restore | Session cookie with SameSite=Strict, a CSRF token on every change, Host and Origin checks, no GET that changes state |
| Another user or process on the same machine | Connect to the loopback port | Use the API | Every request is signed with the secret the CLI reads from a file only the agent's user can read, or carries the session |

**Primitives.** Ed25519 for every signature; TLS 1.3 for every connection with
the device key as the certificate (see Wire identity); AES-256-GCM, chosen
at G0, per segment under a per-object key, with ChaCha20-Poly1305 as the
format's alternative cipher id; BLAKE3 for hashing and keyed derivation; HKDF for deriving keys from the
seed; BIP39 words for the phrase. All from standard or widely audited
libraries; nothing custom. Key sizes and the format version are in every
header so they can change.

**The rules that rest on trust.** Principle 5 promises they are stated, and
the design enforces none of them, so every network writes them down. The
repository's `COMMUNITY.md` is the live network's, and a network of its own
writes one like it and keeps it beside its manifest, covering at least:

- what members agree to store, and that hosts hold ciphertext they cannot read;
- who may propose a member's removal, on what grounds, and who decides;
- when a member who has gone silent is marked `leaving`, with a default of 90
  days without any device seen and no answer to the operators;
- what a host does when served a legal demand: it can hand over ciphertext,
  owner identities and sizes, which the threat table already lists as visible
  to it, and nothing else, because it holds nothing else;
- who holds the operator key and how a second operator is added.

The live network's is filled in but for two rules it marks as still to
confirm: removal against a member's will, and after how long a silent member
is marked `leaving`.

**What is deliberately weaker than it could be.** Servers see owner identities
and object sizes, because accounting and repair need them; a member's number
of objects and their sizes are visible to the servers that hold them and to the
hub. Hiding that would cost the quota enforcement the community asked for.

### Migration: how RedundaNet 2 ended

The plan was a migration in three gated steps over a year, with no flag day:
the agent beside the old stack as a control plane that carried no data, then
the native grid beside Tahoe, then 120 days in which members moved at their
own pace before the old servers stopped. It did not go that way, and this
section says what happened.

**The engine was in the first stable release.** The agent ran as a control
plane alone for days, on the early channel from 2 November 2026, and 3.0.0,
on 5 November 2026, had the identity, the mesh, the native engine, backup and
restore together. So a member on another platform could store data from the
first stable release, and the months the plan put between its phase 1 and
its phase 2 did not pass.

**What was done as planned.**

- *A transitional manifest.* Main carried every v2 key verbatim beside the v3
  keys, and each reader ignored the other's half. Revision 10 removed the v2
  half; the parser still sets those keys aside so that an older revision
  reads.
- *Identities.* Each member made a phrase on their own laptop, and a node's
  device key was certified from there, so the phrase never reached a node.
  The plan's attestation, the new member key signed with the member's old GPG
  key, was part of the join process until RedundaNet 2 ended.
- *The agent beside the stack.* On a node that ran RedundaNet 2 the agent is
  a host service on the host's network, with no access to the Tahoe
  containers or the tinc namespace. It never speaks to Tahoe: there is no
  bridge and no adapter.
- *No share was converted.* Data reached the native grid by a new backup from
  its sources. A bit-exact reimplementation of Tahoe's formats was the one
  piece of work that could lose data, and it was never written.
- *`redundanet migrate-node`.* It retires the Docker stack on a node. It
  refuses while the folder the old backup pushed is not held by a native
  backup set with a complete run and a passed restore test on that device, or
  while the agent has no hub, unless told `--force`, in which case the plan
  names what is lost; on a node that holds no key it stops unless forced,
  since such a node has no backup set. Then it stops and removes the
  containers with one `compose down` through the installed compose file, its
  override and `.env`, every container at once, and marks the node in the
  agent's data directory. The compose files, the `.env` and the Tahoe share
  directories stay on disk, and `migrate-node --rollback` is `compose up`
  with the same files, tinc first. The Tahoe services share tinc's network
  namespace, so the stack is only ever taken down and brought back whole.

**What was not.** There was a flag day. RedundaNet 2 ended on 13 November
2026, eight days after 3.0.0, when its two hubs, which were the VPN entry
points and the Tahoe introducers, were shut down: no 120 days, no countdown
on the status page. The old grid no longer connects, and what was stored only
there can no longer be read through it. A member's own files are on their own
disks as before, and a member who had not moved backs them up again
(`docs/migration.md`). The gates G1, G2 and G3 were never run as gates.

**What is left of RedundaNet 2 in the repository,** on purpose: the parser's
tolerance for the v2 keys; `migrate-node`, for members whose nodes still run
the old containers; and the name `redundanet3` for root's copy of the program
on a storage node, because a node that ran RedundaNet 2 has the Python
`redundanet` on PATH. The code itself is in the history at the tag `v2.7.40`.

### Language and library choices

Decided at G0, and what the agent is written in: Go, with the transport
behind an interface so the one place where Rust is tempting (iroh) can be
revisited if the path layer ever earns it. The reasons are about a solo maintainer shipping on three platforms, not
about the languages themselves; the spike settled it in practice, with the
transport, the relay and the benches written in Go in a day and
cross-compiled to every target without cgo.

| Concern | Go | Rust |
| --- | --- | --- |
| Cross-compilation to six targets | A flag per target, one CI job | Native runners or a cross toolchain per target |
| Transport | quic-go for QUIC, plus a path layer of the agent's own that holds a relayed and a direct connection to a peer and punches and searches for the direct one, and a relay with a TCP fallback: about a thousand lines in the spike, several times that in the agent; libp2p as the heavy alternative | iroh gives QUIC, relay, hole punching and path selection in one crate, with self-hosted relays |
| Erasure coding | klauspost/reedsolomon, SIMD on x64 and arm64, the fastest implementation in common use | reed-solomon-simd, comparable |
| Cryptography | Standard library for AES-GCM, Ed25519, TLS 1.3; x/crypto for HKDF; zeebo/blake3 | RustCrypto crates and blake3; equally standard |
| SQLite | modernc.org/sqlite, pure Go, no cgo, keeps the binary static | rusqlite with the bundled engine |
| Static binary size | 15 to 25 MB | 5 to 10 MB |
| Concurrency mistakes in storage code | Caught by tests and the race detector | Caught by the compiler |
| Learning cost for the maintainer | Weeks | Months |
| Prior art to borrow from | Syncthing (relays, discovery, device IDs, self-update), restic (repository index, snapshots), rclone (backends, bandwidth limits) | iroh itself; fewer end-user tools of this shape |

Nothing of the Python code carried over. The old monitor's logic and its
tests were the guide for the collector; the census delta protocol and the
manifest schema were ported as protocols, not as code.

### The spike, and what followed

**The spike.** The prototype the plan called for was built in Go and
measured on 2026-11-01 with the hub on hub-hetzner and agents on a laptop and
two live nodes; the numbers, the exit criteria with their verdicts and the
decisions are in the [G0 decision](0001-g0-decision.md). In short: direct
paths came from IPv6 at every attempt and from IPv4 punching nowhere, since
two of the three sites cannot be punched; the relay matched or beat tinc
where both relay and lost to a hand-forwarded port where tinc goes direct;
the Pi 5 spent about 15 % of a core at 20 Mbit/s; a transfer survived its
direct path dying mid-flight with a 30-line fix to quic-go; TCP 443 works;
AES-256-GCM is the cipher. Two things the plan listed were not measured, an
iroh endpoint and the Pi 4, and the page says why that is acceptable. The
spike's code is in `spike/` and is not edited; it was not the product's
start, its findings were.

**What followed.** The plan put three gates after G0, to the end of November
2027. The work went faster and in another order, and no gate after G0 was run
as a gate or has a record.

| When | What |
| --- | --- |
| 1 November 2026 | G0: the spike's decision page, with the numbers |
| 2 November 2026 | The first build of the agent on the early channel, 3.0.0-alpha.1. The milestones M1 to M6 of the [phase 2 plan](0001-phase-2-plan.md) were built in the days after |
| 5 November 2026 | 3.0.0 on the stable channel: identity, mesh, native engine, backup, restore, repair, self-update |
| 13 November 2026 | RedundaNet 2 ends; shares keyed by owner and storage index (3.0.21, 3.0.22) |
| November 2026 | One-line installers, `setup`, pairing by a code, the Raspberry Pi image, the page in ten languages |
| December 2026 | A quorum of operators (3.0.62, 3.0.63), the S3 interface (3.0.65 to 3.0.68), shared buckets (3.0.78, 3.0.79), the container image, seats and Kubernetes (3.0.80 to 3.0.86), a retention lock, a storage node that holds no key (3.0.91, 3.0.92) |

The roadmap picture the plan carried, `images/0001-roadmap.png`, shows the
plan's dates and is kept in the repository beside the script that drew it; it
is no longer shown here, since nothing on it happened when it says.

### Alternatives considered

| Alternative | Why not | What is borrowed |
| --- | --- | --- |
| Keep Python, package with PyInstaller | Gives a binary but not a small or clean one; antivirus friction on Windows; and Python has ICE libraries such as aioice but nothing like iroh or magicsock, so a Go or Rust component is needed anyway | Nothing |
| Ship the binary on Tahoe first, through a loopback bridge and a bundled Tahoe, and build the engine after (the plan until G0) | A bridge, an adapter and a PyInstaller bundle of a dormant Python program on three platforms, all deleted later, and two migrations instead of one; the data was going to be re-uploaded in any case | Nothing |
| Keep Tahoe behind the agent for good | No ownership, so quotas stay on trust; no repair without the owner; a dormant upstream carried indefinitely | Nothing |
| Tailscale with a self-hosted Headscale as the mesh | Mature NAT traversal, but the control server decides who is in the network, which contradicts the no-central-authority principle | The design of rendezvous plus relay with direct-path upgrade |
| Syncthing-style full replication | Every copy costs 1x; four copies cost 4x against 2x for 2-of-4 | Relays, discovery, device identities, self-update, the local web UI |
| restic or similar over the mesh | Excellent encryption, dedup and snapshots, but a repository lives on one backend; cross-peer redundancy would be whole copies again, and there is no ownership accounting | The repository index and the snapshot model behind the backup job. restic itself now stores into RedundaNet through the S3 interface ([RFC 0003](0003-s3-interface.md)) |
| libp2p | A complete transport, but heavy for one protocol, and it brings nothing for storage | The encoding of the device certificate in the TLS leaf |
| Garage, SeaweedFS, MinIO | Designed for one trusted cluster with keys held by the servers. Garage replicates; MinIO and SeaweedFS erasure-code within a cluster, MinIO with the same Reed-Solomon library this design picks. None accounts storage per owner across untrusted homes | Garage's experience with geo-distributed home nodes is worth reading |
| Tahoe's newer HTTP storage protocol | Replaces Foolscap but keeps the introducer, leases and mutable files; the parts that cost the most stay | Its CBOR message design |
