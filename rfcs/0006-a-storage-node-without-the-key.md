# RFC 0006: A storage node that holds no key

A member's storage node stores other members' shares and repairs them.
None of that needs the key that reads the member's own backups, and until
3.0.92 every node held it all the same. A node can now be without it.

- Status: Implemented for steps 1 to 3. They are built and released: release A (the network knows a storage node that holds no key) in 3.0.91, and release B (pairing makes one, and the agent runs on it) in 3.0.92, both on 25 December 2026. Each was tried with one build on one machine; neither exit has run with released binaries. Step 4, a node that holds the key made keyless in place, is not built. The seven questions are decided, each as recommended.
- Version: 4
- Date: 2026-12-25; brought up to the released agent 3.0.92 on 2026-12-26
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

Before this RFC every device of a member held the member secret, a seat
aside: the one secret, made from the twelve words, from which the key of
every object and of every root of the member is made. A laptop needs it. A
storage node had it too, in a file that is not sealed, on a machine that is
often the least guarded one a member has: a server at a provider, a Raspberry Pi on a
shelf, a disk that is thrown away one day. Whoever takes that machine
takes the key to every backup of the member.

A storage node does not use the key for what it does for the network. It
stores shares, which are ciphertext. It repairs objects from ciphertext.
It scrubs, and signs what it holds. The key is there because a node can
also back up folders of its own, and because every identity is made the
same way.

This RFC added a second kind of storage node, which is in the released
agent from 3.0.92:

1. **A keyless storage node.** Its identity file holds no secret of the
   member. Its certificate says so, and every storage server, hub and
   device holds it to a list by that: it stores and repairs, and it is
   given nothing of its member's backups. It cannot back up, restore,
   keep a bucket or see the member's other devices.
2. **A storage node with the key stays what it was.** It has both
   roles, `client` and `storage`, it backs up folders of its own, and it
   holds the key. A computer that only backs up has `client` and holds
   the key. So the rule a person can keep in mind is one line: **a device
   with the `client` role holds the key, and a device without it does
   not.**
3. **A node paired from a computer is keyless unless the member says
   otherwise** (question 2). A node that makes its own identity from the
   phrase holds the key, as it must: the phrase was on it.
4. **A node that already holds the key is made keyless by starting it
   over**: `node reset`, and it is paired again. Doing it in place, with
   the node's key kept, is step 4 and is not built. Either way the limit
   is that the key was once on its disk.

The pages already say which devices hold the key and that their disks
should be encrypted ([security.md](../docs/security.md#which-devices-hold-the-key-and-their-disks)).
That advice stays after this RFC: a device with the key needs it for the
key, and every device needs it for what else is on the disk.

## Who it is for, and what it is not

It is for a member who has a computer and a machine that shares disk:
the first two paths of the Install page. The computer is backed up. The
other machine gives the network its space, and that is all the member
wants of it.

It is not a way to make a device that backs up without the key. A device
that encrypts holds a key. What a program that runs for an hour is given
in the key's place is a seat (RFC 0005), which reads and writes one
bucket through a device that holds the key.

It is not protection for what the node stores. That is other members'
shares, which were encrypted before they left their owners' devices. A
node that is taken gives those away as ciphertext, as it did before this
RFC, and the network repairs them elsewhere.

It does not change what a storage node with the key is, and it takes
nothing away from one.

## What was there before

Read in the released agent of the day (3.0.89). These were the ground the
design stood on, and the rows are left as they were read. Releases A and B
changed four of them: a storage node paired without the key keeps no member
secret; `device pair --storage`, `identity certify --storage` and the page
give such a node `storage` and `keyless` and no `client`; the `client` role
is now what decides whether a device is one of its member's backups; and a
device of the member answers a node without the key nothing.

| Fact | What it means here |
| --- | --- |
| What a device keeps is its key, the member secret and its certificate (`identity.State`). The member secret is the same on every device and is never changed. | Every device of a member reads everything of that member, for good. |
| The identity file is sealed only by `identity init --passphrase`, and an agent that starts by itself has nobody to give a passphrase. Pairing, `setup`, `node init` and the Raspberry Pi image write the file unsealed, for its owner alone. | On a storage node the key is protected by the file's mode and by the disk. |
| Every maker of an identity gives the role `client`: `identity init`, `setup`, the page, `node init`, `device pair` and `identity certify`. With `--storage` they add `storage`. Nothing reads the `client` role. | Today `client` says nothing. It can be given a meaning without changing any certificate that exists. |
| Every line outside `internal/identity` that touches the member secret is on a list of six files, held by a test (`TestTheMemberSecretIsUsedWhereTheListSays`): the makers of an identity, the `object` command, and the engine with the key of an object. | The store, the storage protocol's server, the repair worker, the scrub and the statements are not on the list. A storage node's work needs no key, and the test already says so. |
| A repair worker asks other storage servers four things: whether an object is there, its descriptor, a share, and to store a share with the task a hub signed for it (`internal/repair`). | That is the whole of what a keyless node asks of a storage server. |
| A storage server decides most requests by the member of the device that asks: a delete, a list, the roots, a root written, usage, and a share stored without a repair task are for a device of the object's own member (`internal/shareproto`). | A device that is held to be of no member's backups is refused all of them by rules that are already there for another member's device. |
| A device answers a device of its own member: its status, three things to start, and a question about a bucket it shared with every device of the member (`Remote.serve`). | A node's certificate is enough to read a shared bucket through the device that keeps it. A keyless node must not be answered. |
| A certificate with a role that an agent does not know is refused whole (`Certificate.check`), and an agent verifies its own certificate when it loads its identity (`identity.Load`). | A new role is refused by every agent from before, and an agent from before does not start on an identity that has one. |
| A seat's identity holds no member secret, and the agent does not start on a seat's certificate beside one (`seatKeeper`). | An identity file without the secret is a form the agent already reads. Nothing changes in the file's format. |
| A revocation names a device and a serial, and serial 0 means every certificate of the device (`Covers` in `internal/identity`). `identity accept-certificate` writes the identity of a device that made its key first. | A node can be given a new certificate for the key it has, and its old one can be ended by its serial. The manifest, which names the node by its key, does not change. |
| The manifest's `min_version` is read by the updater alone. No storage server or hub refuses a device for its version. | Nothing an operator sets keeps an agent from before out of the network. The certificate has to do that itself. |

## The design

### The certificate

A storage node that holds no key has two roles: `storage`, and a new
one, `keyless`.

```
roles: client              a device that backs up              holds the key
roles: client, storage     a storage node that also backs up   holds the key
roles: storage, keyless    a storage node, and nothing else    holds no key
roles: seat                a seat (RFC 0005)                   holds no key
```

`keyless` is valid only beside `storage` and never beside `client`
(`Certificate.check`). The certificate's record does not change: a role
is a word in a list that was always there, and a certificate that exists
today reads as it did, byte for byte.

The new role does two things.

For an agent that knows it, it is not what decides. What decides is the
`client` role: **a device is a device of its member's backups only when
its certificate has `client`.** A certificate without it, which is not a
seat's, is held to the list below, with the word `keyless` or without.
So the rule has one place and one test, and it cannot be got around by a
certificate that leaves a word out.

For an agent from before, it is what keeps the certificate out. Such an
agent refuses the certificate whole. Without the word, a certificate
with `storage` alone is one every released agent takes today, and takes
for a whole device of the member: its storage servers would delete for
it, and the member's devices would answer it. An agent from before would
also start on such an identity, with a member secret of zeros, and would
encrypt with it. With the word, an agent from before does neither: it
refuses the node, and it does not start on the node's identity. The
alternative is in "Alternatives considered".

### What a keyless node is held to

By the role in the certificate of the connection a request came on, and
by nothing else, as a seat is.

**A storage server** treats a keyless device, for every object, as it
treats a device of another member. The object's being of the device's
own member changes nothing.

| It asks | Answer |
| --- | --- |
| Whether an object is there, and its descriptor | Answered. The object is not counted as looked at by its owner. |
| A share | Given, as to any member's device: repair needs it. Not a share of a deleted object. |
| To store a share | Only with a task a hub signed that names this device, this object and this server, whoever owns the object. |
| To delete, to bring back, to list its member's objects | Refused. |
| Its member's roots, or to write a root | Refused. |
| Its member's usage, a revocation handed over | Refused. |
| Anything of a device of its member (`bucket`, `view`, `act`) | Refused. |

A delete token, a root or an object's descriptor that a keyless device
signed is refused, whoever brings it (`signerFits` in `internal/object`
for the descriptor): a keyless node writes no object.

**A hub** takes from a keyless device what a storage node sends: its
census, its share census, its reports of repair tasks, and the
statements a storage device signs, which are a scrub, an inventory and a
retention. It takes no statement of a backup run or of a restore test
from it and no revocation, so nothing a keyless node says is in a
member's report as a backup. It connects it and relays for it.

**A device of its member** answers a keyless device nothing: no status,
nothing started, and no question about a bucket, shared with every
device of the member or not. A keyless device is no device for a
lending either.

In the other direction a keyless node answers its member's devices that
have `client` two things: its status, and a check for an update
(question 5). So the member's computer still shows the node on its page.
It has no backup and no restore test to start.

The three lists are code beside the seat's (`seatMay`, `seatFrame`,
`Remote.serve`), each with a test that holds it to the protocol's own
list: a request or a frame that is added later is not a keyless node's
until the list says so.

### The identity, and the agent on it

The identity file of a keyless node holds the device's key and its
certificate. The member secret is not in it, and nothing made from it.
The makers do not write one, and the agent does not start on a keyless
certificate beside a member secret, as it does not on a seat's.

An agent on such an identity is a storage node and nothing else. It is
built by a function of its own, as a seat's agent is, with no engine, no
head, no jobs, no S3 interface, no book of seats and no member secret in
it, and a test holds it to that. It runs what a storage node runs: the
store, the storage protocol's server, the repair worker, the scrub, its
statements, its census, the list of members, and its own update.

What a person can ask of it says what it is:

- `backup`, `restore`, `object`, `s3 on`, `seats` and the restore test
  are refused, with one line: this node holds no key.
- Commands that take the phrase are refused on it: `device pair`,
  `device revoke`, `identity certify` and `identity check`. The phrase
  is typed on a device that holds the key, never on one that was made
  not to.
- `identity show` prints its roles, and `status` says in a line that the
  node holds no key.

The engine takes no keyless certificate (`engine.New`), so a mistake
elsewhere does not end in an object encrypted with a secret of zeros.
Each place on the member secret's list says what it does on a keyless
node, as each says today what it does on a seat.

One setting of a storage node was among its backup settings and is not
about backups: the caps on what the device sends and receives. A keyless
node keeps them, in the same file, and `backup limit` is the one backup
command it answers.

### How a node gets it

A keyless identity is made where another device certifies the node, and
only there. The device that types the phrase holds the key; the node
never sees it.

- **Pairing.** The node shows its code (`sudo redundanet3 identity
  pair`, or the Raspberry Pi image at its first start). On the computer,
  `redundanet device pair --storage CODE`, or the page's pairing view,
  certifies it. Before 3.0.92 the computer handed the node an identity
  with the member secret in it. For a keyless node it hands one without,
  and that is what `--storage` alone makes (question 2): `--with-key`, or
  the page's second box, pairs a node with the key. The computer says in its first
  sealed frame that it pairs a node without the key, so that a node from
  before release B, which would not take such an identity, gives no
  answer and is not certified ("Step 3 as built").
- **By hand.** `identity certify --storage` on the computer and
  `identity accept-certificate` on the node, for a node that the
  computer cannot reach through a hub. It follows pairing in what it
  makes.
- **A node on its own** (`node init`, `setup --storage`, `identity init
  --storage`) makes or takes the phrase on the node itself. It holds the
  key and gets both roles, as before. Those commands take no `--keyless`.

The join request of a storage node carries its certificate as before,
and the manifest names the node by its key as before. Nothing in the
manifest says whether a node holds the key. That is between the member
and the node, and the certificate says it to whoever the node talks to.

### A node that already holds the key

A node that was paired or set up before 3.0.92, or set up from the phrase,
has the key on its disk. Every storage node of the live network is one.

One way works with release B and nothing more: `sudo redundanet3 node
reset`, and the node is paired again. It is then a new device with a new
key. The manifest names a storage node by its key, so that is a join
request, a revision the operator signs, and a node that is away from the
network in between.

The other way is step 4 and is not built. What follows is its design. It
keeps the node's key, and with it the manifest:

1. The node asks for a new certificate for the key it has, with a
   pairing code.
2. The computer, with the phrase, makes a certificate with `storage` and
   `keyless` and a new serial, and hands it over with no member secret.
3. The node writes its identity again, without the member secret, and
   starts as a keyless node.
4. The computer revokes the node's old certificate by its serial. The
   revocation is not one of serial 0, which would end the new one too.

No command replaces an identity in place, and the agent says so where one
is asked to (`hasIdentity`). This would be the one that does, and it would
be held narrowly: the same device key, the same member, the same
network, a certificate with `storage` and `keyless`, and a file that
differs from the old one in the certificate and in the secret that is no
longer there. It gives a device nothing it did not have. Nothing goes
the other way: a keyless node is given the key by `node reset` and a new
start, never in place.

It is refused while the node keeps a bucket or has seats: a bucket is
handed to another device first. What the node backed up of its own stays
where it is. Its root and its objects are on the storage servers, the
member's other devices read them, and a cleanup counts them as before.
The node itself no longer reads them.

What this does not do is said in "Limits": the key was on that disk.

### What is shown

`identity show` and `status` on the node, and the member's own page of
its devices, say that the node holds no key.

A hub's status page lists a device's roles as the device's census says
them, as it does for every device today. So it shows `storage` and
`keyless` for such a node, where a node with the key shows `client` and
`storage`. Version 1 of this document said that a hub's page would not
tell the two apart. It cannot, short of no longer showing the `client`
role of any storage node, and that is not part of this RFC: the page
names no address, and a certificate says its roles to every device the
node talks to. The diagnostics bundle carries the device's roles as
before, and nothing else about the node is new in either.

The Install page's first two paths say that the server or the Pi holds
no key, and the third says that the machine holds it, with the advice on
the disk beside it.

## Older agents, and the order of release

Two releases, as for the seat.

**Release A: the network knows a keyless node** (3.0.91). The role, the rule on
`client`, and the three lists, on every storage server, hub and device.
No command makes a keyless certificate. Nothing changes for any device
that exists, since every certificate that exists has `client`.

**Release B: a node can be one** (3.0.92). The makers, the agent on a keyless
identity, the page and the Install page. The conversion is step 4, a step
of its own after B (question 3).

Between the two, and after B, an agent from before A refuses a keyless
node whole. That is safe and it is a cost: such an agent stores nothing
on the node and reads nothing from it, and a hub from before A does not
connect it, so the node is away for the network until the hub is at A.
The hubs of a network are few and are updated first. For the rest, B is
released once the devices of the network are at A, which the hub's page
shows, and a keyless node that meets a straggler is refused by that one
device until it updates itself.

Version 2 said here that a node is not made keyless beside an earlier
agent kept on it (`redundanet.old`), as the seats' guards refuse. As
built it is a note and not a refusal, and "Step 3 as built" says why:
nothing starts that file by itself, and an earlier agent put back by
hand stops with a line and harms nothing.

## Limits, said plainly

- **A node that held the key once may still hold it.** Writing a file
  over does not clean a disk, and on flash the old bytes can stay for a
  long time. A node that held the key and is started over without it, or
  converted in place once step 4 is built, is a node whose disk had the
  member secret on it. Whoever reads the old bytes holds what a lost
  device's holder holds ([security.md](../docs/security.md), "What a
  lost device can do"): the member secret is never changed, and the only
  end to that is a new identity and a new backup. A node that is to be
  keyless beyond doubt is installed on a disk that never held the key.
- **A keyless node backs up nothing of its own.** Not its folders, not
  its configuration, and no bucket. A member who wants the node's own
  files backed up keeps the key on it, with both roles, and encrypts its
  disk.
- **It can still be taken.** Its holder has the node's key and
  certificate until the member revokes it: they can answer for the
  shares it holds, destroy them, take repair tasks, and read any share
  of any member by its index, as ciphertext, as every member's device
  can. They read no backup, delete none, list none and reach none of the
  member's devices.
- **The key is still on the member's other devices.** This RFC moves the
  key off one kind of machine. A laptop that is taken with its disk
  unencrypted gives the key away as before.
- **It does not check the disk.** Nothing in the agent looks whether a
  disk is encrypted. The pages say to do it (question 6).
- **Until every agent is at release A**, a keyless node is refused by
  the ones that are not, as said above.

## Alternatives considered

**The role `storage` alone, with no new word.** It is the plainest form:
`client` is the key, and a node without `client` has none. Agents that
know the rule would hold such a certificate to the list. Agents from
before would not: every released agent takes a certificate with
`storage` alone as a whole device of its member. A storage server from
before would delete and list for it, and a device from before would
answer it for a shared bucket. Nothing in a manifest keeps such agents
out. And an agent from before, put back on the node by the updater,
would start on the identity with a secret of zeros. The design keeps the
plain rule for every agent that knows it and adds the word for the ones
that do not.

**A new role in the place of `storage`.** One word instead of two. Every
place that asks whether a device stores would have to learn it: the join
request, the list of storage devices, a hub's placement. With `storage`
kept, those read a keyless node as the storage node it is.

**Sealing the identity file on a node.** The file can be sealed with a
passphrase today. A node that starts by itself would need the passphrase
from somewhere at every start: a person, which a node does not have, or
a file beside it, which protects nothing. A key bound to the machine's
hardware is the disk encryption's work, and the pages point there.

**The member secret kept by a hub, or handed to the node when it is
needed.** A node that can ask for the key holds it. And nothing a hub
has may read a member's backups.

**A second member for the node.** A member can join twice, once for the
computer and once for the node, and the node's phrase then opens nothing
of the computer's. It works today. It costs a second entry in the
manifest and a second phrase to keep, the node's space is another
member's contribution, and a key is still on the node for no use.

## Step 2 as built

Release A, released in 3.0.91 on 25 December 2026. Version 1 of this document said that nothing was
tried; this is what was built and tried since, on the day the questions
were decided.

**The certificate.** The role `keyless`, valid beside `storage` and with
no other (`Certificate.check`). `Keyless` in `internal/identity` is the
one place that says a device holds no key: its certificate has no
`client` role and is no seat's. A peer carries it as it carries `Seat`.
The bytes of a certificate with the two roles are pinned, and it has the
fields of any other.

**A storage server** (`keyless.go` in `internal/shareproto`). `owns` is
the one place that says a device asks about an object as a device of the
object's own member, and a keyless device never does. So the rules that
were there for another member's device apply to it with no second copy
of them: a share stored without a repair task is refused, a share of a
deleted object is not given, a question does not count as the owner's
look at the object, and a question that names no owner is not answered
for its member's object in preference. The other requests are refused
before they are read (`keylessMay`). A delete token and a root that such
a device signed are refused by `Verify`, whoever brings them, and so is
an object's descriptor (`signerFits` in `internal/object`).

**A hub** (`keylessFrame` in `internal/hub`) takes its census, its share
census, its task reports and its statements, and drops a revocation
unread. A statement holds itself to its signer (`signerFits` in
`internal/statement`): a backup run or a restore test that such a device
signed is not signed here and not read anywhere.

**A device of its member** refuses it in `Remote.serve`, before a
question about a bucket is handed to the S3 interface, and
`Service.answer` shares no bucket with it besides.

**The agent of this release does not run such a node.** `engine.New`
builds no engine on its certificate, with a member secret or without.
`noKeyless` keeps an agent, a hub and every command that loads the
runtime from starting on its identity, and keeps `identity
accept-certificate` and pairing from writing one: a device at this
release that is handed such an identity stays without one and says why.
A hub's own certificate, with the `hub` role, starts a hub as before.

**Tried in one process.** A grid of three storage nodes whose
certificates are `storage` and `keyless`, each with a store, the storage
protocol's server and a repair worker and nothing else, a hub with its
scheduler, and an owner's computer with an engine
(`TestAGridOfNodesWithoutTheKeyRepairs`). The computer stored an object,
one share on each node, its own member's node among them. A node was
stopped, the hub issued a task, a node that was left regenerated the
share and placed it, and the computer read its object back. A second
test hands the owner's own member's node a task to store on another
member's node: it is taken with the task and refused without
(`TestANodeWithoutTheKeyStoresItsMembersObjectWithATask`). Every test of
the lists runs twice, for a certificate with the word and for one with
`storage` alone, and each ends with the same requests made by a device
with the `client` role, which are taken.

**What existing tests said.** Every test of the agent passed with the
rule on `client` in force and no change to any of them: no fixture gave
a device a certificate without `client` and asked for a client's due.

Not tried: a network of separate machines, and an agent from before this
release beside one of it. Both are step 2's exit, with released binaries.

## Step 3 as built

Release B, released in 3.0.92 on 25 December 2026.

**The makers.** `pairedRoles` in `cmd/redundanet` says what a device
that another device certifies is: a computer, with `client`; a storage
node that holds no key, with `storage` and `keyless`, which is what
`device pair --storage`, `identity certify --storage` and the page's box
for a device that contributes disk make; or a storage node with the key,
with `client` and `storage`, for `--with-key` and the page's second box.
`--with-key` without `--storage` is an error. `certifiedState` is the
one place an identity is made for another device, for all three makers,
and it leaves the member secret out when the certificate says that the
device holds none. `node init`, `setup --storage` and `identity init
--storage` make a node with the key, as before, and take no new flag.

**Pairing.** The computer's first sealed frame, the open, carries the
word `keyless` when it pairs a node without the key and is byte for byte
what it was otherwise, as is every other frame
(`TestTheOpenSaysANodeWithoutTheKeyAndNothingElse`). A new device from
before this release reads a frame strictly, so it does not read that
open and hangs up. Without the word the computer would certify the node,
record it and say that it was paired, and the node would refuse the
identity it was handed. With it nothing is certified and nothing
recorded, and the command says what to do: update the new device, or
pair it with the key
(`TestADeviceFromBeforeDoesNotAnswerAPairingWithoutTheKey`). The try is
one of the three a pairing code allows.

**The node takes it.** From pairing and from `identity
accept-certificate` alike, an identity without the `client` role is
taken only with the word `keyless` in its certificate and with no member
secret in it (`acceptState`). An agent does not start on such a
certificate beside a member secret (`keylessHolds`).

**The agent on it** (`keylessAgent` in `cmd/redundanet`) is built by a
function of its own: the repair worker, beside what `runAgent` starts
for every storage device, which is the store, the storage protocol's
server, the scrub and its statements, the census, the list of members
and the update. No engine, no head, no jobs, no S3 interface and no book
of seats is built, and two tests hold it to that
(`TestAKeylessAgentHasNoEngineAndNoJobs`,
`TestWhatAnAgentWithoutTheKeyLeavesOut`). The S3 flags are refused at
its start. A hub and the `object` command do not start on its identity
(`noKeyless`). To a computer of its member it answers its status and a
check for an update, and starts nothing else (question 5).

**What it says.** One line (`noKeyHere` in `internal/api`) for every
request of the local API that needs the key: backups, restores, the
restore test, the S3 interface and seats. The commands that take the
phrase stop before they ask for it (`noPhraseHere`): `device pair`,
`device revoke`, `identity certify` and `identity check`. `status` and
`identity show` say `key: none`, and so do the node's own page and the
page of the member's computer that shows the node. The node's page has
no pairing form.

**The caps.** `nodeLimits` reads and writes the two lines of the backup
settings that cap the device's traffic, and nothing else of that file.
`backup limit` asks for them by a request of its own on the local API,
which an agent with jobs answers too. The node's page has no form for
them.

**Beside an earlier agent: a note.** Version 2 said that a node is not
made keyless while an earlier agent from before A lies beside the
program, on the reading that the updater goes back to that file when a
new version does not start well. It does not. The agent runs a new
version on probation before the version takes its place, and goes on as
it was when the probation fails; after that nothing starts
`redundanet.old` but a person. The seats' guards refuse because an
earlier agent put back would misread what the device holds and harm it.
Here it harms nothing: an agent from before A refuses the certificate,
one at A says that it does not run such a node, and either stops with a
line. A refusal would have stopped the default way of pairing on every
node that had updated itself once, the Raspberry Pi image in its first
hour among them. So the identity is taken, with a note that names the
file and says what that version would do (`earlierAgentNote`).

**Tried with one build, on one machine.** A network on loopback, every
process the agent built from this change: a hub, three storage servers
that hold their members' keys, a laptop, and a node that the laptop
paired with `device pair --storage`. The network asks for 2 of 3.

- The node's certificate has `storage` and `keyless`. The member secret
  in its identity file is 32 zero bytes, and the laptop's secret is
  nowhere in the file.
- The laptop backed up 12 files. The node stored 11 shares of them,
  placed there by the laptop as on any storage server, and the hub's
  page listed it with the roles `storage` and `keyless` beside three
  servers with `client` and `storage`. All 12 files were restored and
  compared equal.
- On the node, `backup run`, `backup list`, `backup verify`, `restore
  list`, `s3 on`, `s3 status` and `seats` answered the one line, `object
  put` and `hub` did not start, and `device pair`, `identity check`,
  `device revoke` and `identity certify` stopped before the phrase.
  `backup limit` set both caps, which were then in the node's file. The
  node's log named no object's key, no secret and no phrase.
- One storage server with the key was then stopped. An hour later, the
  time the trial's manifest sets (`repair_after_hours: 1`), the hub
  counted it as gone and issued 13 repair tasks, one for each share it
  had held, to the three storage servers left. All 13 were reported
  done within two minutes. The node without the key did four of them
  as the worker, and stored four shares that the two other workers
  sent it with a task. The hub's page then showed every object placed
  on the three servers left, and the laptop restored all 12 files
  again, equal, with the server still stopped.
- A device on release A's build, paired from the laptop with `--storage`,
  gave no answer. The laptop said to update it or to pair it with the
  key, and neither device had written anything. The same code then
  paired it with `--storage --with-key`, with `client` and `storage`.

Not tried: released binaries, separate machines, Linux, a Raspberry Pi
and the Windows page. Those are step 3's exit, and it has not run.

## The steps, in order

| Step | What | Exit |
| --- | --- | --- |
| 1 | The pages say which devices hold the key and that their disks should be encrypted. | Done with this document. |
| 2 | **Release A.** The role `keyless`, the rule on `client`, and the lists at a storage server, a hub and a device, each pinned to the protocol's own list by a test. A trial in one process first: a storage node built with no engine and no member secret stores, serves, repairs and scrubs. | On a test network with released binaries: a certificate with `storage` and `keyless`, made by a trial tool, stores and repairs, and is refused every request on the lists, from a storage server, a hub and a device of its member. An agent from before A refuses it whole. Every device of the test network works as before. |
| 3 | **Release B.** The makers (`device pair`, `identity certify`, the page), the agent on a keyless identity, the refusals of its commands, the guard beside an earlier agent, the Install page and the documents. | On a test network with released binaries: a node paired from a computer holds no member secret in its file, takes shares, repairs an object after another server is taken away, and signs its statements. From a copy of its data directory nothing of the member is read, deleted or listed, and the member's devices answer it nothing. On Linux, and on a Raspberry Pi if one is at hand. |
| 4 | **A node that holds the key is made keyless, in place.** The one command that writes an identity again, held to the same key, member and network; the refusal while the node keeps a bucket; and the revocation of the old certificate by its serial. | On a test network: a node with both roles and a backup of its own is converted. Its shares are served without a gap in the hub's census, its old certificate is refused everywhere, and its own backups are restored from another device of the member. |

Step 4 comes after release B, as its own step (question 3).

Where they stand on 26 December 2026:

- Step 1 is done.
- Step 2 is released in 3.0.91 and step 3 in 3.0.92. Each was tried with
  one build on one machine ("Step 2 as built", "Step 3 as built").
- Neither exit has run: released binaries on a test network of separate
  machines, an agent from before release A beside one of it, Linux, a
  Raspberry Pi and the Windows page are not tried.
- Step 4 is not built. A node that holds the key is made keyless by
  `node reset` and a new pairing, which is a new device and a join
  request.
- No storage node of the live network has been paired without the key.

## The questions, as decided

Version 1 ended with seven questions. The maintainer answered them on 25
December 2026, each as the document recommended, and asked for releases
A and B.

| | Question | Decided |
| --- | --- | --- |
| 1 | The certificate: `storage` with the new word `keyless`, or `storage` alone? | With the word. `storage` alone is taken for a whole device by every agent released so far, and nothing but the certificate itself keeps those out. The word for the role was open then; it is built as `keyless`. |
| 2 | Is a node paired from a computer keyless by default? | Yes, with `--with-key` and a choice on the page for the kind that holds the key. It is what the first two paths of the Install page promise: the computer is backed up, the other machine shares its disk. A node that is asked to back up says in one line why it does not, and how to pair it with the key. |
| 3 | Is a node that holds the key made keyless in place, and in release B? | In place, yes, as its own step after B. The live network's nodes hold the key today, and starting each of them over is a revision of the manifest and a node away for a while. It is the one exception to "an identity is not replaced in place", so it is built and tried by itself. It is also the step whose promise is weaker than it sounds, since the key was on the disk, and the page has to say that where the command is. |
| 4 | When is release B allowed to make a keyless node? | When the maker's own device is at B, with no check of the network: an agent from before A refuses the node, which costs space for a while and gives nothing away. The release notes say to wait for the hub's page to show the network at A. |
| 5 | Does a keyless node answer its member's computers for its status? | Yes: status and a check for an update, to a device of its member that has `client`. Without it the member's page loses sight of the node. It starts nothing else and is answered nothing in return. |
| 6 | Should the agent look whether the disk is encrypted, and say so in `status`? | Not in this RFC. The three systems say it in three ways, and a wrong "encrypted" is worse than none. The pages say to do it. |
| 7 | The Raspberry Pi image: keyless when paired? | Yes, it follows question 2. A Pi's card is the easiest disk to take, and the image does not encrypt it. A Pi set up on its own, from the phrase, holds the key as today. |
