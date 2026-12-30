# RFC 0007: Seats that end

A seat is good until the phrase is typed to revoke it, it is handed to a
pod by a program that runs commands in pods, and it asks one device that
has to be there. This document changes the three: a seat ends by itself
after a day, a pod asks for its own, and more than one device can keep
the bucket.

- Status: Draft. Step 1 (the network knows a seat that ends) and step 2 (a pod asks) are built and were tried with a build, on a test network and on a test cluster, on 29 December 2026 ("Step 1 as built", "Step 2 as built"); they are not released. Step 3 is not built. The design was tried in one process before that ("What was tried").
- Version: 2
- Date: 2026-12-29
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RFC 0005 gave a program that runs for an hour an identity that holds no
key of the member: a seat. It is built and released, and it has four
limits that its own text names.

- A seat that was ended can still store until the phrase is typed, and
  a device keeps at most 256 revocations of one member.
- The seats of a cluster are a number, at rest in a Secret, and whoever
  reads the Secret holds them.
- The one that hands them over runs commands in the pods of its
  namespace, and may delete a pod.
- No seat works without the one device that made it. When that device is
  lost a person brings a new one, makes new seats and replaces the
  cluster's Secrets.

This document proposes four things, for one release.

1. **A seat that ends.** The phrase appoints an issuer once: a key that
   may sign seats, each for a day at most. A seat it signs carries its
   end, and every storage server, hub and device refuses it after that.
   Nothing is left to revoke. An issuer is ended by one revocation, and
   every seat it signed ends with it.
2. **A pod asks.** The issuer runs in the cluster. A pod makes its own
   key, shows the token the cluster made for it, and is given a
   certificate for that key. Nothing that makes a device be a seat is
   handed over, kept in a Secret or piped into a pod. The pool, the
   count of seats and the right to run commands in pods go.
3. **Several devices that keep.** A device of the member can stand by
   for a bucket. When the keeping device is away for two minutes it
   takes the bucket by itself, and the seats go on with it. No phrase,
   no new seat and no Secret is needed. One device keeps a bucket at any
   moment, as RFC 0004 has it.
4. **The bound on revocations is no longer met by seats.** One record of
   the member ends every seat made before a moment, for the seats of
   today's kind.

What changes in what is trusted is one thing, and it is said here once.
Today every identity on a network was signed by the phrase. After this,
a key that is not the phrase signs identities: seats, for a day, and
nothing else. Every storage server and hub has to hold that key to it.

## Where it stands

Step 1 is built: the appointment, the seat that ends and the record
that ends seats, on a storage server, a hub and a device, with the
commands that make and end them and an issuer for one machine. "Step 1
as built" says what it is, where it differs from the design below and
what its trial on a test network showed. Step 2 is built too: the
issuer in a cluster, which a pod asks with a token of its own, and the
files that put it there ("Step 2 as built"). Neither is in a release:
the release that has them has step 3 too, which is not built.

Before anything was built, the records and the two rules that carry the
risk were written as a trial that runs in one process, against the
agent's own packages where they exist. The trial's code is not part of
this change. It has three parts:

- the certificate, the appointment and the record that ends seats, with
  what every device would hold them to;
- the rule by which one device takes a bucket from another, under a
  scheduler that delays, cuts off and kills;
- a device that asks an issuer for its seat over a connection.

What a cluster does, which is step 2, was not tried there: the token of
a pod and the cluster's answer about it are made up in that trial. Step
2's own trial ran on a cluster.

## Who it is for, and what it is not

It is for a cluster whose pods come and go, which is who RFC 0005 was
for, and for anybody who keeps a bucket that more than one machine has
to reach while one machine is away.

It is not several devices that write one bucket at the same moment. One
device keeps a bucket and makes every change to it. What is new is that
another device is ready, and takes it.

It is not a way to make a device. A laptop, a storage node and a hub are
certified by the phrase, as today, and their certificates have no end. A
storage node without a clock is refused nothing it has today.

It does not take the seats of today's kind away. A seat made with `seats
make` is what it was, byte for byte, and so are the files that hand such
seats over.

## What is there today

Read from the code as of 3.0.95.

- **A certificate has no dates.** It has six fields: network, device,
  member, roles, the time it was signed and a serial. It was made so on
  purpose, "so a node without a real-time clock cannot fail it, and it
  ends by revocation" (`internal/identity`, `cert.go`).
- **Signed records are read strictly.** A field an agent does not know
  is an error, so a record with a new field is refused whole by every
  agent from before.
- **A certificate is in two places.** In the leaf of every connection,
  where `Policy.Allow` in `internal/manifest` holds it to the member list
  and the revocations. And in the header of every share, beside the
  descriptor its device signed, where a storage server, a repair and a
  reader each check it (`SignedDescriptor.Verify` in `internal/object`).
  The second is read for as long as the object is kept, and looks at no
  revocation.
- **A revocation** names a member, a device key and a serial, 0 for every
  certificate of the key. A device keeps at most 256 of one member
  (`internal/membership`).
- **A seat** is a device key, a certificate with the one role `seat`, and
  the key of the device that made it. Its text is all three. `seats make`
  takes the phrase; `seats lend` and `seats end` do not.
- **The one that hands seats over** is a script with `kubectl`. Its
  account reads the pool's Secret, lists pods, runs a command in them
  and deletes one.
- **A bucket is a backup set in one device's index.** That device writes
  its root and nobody else does: a storage server takes a root only from
  its own device, and only with a higher version than the one it holds.
  A root is confirmed when a majority of the storage servers hold it.
  The changes that wait are a list in the root's note, the tail.
- **A bucket is taken over by a person**, with `s3 copy BUCKET BUCKET
  --device DEVICE` on another device. If the first device is still in
  use, "the two buckets go separate ways from that moment".

## Decided before the design

By the maintainer, on 29 December 2026.

- A seat ends by itself, and the signer is an issuer that the phrase
  appoints, not the phrase.
- The issuer is what a pod asks, and not the script that hands seats
  over with seats that end. The two were compared ("Alternatives
  considered"): the script's right to run commands in pods weighs more
  than a port that gives out nothing secret.
- More than one device can keep a bucket, one at a time, and the switch
  is made by itself.
- As few releases as possible: one.
- The bound of 256 is to go.

## What was tried

In one process, on 29 December 2026, with Go 1.27.3 on a Mac.

### The records

The certificate was written as today's six fields and two more that are
left out when they are empty, and the signed certificate as today's two
and one more, the appointment.

| What | Result |
| --- | --- |
| A certificate of today, for a laptop, a storage node without the key and a seat, encoded as the new record | The same bytes as today's code writes, and today's code reads them. |
| A certificate that ends, read by today's code as the certificate of a connection | Refused, for an unknown field. |
| The header of a share whose object such a seat signed, read by today's code | Refused. The same header with a certificate of today is read. |
| 25 things an issuer or anybody else could sign that are not a seat: a device with the client role, a storage node, a hub, a seat with a second role, a certificate of today's kind under today's domain, a seat with its appointment taken off, a seat longer than its appointment allows, one that ends before it begins, one of another member, one for the issuer's own key, an appointment the issuer signed for another key, and the rest | Each refused, and each for the reason it should be. |
| A seat signed by a seat | Refused. |
| A seat of 24 hours, a minute before its end and at its end | Admitted, then refused. Read as the signer of an object, it is good at any time. |
| A server whose clock is two days behind | It admits the ended seat. It refuses it when the manifest it has in force was signed after the seat's end. |
| One revocation of today's kind that names the issuer's key and the serial of its appointment | Every seat the issuer signed is refused, and a seat it signs after. A seat of another issuer of the member is admitted. The same key appointed again signs again. |
| The record that ends every seat made before a moment | A seat of today's kind made before is refused, and one made after is not. A seat under an appointment made before is refused, and one under an appointment made after is not. A laptop and a storage node made before are admitted. The same record signed by another key ends nothing. |

A certificate of today is 221 bytes. One that ends, with its
appointment, is 509. That is what the leaf of a seat's connection grows
by, and the header of every share of an object it stores.

### The switch

The model has what the agent has and nothing more: each device writes
its own root, a server takes a root only with a higher version, a root
is confirmed on a majority, and a reading of the roots is built on when
enough servers answered that one of them holds every confirmed root
(`Roots.Trusted`). A scheduler picks every step: which server takes a
root next, which answers a reading, when a device is killed and when it
comes back, which device is cut off from which server, and when a device
decides that the keeping device is away, rightly or not. At the end
everything is healed and one thing is asked: is every change that
anybody answered OK for in the bucket as its last keeper has it.

| Rule | Runs | Went wrong |
| --- | --- | --- |
| The rule of this document | 200,000 | 0 |
| The keeping device answers OK without reading the others' roots | 5,000 | 3,862: a change that was answered OK is not in the bucket |
| A device goes on from what it read before its claim was written | 5,000 | 1,593: two devices keep the bucket at one number, or a change is lost |
| Of two devices that claim one number, the one with the lower key goes on | 200,000 | 616: two devices keep the bucket at one number |

The 200,000 runs of the rule held 3.5 million changes answered OK, 1.7
million take-overs, 6.8 million kills and 10 million cuts, with 3 to 5
storage servers and 2 or 3 devices. In about one run in six hundred
nobody kept the bucket when the run was healed, and the next device to
try took it.

The last row is a rule that looked right when this document was first
written, and the trial is why it is not in it: a tie is not settled by
the keys.

### The asking

An issuer on a loopback port and a device with a key of its own, both
presenting a leaf made from their key, with a made-up cluster behind the
issuer.

- The device is given a seat for the key of its handshake, and the
  question has no field for a key. The seat is admitted.
- The token is checked for an audience that names the issuer.
- Asked again after twelve hours, the same pod is given a seat that ends
  later, for the same key.
- A token the cluster does not know, one of another namespace, one of a
  pod without the label, of a pod that is being deleted and of a pod that
  was replaced under its name are each refused.
- The same token shown with a second key is refused, and the pod's own
  key is still given its seat after that.
- A device that was given another issuer's key takes no answer from this
  one and sends it no token.
- A pod that is gone is given nothing more, and the seat it has ends at
  its hour.

The question is 11 bytes and the token; the answer, with the keys of
two keeping devices, is 602 bytes.

## What binds the design

- **Every device of a network learns the new certificate or refuses
  it.** Reading strictly makes that so. Nothing of a seat that ends may
  be taken for something an earlier agent knows.
- **An issuer's signature is good for a seat and for nothing else.** A
  key at rest in a cluster signs identities. The whole of the safety is
  that no storage server, hub or device takes its signature for a
  laptop's.
- **What a seat stored stays readable after the seat ended**, as what a
  revoked device stored does.
- **A certificate of today is byte for byte what it was**, in a
  connection, in an identity file and in every share stored so far.
- **One device keeps a bucket.** Nothing told OK is lost, whichever
  device is killed and whenever.
- **No new form in a root.** Every device of a member reads the tail of
  every other, and a cleanup that cannot read one deletes nothing.
- **Nothing about a cluster in what a storage server, a hub or a keeping
  device does.**
- **A seat's rules stay**: what it may ask, that it holds no key of the
  member, that its agent is the S3 interface and nothing else.

## The design

### An appointment

An appointment is the member's word that a key may sign seats. It is a
signed record of its own kind, under a domain of its own:

| Field | |
| --- | --- |
| `network`, `member` | whose it is |
| `issuer` | the key that may sign |
| `serial` | a serial of the member's, as a certificate has, so that a revocation names it. Never 0. |
| `issued_at` | when it was signed |
| `seat_hours` | the longest a seat under it may last: 1 to 168 |
| `ends_at` | left out, or the moment after which it signs nothing |

The member's signing key signs it, which is to say the phrase. It is
made on the device that keeps the buckets:

```
redundanet seats appoint NAME --bucket BUCKET [--read-only] [--hours 24] [--days DAYS] [--out FILE] [--yes]
```

It asks for the phrase as `seats make` does, makes a key for the issuer,
signs the appointment, lends the buckets under NAME, and writes the
issuer's text to its output or to the file. The text is the issuer's key,
its appointment and the key of the keeping device. Whoever holds the
text is the issuer: it is on no command line and in no log, as a seat's
text is not.

The keeping device makes the issuer's key and forgets it. It keeps the
appointment's serial and the issuer's public key, which a lending and a
revocation name.

### A seat that ends

A certificate gets two fields that are left out when they are empty,
`issuer` and `ends_at`, and a signed certificate gets one, `appointment`.
A certificate without them is today's and is checked as today.

A certificate with an appointment is a seat that ends, and it is checked
by one rule, in one place (`SignedCertificate.Verify`):

- the appointment is the member's, by its signature;
- the certificate names the appointment's issuer, member and network;
- its roles are `seat` and nothing else;
- it has an end, after its beginning, and no later than `seat_hours`
  after it, nor than the appointment's own end;
- it is not older than its appointment;
- its serial is 0, and its device key is not the issuer's nor the
  member's;
- the signature is the issuer's, under the seat's domain.

The domain is why an issuer's signature can never be read as the
member's: a certificate of today's kind is verified under another
domain and against the member's key. An issuer does not appoint: an
appointment is verified against the member's key.

Everything that goes by the role `seat` today goes by it for such a
certificate too, unchanged: `seatMay` and `seatOwn` on a storage server,
`seatFrame` on a hub, `Remote.serve` on a device, `signerFits` for the
objects it signs.

### What it is held to at the door

`Policy.Allow` gets the time. For a seat that ends it refuses:

- after the seat's end, and after the appointment's when it has one;
- when a revocation names the issuer's key with the appointment's serial
  or with 0;
- when the member's record says that seats made before a moment are
  ended and the appointment was made before it.

The time is the device's clock, and never earlier than the moment the
manifest it has in force was signed: a clock that says less is wrong. A
storage server holds a seat to its end at every request and not only
when the connection is made, and a hub ends the connection at the seat's
end.

A storage node's own certificate has no end. A node with a wrong clock
connects and stores as today, and is wrong only about seats.

### What it signs

A seat that ends signs the descriptor of what it stores, version 2, as a
seat does today, and its certificate with the appointment goes into the
header of every share. A reader checks that certificate by the rule
above and looks at no clock, as it looks at no revocation today: what a
seat stored while it was good stays good.

That it was good when it stored is the storage server's word. A server
takes a share from a seat only on a connection whose certificate is
admitted at that moment, and takes from a seat only an object the seat
signed itself.

### The issuer

```
redundanet issuer --file FILE --listen ADDRESS [--standby KEY]... (--local | --kubernetes)
```

It is a process of its own and not an agent. It holds the issuer's text
and nothing else: no secret of the member, no identity on the network,
no data directory. It connects to no storage server and no hub. It
answers one question: a device that proves a key asks for a seat for it.

`--local` is for one machine: the address has to be a loopback one, and
whoever reaches it is given a seat. It is what step 1 is tried with, and
what a machine that runs several short programs uses.

`--kubernetes` is the cluster: the question has to carry a token, which
says whose it is, and the issuer holds it to the cluster's keys and to
the pod it names ("What a pod asks").

Who may ask is one function with those two answers. Another place a
device runs in is another answer, later.

It is the first thing of this program that listens anywhere but on
loopback and on the transport, so what reaches its port is held to
little:

- A question is bounded in size and in time, and so is the number of
  questions an address asks in a minute. A connection that has not
  finished its handshake in a few seconds is closed.
- A pod is one device. The first key a pod asks with is the only one
  that issuer gives it, for as long as the issuer runs: a pod cannot
  make itself a thousand devices, and a token copied out of a pod gets
  its thief no seat of their own from an issuer the pod has asked.
- It keeps nothing else between two questions, so more than one copy
  of it can run. Each copy holds the rule above by its own memory.
- It answers nothing that is a secret, and it has none of the member's.

### What a pod asks

The pod's agent is started with the issuer's address, the issuer's
public key and the place of a token:

```
redundanet pod --seat-from ADDRESS --issuer KEY --seat-token FILE --s3 --s3-attach BUCKET ...
```

At a start with no identity it makes a device key. Then:

1. It connects to the issuer over TLS 1.3. Both ends present a leaf made
   from their own key, as the agent's transport does. The pod refuses an
   issuer whose key is not the one it was given, before it sends
   anything. The issuer takes the key of the pod's leaf for the key to
   sign: the question has no field for a key.
2. It sends the token. The question and the answer have a version and
   are read strictly.
3. The issuer checks the token against the cluster's public keys, for
   an audience that names the issuer's key, so that a token made for
   anything else is none, the cluster's own server included. The token
   says which pod it was made for. The issuer reads that pod from the
   cluster: it is in the issuer's own namespace, it is the same pod and
   not a later one of its name, it carries the label that asks for a
   seat, it is not being deleted and it has not ended.
4. The answer is the certificate, with its appointment, and the keys of
   the devices that keep the bucket. Nothing in it is a secret.

The pod writes its identity and goes on as a seat does today. At half of
its seat's life it asks again, with the same key, and presents the new
certificate on the connections it makes from then on: it closes the ones
it has at a moment when no request of its program is being answered, or
after ten minutes of waiting for one. The identity file keeps the seat
of the first start, and an agent that starts again with that seat past
half of its life asks before it connects, for ten seconds at most. While
the issuer does not answer it goes on asking; at the seat's end the S3
interface answers `503` until it has another.

The issuer's account in the cluster may read a pod of its namespace, and
nothing else: the cluster's public keys are for every account to read.
It reads no Secret but its own file, runs nothing in a pod and deletes
none.

### In a cluster

One Secret, the issuer's text, mounted by the issuer's pods and by no
other. The policy that adds the agent to a pod adds the three flags
above and a token of the pod's own, made for the issuer's audience, in
the agent's container alone, asked for with the shortest life the
cluster gives, ten minutes. The label that asks for a seat stays, and is
what the issuer reads. The policies of this way are files of their own
(`agent/deploy/issuer`), beside the ones of a pool, which stay as they
are: they read the issuer's public key from a ConfigMap of the pod's
namespace, so one policy serves every namespace.

The files run two copies of the issuer, so that a node that is lost
holds no new pod up. They hold a network policy too: the issuer's port
is reached by the pods of its namespace that carry the label, and by
nothing else. That holds where the cluster's network enforces such
policies, and the page says how to tell.

The pod that stays, Velero's server or the chart's pod, asks as the
others do. It mounts no seat.

Gone, for a cluster that uses this: the pool and its Secret, the seat's
Secret, the script that hands seats over with its rights, the rule by
which it deletes a pod that will not start again, and the wait of a pod
for a free seat.

With the keeping device inside the cluster, from the phrase (`pod
--phrase-file`), that device appoints an issuer and the issuer runs
beside it: a person runs `seats appoint` in the pod once, with the
phrase on its input, and the text goes from the pod into the Secret
("Step 2 as built" says why it is not done at the pod's start). That is
the way for a cluster at home, as today.

### Lending to an issuer

A lending names an issuer where it names a seat today. `Book.Lent` stays
the one place that says whether a seat was lent with a bucket and
whether to read only; for a seat that ends it goes by the issuer of the
certificate of the connection. `seats end NAME` ends an issuer's lending
as it ends a seat's: its seats are answered nothing from that moment,
and what waited for them is not made.

A book that holds an issuer has version 3, which an agent from before
does not read, and so answers no seat.

The lendings of a bucket also travel in the keeping device's root, as
records of the tail, so that a device that takes the bucket has them
("The switch"). They are written from the book when the book changes,
and `seats appoint` and `seats end` answer when the root that carries
the change is confirmed. The book is still the one place a keeping
device goes by.

### Several devices that keep

```
redundanet s3 standby BUCKET            # on a device attached to the bucket
redundanet s3 standby BUCKET --off
redundanet s3 take BUCKET               # now, by a person
```

A device of the member that is attached to a bucket (RFC 0004) can stand
by for it. It has the `client` role: it holds the member secret, as the
keeping device does. It asks the keeping device every ten seconds, over
the member's own connections, and it takes the bucket when no answer
came for two minutes (`--after`) and it reaches enough storage servers
itself to read the roots surely. A second standby waits a minute longer
than the first.

A seat is given the keys of the keeping device and of the standbys with
its certificate (`--standby` on the issuer; they are keys, not secrets).
It asks the device it last knew to keep the bucket. When that device
does not answer, or answers that another keeps it, it asks the others,
and goes with the one that keeps it at the highest number. It never
goes back to a lower one. A device of the member that is no seat finds
the keeping device in the roots.

### The switch

A bucket that has a standby has a number, 1 at first. Who keeps it and
who claims it is written in the root's note, as two records of the tail
that stay through every fold:

- `keeps`, with the bucket and the number at which this device keeps it,
  or last kept it and gave it up;
- `claims`, with the bucket and a number this device claims.

They are records of the tail as it is (`s3t1`): the tail carries an
operation's word and does not read it. An agent from before reads such a
tail of another device as it reads any: a cleanup counts what the
records name, which is nothing, and `s3 copy --device` passes them
over.

The rule is one idea on both sides, write and then read.

**The keeping device** answers OK for a change when the root that
carries it is confirmed, as today, and then, while the bucket has a
standby, when a reading of the member's roots that began after that
shows no other device that claims the bucket or keeps it at a higher
number. A reading it cannot be sure of is no reading: the change is
answered `503 SlowDown`. When it sees a claim it gives the bucket up: it
writes that it kept it, answers nothing more for it, and attaches to
whoever takes it.

**A device that takes the bucket** writes its claim, one more than the
highest number it has seen, and has that root confirmed. Only then it
reads the roots.

- If another device keeps the bucket at its number or higher, or claims
  a number that is not lower than its own, it gives its claim up and
  waits.
- Otherwise it takes the bucket as it is in the root of whoever kept it
  last: the tree, the changes that waited in that root, and the
  lendings. It writes `keeps` with its number, has that confirmed, and
  answers.

Why nothing told OK is lost: the keeping device's reading began after
its change was confirmed. If it showed no claim, the claim was not
confirmed when it began. The taker's reading began after its claim was
confirmed, so after the keeper's reading began, so after the change was
confirmed, and a reading that is built on holds every root that was
confirmed before it began. The taker has the change.

Why two devices do not keep one number: each of two takers reads after
its own claim is confirmed, so at least one of them sees the other's,
and whoever sees the other's gives up. Both may give up, and then
neither has it: each waits a time of its own choosing and claims again.
Nothing is settled by which key is lower, since the one with the lower
key may be the one that the other did not see.

Neither argument has a clock in it. The two minutes are when a device
tries, not why it is safe: a device that takes the bucket from a keeper
that was there after all takes it rightly, and the keeper gives it up
at its next change.

**A device that comes back** reads the roots before it answers
anything, as today, and finishes what its own root says: a claim that
it had written is decided as above, and a bucket it kept is given up
when somebody claimed it meanwhile.

**Reading.** A keeping device with a standby answers a read only when
it read the roots within the last thirty seconds and saw no claim. So a
device that still asks an old keeper reads what the bucket held then,
for half a minute at most.

**An upload in parts** that was open on the old keeper is not taken, as
with `s3 copy` today. The tool starts it again.

### Ending

| What | How | Phrase |
| --- | --- | --- |
| A seat that ends | Nothing. It ends at its hour. | no |
| An issuer's lending, at once | `seats end NAME` on the keeping device. Its seats are answered nothing by any keeping device from that moment. They can still store, as an ended seat can today, until their hour. | no |
| An issuer, for good | `seats revoke`: one revocation of today's kind, with the issuer's key and the serial of its appointment. Every storage server and hub refuses its seats. | yes |
| Every seat made before now | `seats revoke --made-before`: one record of a new kind. It ends every seat of today's kind and every appointment that was made before the moment it names. It touches no laptop, storage node or hub. | yes |

The record of the last row is kept one for a member, the one that names
the latest moment, and is handed to storage servers and hubs as a
revocation is. It is not one of the 256.

The bound itself stays, at 256 revocations of one member on a device. It
is there so that one member cannot make every device of a network keep
signed records without end. What changes is who meets it:

- a seat that ends is never revoked;
- an issuer is one revocation, however many seats it signed;
- `seats revoke` leaves room for 32 revocations, so that a lost laptop
  can always be revoked, and names the record of the last row when the
  seats it was asked to revoke do not fit.

### What is shown

`redundanet seats` lists issuers beside seats: the name, the buckets,
whether it reads only, since when, ended or not. `s3 status` says of a
bucket who keeps it, at which number, and who stands by. The log has
counts and short device names, no text of an issuer, no name of a
lending and no bucket, as today.

## Older agents, and the order of release

One release has everything: who reads and who makes.

RFC 0005 and RFC 0006 each took two, the first for every device to learn
a thing and the second to make it. One is enough here because of how an
agent from before fails:

- **A storage server or a hub from before refuses the connection** of a
  seat that ends: it does not read the certificate. A seat stores only on
  storage servers that know it, and while too few do, what its program
  stores is answered `503` and the agent's log says why. That is what a
  seat already meets on a server from before 3.0.83.
- **A device of the member from before does not read an object such a
  seat wrote**: a restore there ends with an exception for each such
  file, which says that no server could give the descriptor, and
  restores the rest. A storage node from before does not repair one.
- **An agent from before does not know the record that ends seats made
  before a moment**, and goes on admitting the seats of today's kind that
  it ends. This is the one place where an agent from before is less
  strict than a new one. Single revocations are what it knows, so `seats
  revoke` uses them while they fit.

So `seats appoint` asks the hub's status which versions the storage
devices run and says so when some are older, before it makes anything.

On the device itself the guards are as before. `seats appoint` and `s3
standby` refuse while the earlier agent that the updater keeps beside
this one would not read what they write: a book of version 3, and a tail
with records it does not know to keep through a fold.

A seat of today's kind, its text, `identity take`, `seats make`, `seats
lend` and the files that hand such seats over are unchanged.

## Limits, said plainly

- **A key that signs is at rest in the cluster.** Whoever reads the
  issuer's Secret signs seats for as long as the appointment stands. They
  reach what the cluster's seats reach today, the buckets lent with it,
  and nothing else: no key of the member, no other bucket. Where today's
  thief holds a number of seats, this one holds as many as they like.
- **Every pod in the namespace that carries the label is given a seat**,
  whoever made it. The namespace is the line, as today.
- **The issuer listens in the cluster.** It is the first thing of ours
  that listens anywhere but on loopback and on the transport. What
  reaches its port can ask, can try to pass for a pod, and can keep it
  busy. A fault in it gives away the issuer's key, which is what
  reading its Secret gives.
- **The network policy holds only where the cluster enforces it.** On a
  cluster that does not, every pod of the cluster reaches the port.
- **One key for a pod is each copy's memory.** With two copies a pod can
  be given two keys, one by each, and a copy that starts again has
  forgotten. Whoever can copy a pod's token can copy its seat too.
- **The issuer checks a token itself**, with the cluster's public keys,
  so its account has no right for the whole cluster (question 7). What
  the cluster's own check would add is the pod's account, deleted and
  made again under a pod that lives: the issuer goes by the pod, which
  it reads each time.
- **Code about a cluster is in the binary** for the first time: the
  check of a token and the reading of a pod.
- **An end is judged on each storage server's clock.** A server whose
  clock is behind admits a seat that ended, until its clock is set or a
  later manifest reaches it. A server whose clock is ahead refuses seats
  that are good, and with enough of those a pod's writes are answered
  `503`.
- **A pod whose issuer is away for longer than its seat lasts stops.**
  A seat of a day asks again after twelve hours, so that is half a day
  with no copy of the issuer answering.
- **A seat that ended can still be the signer of a new object** only in
  the hands of a device that can store, and a seat that ended cannot.
  That is the storage server's word and not a signature's.
- **Every share of what such a seat stores is 288 bytes longer.**
- **A network must know seats that end first**: enough of its storage
  servers, its hubs, and the member's devices that read the bucket.
- **A standby holds the member secret.** It is one more machine of the
  member's that does.
- **A switch takes two minutes and something.** Until then what the
  cluster stores is answered `503`, and tools try again. An upload in
  parts that was open starts again.
- **Every root a keeping device with a standby writes costs one more
  reading of the member's roots** before its changes are answered.
- **A keeping device that reaches too few storage servers answers
  nothing**, reads included, though it runs.
- **Two standbys that claim together both give up**, and the bucket has
  no keeper until one of them tries again.
- **A device that took a bucket from a keeper that was only slow has
  it.** The keeper gives it up at its next change. Nothing is lost and
  nothing is asked of a person, and the bucket has moved.
- **A read through an old keeper can be half a minute old.**
- **A seat of today's kind is as it was**: it does not end, it names one
  device, and it does not follow a switch.
- **The bound of 256 stays.** A member that used its revocations on
  seats of today's kind keeps them used.

## Alternatives considered

- **An end in the certificate, signed by the phrase.** The smallest
  change of form. Then an end is a day on which somebody types twelve
  words or the backups stop, people choose a year, and a year spares no
  revocation. With the keeping device in the cluster and the phrase in a
  file it would work, and that is the case that needs it least.
- **A seat as it is, kept alive by its keeping device**, which signs for
  each seat every hour that it is still good. The phrase still makes
  every seat, so the pool, its Secret and the count stay. Every device
  would learn a new record all the same.
- **The appointment as a role of the keeping device's certificate.** An
  agent from before refuses a certificate with a role it does not know,
  so the keeping device itself would be refused by every server that is
  not updated.
- **The keeping device as the issuer.** It is the one device that is
  there already. Outside the cluster it cannot check a pod's token
  without reaching into the cluster, and RFC 0005 puts that off for the
  same reason. Inside, it is what this document does.
- **No listener: the issuer reads the pod's key from its log and writes
  the certificate into the pod's annotations.** It needs the right to
  change pods, which is the right to change what they run, and a pod
  reads its annotations a minute late.
- **The seat's text handed over as today, with an end in it.** It keeps
  the key on its way through the cluster's servers, and the right to run
  commands in pods.
- **The script that hands seats over, as it is, and nothing new in a
  cluster.** It is built, its exits are met, and it opens no port. Its
  account runs commands in every pod of its namespace, which with "any
  pod with a label" is a program's own namespace, and whoever takes
  that account takes every pod there. Its seats do not end, a seat's
  key travels through the cluster's servers, and its two hardest rules,
  one living pod for a seat and the pod it may delete, are the ones
  that needed mending. It stays, for a cluster that allows no new
  service.
- **The script, with seats that end.** It would hold the issuer's key,
  make a seat for each pod and pipe it in, and pipe a new one into
  every pod that stays, twice a day. No port, and every weak point of
  the script kept: the right to run commands, used more often, and a
  key on its way each time.
- **A lease with a clock**: the keeping device keeps the bucket for a
  time and renews it, and a standby takes it when the time ran out. It
  is right only while every device counts time alike, and a laptop that
  slept does not: it wakes with time left on its own count. It also
  writes a root every half a minute for nothing. The rule here has no
  clock in it.
- **The storage servers decide who keeps a bucket**, by a record of its
  own that they take from one device at a time. It is the form that
  would let several devices write one bucket. It is a new signed record
  on every storage server and a root that is no device's, which RFC 0004
  turned down. Later, if one keeper at a time proves too little.
- **A tie settled by the keys.** Tried, and wrong ("The switch").
- **The lendings handed from the keeping device to its standbys**, each
  time they change. A lending that was ended a second before the keeper
  died would be in force on the standby. In the root, a device that
  takes the bucket reads them with it.
- **Revocations that say what they name**, so that a device could drop
  the ones a later record covers. A revocation with a new field is one
  that an agent from before does not read, and so does not apply.
- **No bound on revocations.** Any member could then fill every device
  and hub.

## Step 1 as built

Built on 29 December 2026 and tried the same day, with a build, on a
test network made for it on one machine: a hub, four storage devices
under 2-of-3, a device of a member that keeps a bucket, an issuer with
`--local`, and agents started as `redundanet pod --seat-from` in the
place of pods. One storage device and a second device of the member ran
the last release, 3.0.95. Nothing of it is released.

### What it is

- **The records.** `Appointment` and the rule for a seat that ends are
  in `internal/identity`: `verifySeat` is the one place an issuer's
  signature is taken, and a certificate of today has no new field and
  is byte for byte what it was. `SeatsEnded` is the record that ends
  seats made before a moment. Known-answer tests pin the three.
- **At the door.** `Policy.AllowAt` in `internal/manifest` refuses a
  seat from its end on, one whose issuer is revoked and one the
  member's record ends. The clock is the device's, and never earlier
  than the signing of the manifest in force. A storage server, a hub
  and a device hold the connections they have to it again every half
  minute and when a record arrives, and a storage server and a keeping
  device ask at every request of a seat.
- **The record that ends seats** is kept one for a member, the latest,
  in `seats-ended.cbor`. A hub takes it on a frame of its own, keeps it
  and sends it to each device that connects; a storage server takes it
  from a device of the network. Neither takes it from a seat or from a
  storage node that holds no key.
- **The book.** An issuer is an entry of the list of seats in
  `seats.json`, by its public key and the serial of its appointment.
  The file has version 3 while it holds one, and is what it was, byte
  for byte, when the last one left.
- **The commands.** `seats appoint`, `seats end` for an issuer, `seats
  revoke` for an issuer and with `--made-before`, `seats show` for an
  issuer's file, `issuer --local`, and `--seat-from`, `--issuer` and
  `--seat-token` on `pod` and `agent`.

### Where it differs from the design

- **No short day.** The steps had the seat's end tried "on a network
  run with a short day". A seat's hours are real hours and the least is
  one, so the trial made seats of one hour and waited.
- **`seats appoint` has `--days` and `--yes`.** `--days` is the
  appointment's own end. `--yes` goes on without asking where a hub
  lists storage devices that are older. Where no hub answers, the
  command says so and goes on: a network whose hub does not answer
  would otherwise appoint no issuer.
- **A seat that ends has no text.** `rn3:seat:` is for a seat that is
  handed over. A seat that ends is asked for, and `seats lend` makes
  none.
- **A certificate that was signed again is kept in memory.** The
  identity file is written once, at the first start, as RFC 0005 has
  it. An agent that starts again asks its issuer before it connects,
  once and for ten seconds, and then starts with what it has: a start
  is not held up for an issuer that does not answer.
- **`issuer --standby` and the lendings in the root** are step 3's.
  `seats appoint` and `seats end` answer when the book is written.
- **`--made-before` takes `now` or a moment that is past**, and refuses
  one that is still to come.

### What the trial showed

- **An issuer is appointed.** The text was written once, to a file for
  its owner alone, in one line. The book had version 3 and no text in
  it. `seats` listed the issuer by its public key, and `seats show`
  read the file.
- **A program stores and reads through a seat that ends.** An agent
  with no identity asked the issuer, had its seat in a second and
  attached to the bucket. A 3 MB object was stored in 0.2 s and read
  back identical in under 0.1 s. The keeping device's status counted
  the changes under the issuer's lending.
- **Signed again at half of its life.** A seat of one hour was signed
  again thirty minutes after it was made, to the second. The agent
  closed its connections and made them again within 20 ms, and the
  requests after that were answered. An agent that was started again
  after the seat in its identity file had ended asked before it
  connected and answered its program. With the issuer stopped it
  started, answered `503` and said why in its log and its status, and
  half a minute after the issuer was back it had a seat and answered.
- **The seat is refused after its end.** A device that was not told
  its issuer answered `200` two seconds before the end of its seat and
  `503` in the second of it. The hub closed its channel two seconds
  later and the storage devices and the keeping device thirteen
  seconds later, and each refused it after that.
- **An issuer is ended, then revoked.** After `seats end` its seat was
  answered `403` at once, and the seat of another issuer went on. After
  `seats revoke` the storage devices and the hub refused the seat,
  naming the issuer, with one revocation, and the issuer left the list.
- **One record ends every seat made before a moment.** `seats revoke
  --made-before now` reached the hub and the three storage devices that
  know it. Three seats in use were answered `503`, the book went back
  to version 1, and an issuer appointed afterwards worked.
- **An agent of the last release refuses the seat.** The storage device
  on 3.0.95 refused the certificate, and what the seat stored went to
  the three others.
- **A device of the member on the last release does not read what the
  seat stored.** Its restore of the bucket's state ended "complete with
  exceptions": one for each object a seat that ends wrote, and the rest
  restored. The keeping device restored all of it, identical.

### What the trial found, and what was changed

- **A device on a seat dialled a storage device that refused it about
  thirty times a minute, without end.** A hub names the dialer by who
  asked first, and a pod asks first. A device on a seat now leaves a
  peer that refused its certificate alone for half a minute, then for
  twice as long each time, up to ten minutes. No other device does: a
  laptop that was admitted a minute ago is refused only until its peers
  read the manifest.
- **With that, a read waited thirty seconds.** Each try brings a
  connection up for the moment the peer takes to refuse it, so the peer
  never counted as out of reach, and a read that asks every storage
  device waited its whole time on that one. From a refusal until a
  connection is filed again, a request to that peer is now answered at
  once. Reads beside the device on 3.0.95 took under 0.1 s after it.
- **A seat that was ended answered its program after 42 seconds.** A
  peer that looks again and no longer admits a seat closes the
  connection with a word for it. A device on a seat takes that word as
  a refusal too, and answered `503` within 20 ms of a revocation after
  it.
- **The status of a device that was not told its issuer** said that
  the agent asks for another seat. It says now that it asks nobody.

### What was left as it is

- **Where the storage device of the last release dials**, the device
  on the seat does not see the refusal: the other end gives up its own
  handshake. Requests then wait for that storage device as for one that
  is switched off: their whole time in the first 45 seconds after the
  agent starts, and no wait after that.
- **A storage device of the last release dials a seat that ends about
  forty times a minute**, each time the seat asks the hub for it, and
  gives up each time. It stops when the device updates.
- **A device whose seat has ended tries its hub every 16 seconds.**
  That wait is every device's, and a seat that ends is a device that
  stops.

### What was not tried

- Windows.
- The question `seats appoint` puts to a hub about older storage
  devices: a hub's status address is an `https` one and the test
  network had none. It is tried in a test, and the test network's hub
  listed the device on 3.0.95 with the fields the question reads.
- A `--days` that passes.

## Step 2 as built

Built on 29 December 2026 and tried the same day, with a build, on a
test cluster: k3s 1.37 on one arm64 node, with the network policies k3s
enforces by itself, Velero 1.19.0 and restic 0.20.0. The test network
ran beside the cluster on the same machine: a hub, three storage devices
under 2-of-3 and a device of a member that keeps the buckets, outside
the cluster. Nothing of it is released.

### What it is

- **Who may ask in a cluster.** `Cluster` in `internal/issuer` is the
  second answer to who may ask, beside `Local`. It checks a pod's token
  itself: the signature against the cluster's public keys, which it
  reads from the cluster's own server and reads again when a token
  names a key it does not know; the time; one audience, the issuer's
  own; the issuer's own namespace. Then it reads the pod the token
  names, as its own account, and refuses a pod that is gone, that is a
  later pod of that name, that carries no label, that is being deleted
  or that has ended.
- **`issuer --kubernetes`** listens on the pod's address. The command
  takes exactly one of `--local` and `--kubernetes`, and does not start
  where it cannot read the cluster's keys.
- **The files.** `agent/deploy/issuer` has the issuer (two copies, an
  account with one right, an address, a network policy), a policy for
  any pod with a label, a policy for Velero's pods and a patch for
  Velero's server. The chart runs an issuer of its own with
  `identity.issuer`. Each has a check that runs without a cluster.
- **A pod asks again sooner.** A pod that was given no seat asks again
  after a second, then after two and four, then every five.

### Where it differs from the design

- **The issuer checks a token itself**, which was question 7. Its
  account reads a pod of its namespace and has no other right. The
  cluster's own check was run on the same tokens beside it: it took
  the tokens the issuer took, and refused the two the issuer refused
  as tokens, the one of a pod that was gone and the one made for
  another audience.
- **A pod that has ended is refused**, as one that is being deleted is.
- **The names an issuer remembers are bounded**, at 65,536. When it
  holds that many it forgets those whose last seat has ended, and a
  name that then finds no room is given no seat: the rule of one key
  is not left out for a count.
- **The policies are files of their own**, beside the ones of a pool,
  and read the issuer's public key from a ConfigMap of the pod's
  namespace. A namespace is named for one way or the other
  (`redundanet.com/seats=issuer` or `=on`), the pool's files stay as
  they are, and the policy that refuses a labelled pod is one policy
  in both folders.
- **The chart runs its own issuer.** A release with `identity.issuer`
  has the issuer's six objects in it, which the backup leaves out as
  it leaves out the rest of the release.
- **The issuer's pods set a group for their file.** The Secret is
  mounted for a group, since the image runs as a user that is not
  root. The chart's backup pod still sets none.
- **A keeping device in the cluster does not appoint an issuer at its
  start**, which was question 8. A person runs `seats appoint` in the
  pod once, with the phrase on its input, and the text goes from the
  pod into the Secret without touching a file. A device that did it by
  itself would have to write a Secret, and no pod of these files has
  that right.
- **`issuer --standby`** is step 3's.

### What the trial showed

- **A pod asks and is given a seat.** The cluster put the agent first
  in a labelled pod, with the issuer's key from the ConfigMap and a
  token of the pod's own in the agent's container alone. The pod had
  its seat a second after its first question and was ready seven
  seconds after it was made, and restic stored a snapshot through it.
- **Ten pods at once** were each given a seat, ten different devices,
  three by one copy of the issuer and seven by the other. All ten were
  ready 7 to 15 seconds after they were asked for.
- **What is refused.** Asked from the node, which reaches a pod's
  address whatever the network policy says: a question without a
  token; a token made for the cluster's own server; the token of a pod
  without the label; of a pod of another namespace; of a pod that was
  gone; of a pod that was gone with another of its name in its place;
  and a second key shown with a token whose pod had asked that copy.
  A labelled pod's own first key was given a seat. No token was in a
  log of the issuer.
- **Who reaches the port.** A labelled pod of the namespace did. A pod
  of the namespace without the label did not, and neither did a
  labelled pod of another namespace, by the issuer's name or by a
  copy's own address.
- **One copy killed.** Three pods made afterwards were given their
  seats by the other, within seven seconds.
- **Both copies away for an hour.** The pods that had their seats went
  on, and one stored a snapshot at the end of the hour. A pod made
  meanwhile waited with its program not started, and was ready twelve
  seconds after the issuer was asked for again.
- **Signed again at half of its life, in a pod.** A seat of one hour
  was signed again thirty minutes after it was made, to the second,
  for the same pod and the same key, with a token the cluster had made
  since: a token lasts ten minutes. The agent was not started again,
  and the pod stored after it.
- **A namespace is backed up and brought back with one Secret in the
  cluster.** The chart with an issuer stored its first backup 14
  seconds after `helm install`. The pod that backs up mounted no
  Secret of the member's, and the backup held the namespace's objects
  and none of the issuer's. The namespace was deleted with its volume and brought back
  by the page's steps, with the issuer's Secret, the two settings and
  no phrase: the files were the same in content, owners and modes, and
  the new pod stored its first backup 47 seconds after the namespace
  was made again.
- **Velero with an issuer.** Velero's server was given the agent by
  the policy and a seat by the issuer, and called its location
  `Available`. A backup of a namespace with a volume completed in 16
  seconds: the pod Velero made for the volume asked and was given a
  seat. The namespace was deleted and restored, the files the same.
- **The cluster is gone.** Velero was taken away with everything of
  its namespace, a new issuer was appointed on the keeping device and
  the old one ended. Velero listed its backup about a minute after it
  was installed again, and restored the namespace with the location
  read-only, the files the same: 113 seconds from the first command
  to the restored namespace.
- **The keeping device in Velero's pod.** The pod made a device from
  the phrase, the bucket was made, and the issuer was appointed in the
  pod and put into a Secret by one command. A backup with a volume
  completed, the namespace was deleted and restored the same, and the
  two pods Velero made for it asked the issuer. Velero's upkeep of its
  two repositories ran by itself in the two hours after: each of its
  three pods asked the issuer, was given a seat and ended well.
- **A labelled pod in Velero's backup.** Velero took the program's two
  volumes and none of the four the policy adds. The namespace was
  deleted and restored: the ConfigMap and the namespace's label came
  back, the issuer's Secret did not, and the issuer's pods and the
  program's waited. 22 seconds after the Secret was made again the pod
  was ready, with one agent in it and its volume as recorded.
- **An issuer is ended, then revoked.** Two seconds after `seats end`
  on the keeping device a pod's program was answered `403`. A pod made
  after that was given a seat by the issuer, which still had its file,
  and the keeping device answered it that no bucket is shared with it:
  the pod was never ready. In the second of `seats revoke` the hub and
  the storage servers closed the connections of the sixteen seats of
  that issuer that were connected, and named the issuer as revoked:
  one revocation.
- **An issuer is changed for another.** In a namespace set up from
  the files, the Secret and the ConfigMap were made again from a new
  appointment and the issuer and the program were started again: the
  program's new pod asked the new key and was ready 35 seconds later.
  With the chart, `helm upgrade` with the new key made the issuer's
  pods and the backup pod again, and the new pod stored a backup 8
  seconds later. The old issuer was ended after each.
- **The way of before, with this build.** A pool of two seats, the one
  that hands them over and a labelled pod in a namespace named for a
  pool: the pod was handed its seat and stored, as before.

### What the trial found, and what was changed

- **Without the ConfigMap, every pod of the namespace was refused.**
  The two policies first refused a pod where their parameter was
  missing. That is the whole namespace: Velero's server and node agent
  and the issuer's own pods were not made, with a reason that named no
  ConfigMap. Now a policy without its parameter changes nothing, and a
  second policy refuses the pods that should have been given the agent
  and were not, with a reason that names the ConfigMap. A pod that
  does not ask is made as ever.
- **The chart's issuer went on with the file it had read.** An issuer
  reads its file once, and nothing in its pods changed with a new key
  in the settings. Its pods carry the key as a note now, so that
  another key makes them again.
- **A pod's first question was refused by the network.** For a moment
  after a pod starts, the cluster's network has not yet let its
  address through the policy of the issuer's port, and the connection
  was refused in three starts. The pod asked again five seconds later,
  which was most of its start. It asks again after a second now, and a
  pod started that way had its seat a second after the refusal.

### What was left as it is

- **A second key from the other copy.** A token copied out of a living
  pod was given a second key by the copy the pod had not asked, as
  "Limits" says. It was given none by the copy the pod had asked.
- **The chart's pod reads the issuer's Secret where it backs up
  objects.** Its `kubectl` container reads every Secret of the
  namespace, to back them up, and leaves this one out of the backup.
  The pod mounts none.
- **After Velero's restore of a namespace, the issuer's Secret is made
  again by a person**, as the pool's is. It is in no backup.

### What was not tried

- A cluster of several nodes: a node lost with a copy of the issuer on
  it, and the network policy across nodes.
- A cluster whose network enforces no network policy.
- An amd64 node.
- The cluster's keys changed while the issuer runs. A test holds it.
- A seat of a day signed again in a pod: a seat of an hour was.
- Released binaries, which is step 4.

## The steps, in order

One release. Each step is a pull request, and ends with something that
runs.

1. **The network knows a seat that ends.** The appointment, the two
   fields, the one rule, the time at the door and at every request, the
   record that ends seats made before, on a storage server, a hub and a
   device. `seats appoint`, the lending by issuer, `seats revoke` for an
   issuer and `--made-before`, `issuer --local` and `pod --seat-from`.
   *Tried with a build on a test network:* a program on one machine
   stores and reads through a seat that ends; the seat is refused after
   its end, an hour after it was signed, since a seat's hours are real
   ones; an issuer is revoked and its seats are refused; an agent of the
   last release refuses the seat and a laptop of the last release does
   not read what the seat stored. Built and tried: "Step 1 as built".
2. **A pod asks.** `issuer --kubernetes`, the policies and the files of
   `agent/deploy`, the chart. *Tried with a build on a test cluster:* a
   namespace is backed up and brought back with one Secret in the
   cluster; ten pods at once are each given a seat; a pod without the
   label, a pod of another namespace and a token copied out of a pod
   that is gone are refused; a token shown with a second key is refused;
   a pod without the label does not reach the port; one copy of the
   issuer is killed and new pods are given their seats; both are killed
   for an hour and the pods go on. Built and tried: "Step 2 as built".
3. **Several devices that keep.** `s3 standby`, `s3 take`, the two
   records in the tail, the reading before OK, the lendings in the root,
   the seat that follows. *Tried with a build on a test network:* the
   keeping device is killed in the middle of a backup, many times, and
   every object a tool was told OK for is read back from the device that
   took the bucket; the keeper is cut off from the standby and not from
   the storage servers, and gives the bucket up; it is cut off from the
   storage servers and answers nothing; two standbys start together; a
   seat follows the switch without a person.
4. **The release, and the exits** of the three with the released
   binaries, on the test network and the test cluster. Their record is a
   change of this document and of `docs/`.

## What this changes

In RFC 0005, of its limits: "A seat that was ended can still store,
until it is revoked" becomes "until its hour"; "Ending seats for good
takes the phrase, and has a bound" is so for an issuer, once; "The seats
are a number", "The one that hands seats over reads the pool and runs
commands", "A seat on its way passes through the cluster's own servers"
and "No seat without the keeping device" go for a cluster that uses
this. "A seat is made with the phrase and with nothing else" becomes: an
issuer is appointed with the phrase and with nothing else, and it signs
seats that end and nothing else.

In RFC 0004: "One device keeps a bucket" stays. "When it is lost, a
person takes the bucket over on another device" becomes: a device that
stands by takes it.

In `CLAUDE.md`, at the step that builds each: the rule on what a seat is
made with; a new rule that an issuer's signature is checked in one
place and is good for one thing; a new rule that a keeping device with a
standby answers OK only after it read the roots; the rule that the local
API and the S3 interface are loopback only gets a neighbour, which says
what the issuer's listener may and may not do.

## The questions

Each with what this document assumes.

1. **How long is a seat?** A day, asked for again after twelve hours. An
   appointment may allow up to a week.
2. **Does an appointment end by itself?** No, unless `--days` says so.
   One that ends is the chore of the first alternative again, once a
   year where that was every day.
3. **How long before a standby takes the bucket?** Two minutes, and a
   minute more for each standby after the first.
4. **Is the bound of 256 raised?** No. Nothing a person does meets it
   after this, and `seats revoke` keeps room for devices. Raising it to
   a few thousand is one line, if a member that used its revocations on
   seats of today's kind needs room.
5. **Do seats of today's kind stay?** Yes, as they are, with their
   files, for a cluster that allows no new service. The pages give the
   new way first. The script gets fixes and nothing new, and whether it
   stays is decided after the exits.
6. **Does `seats appoint` refuse while storage devices are older?** It
   says which are, and asks. A refusal would need the hub, and a network
   without one that answers could appoint nothing.
7. **Is the check of a token the cluster's own, a right for the whole
   cluster, or done by the issuer with the cluster's public keys, a
   right for nothing?** Both are tried on the test cluster in step 2,
   and the issuer checks the token itself if that holds: a token names
   its pod, and the issuer reads that pod in its own namespace either
   way, so the cluster's own check adds little. Tried in step 2, and it
   holds: the issuer checks the token itself, and the design above is
   written that way.
8. **Does a keeping device in the cluster appoint an issuer by itself?**
   No, as built: a person runs one command in the pod. A device that
   handed the issuer's text to the cluster by itself would need the
   right to write a Secret, and no pod of these files has one.
