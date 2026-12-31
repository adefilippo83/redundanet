# RFC 0007: Seats that end

A seat is good until the phrase is typed to revoke it, it is handed to a
pod by a program that runs commands in pods, and it asks one device that
has to be there. This document changes the three: a seat ends by itself
after a day, a pod asks for its own, and more than one device can keep
the bucket.

- Status: Implemented. Its three steps are built and released together in 3.0.96, on 30 December 2026: step 1 (the network knows a seat that ends), step 2 (a pod asks) and step 3 (several devices that keep). Each was tried with a build, on a test network and on a test cluster, on 29 and 30 December 2026 ("Step 1 as built", "Step 2 as built", "Step 3 as built"), and their exits ran on 30 December 2026 with the released binaries ("The exits"). The design was tried in one process before that ("What was tried"). A fifth step, which holds what a root says of a bucket to the devices the bucket is shared with, is built and was tried with a build on a test network on 31 December 2026; it is not released yet ("Whose word about a bucket counts", "Step 5 as built").
- Version: 4
- Date: 2026-12-30; the release in 3.0.96 and the exits with the released binaries added the same day; step 5 designed and built on 2026-12-31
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
files that put it there ("Step 2 as built"). Step 3 is built as well:
a device that stands by for a bucket and takes it when the one that
keeps it is lost, with whom it was shared with and lent to, and the
attached devices and the pods that follow it there ("Step 3 as built").
The three are released together, in 3.0.96 of 30 December 2026, and
their exits ran that day with the released binaries ("The exits").
A fifth step is built and not released yet: it holds what a root says
of a bucket to the devices the bucket is shared with ("Whose word about
a bucket counts", "Step 5 as built").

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

**A device the member revoked** is in no reading. From the moment a
device has the revocation of every certificate of another, it leaves
that device's root out, whether the root reads or not: what it says of
who keeps or claims a bucket counts for nothing, and it makes no
reading unsure. No device takes a bucket from it by itself or attaches
to it by itself; a bucket that only such a device kept is taken over by
hand, with `s3 copy --device`, at a person's word. A revocation that
names a serial ends a certificate and changes nothing here.

**An upload in parts** that was open on the old keeper is not taken, as
with `s3 copy` today. The tool starts it again.

### Whose word about a bucket counts

*Step 5. Designed on 31 December 2026 and built that day ("Step 5 as
built"); not released yet. "Where the rule is in force" was added with
the build, after its trial beside a device of the release before.*

The switch as built reads `keeps` and `claims` in the root of every
device of the member. Until a device is revoked its root counts as any
other, whether the bucket was ever shared with it or not. This step
holds what a root says of a bucket to the devices the bucket can be
with.

**The rule.** A device goes by what a root says of a bucket only when
the root is of its circle for that bucket:

- on the device that keeps the bucket, the circle is the devices it
  shares the bucket with by its own list, and the ones that wait
  (below);
- on a device that is attached to the bucket, or stands by for it, the
  circle is the device it is attached to and the devices which that
  one's root names as shared with (`lnd`), and then the same from every
  device of the circle whose root says that it keeps the bucket or kept
  it;
- a bucket shared with every device of the member has every device in
  its circle, as today.

Outside the circle a `keeps`, a `claims` and a `stands by` count for
nothing: the keeping device does not give the bucket up for it, a
device that stands by does not wait for it, and an attached device does
not follow it. A device attached to a bucket that has no number has a
circle of one, the device it is attached to, so a root moves it
nowhere.

**A device that takes the bucket** goes on only when the root of the
device it takes the bucket from names it, and not as a device that
waits (below). It looks before it writes its claim, and writes none
when that root does not name it; it looks again once the claim is
confirmed, and gives the claim up when the root it reads then does not.

**A device that waits.** Whom a bucket is shared with changes while
other devices read, so a root names a device in one of two ways: the
bucket is shared with it, or it waits. A device that waits is counted,
by the device that keeps the bucket and by every device that reads its
root, and takes nothing: it is in the circle, and no root that says it
waits lets it take the bucket. Every change of whom a bucket that has a
number is shared with passes through it.

- *Sharing.* The keeping device writes that the device waits, and has
  that root confirmed. Then it reads the roots, as it does before it
  answers OK for a change, and only when no device of the circle claims
  the bucket does it write that the bucket is shared with the device.
  Otherwise the bucket is not shared, and the command says so.
- *Taking back.* The keeping device answers the device no longer, at
  once, and writes that the device waits. Once that root is confirmed
  it reads the roots. A device that claims nothing there is named no
  longer. A device whose claim is there may have read the root before:
  it waits, and is counted, for as long as it claims, and the keeping
  device gives the bucket up to it as it does today.

The devices that wait because the bucket was taken back from them are
in a file of their own, `s3-unsharing.json`, so that a restart does not
forget them. A device that takes the bucket takes them along as they
are, waiting, and ends their waiting itself. A device that waited to be
shared with, on a keeping device that stopped before it was, is one of
them.

**Why nothing told OK is lost, still.** The argument of "The switch"
needs one thing more: a device that goes on with a taking is counted by
the device that keeps the bucket and by every other device that takes
it. A device goes on only when a root names it as shared with, in a
reading that began after its claim was confirmed.

- That root was written after a reading showed no claim, and that
  reading began after the root in which the device waits was confirmed.
  So a device whose claim was confirmed before the reading began was
  seen in it, and the bucket was not shared. A device whose claim was
  confirmed later reads later still: it finds the new device named, as
  one that waits at the least, counts it, and takes it along with the
  bucket.
- A device that is named no longer claimed nothing in a reading that
  began after the root in which it waits was confirmed. A claim it
  writes later is followed by a reading that shows it as waiting, or
  not at all, and it gives the claim up.
- What the keeping device counts is what its root names, in one way or
  the other, from before the root says so until after it says so no
  longer. So a device that reads its root counts the devices it counts.

A device of an earlier release goes on with a taking whatever a root
says of it, and counts every device. It is kept from the bucket in
another way: it takes none whose root carries the mark ("Where the rule
is in force", below).

**Where the bucket went.** A device that let a bucket go keeps nothing
of it, and its root no longer says whom it was shared with. So that a
device still attached to it finds the bucket, `stands by` carries the
key of the device its writer is attached to, and a reader takes that
device into the circle. A device that let a bucket go and does not
stand by for it says nothing: a device still attached to it stays where
it is until a person attaches it again.

**A bucket that was given up and not taken** goes on saying whom it is
shared with, which its root does not say today, so that a device named
there can take it.

**Where the rule is in force.** A device of an earlier release goes by
the root of every device of the member. Two devices that can both take
a bucket and count differently can each take it, each finding nobody
ahead. So whether the rule holds for a bucket is not a matter of the
release a device runs: the root of the device that keeps the bucket
says it, where every device reads it.

- *The mark.* A device that keeps a bucket with a number writes a mark
  beside its `kps`, in every root: the bucket is held to its circle, in
  force or not yet. An earlier device does not read the mark, and a
  device that does not read what a root says of a bucket's lending
  takes no bucket from it. So from the first root with the mark on, no
  earlier device takes the bucket.
- *In force.* The keeping device puts the rule in force once a root
  with the mark is confirmed and a reading that began after it shows
  nobody ahead, of every device of the member and by all they say. A
  taking that an earlier device began on the root before is in that
  reading, since its claim was confirmed before it read: the keeping
  device gives the bucket up to it, as today. A bucket that is given
  its first number is in force from the root that says the number,
  since nothing took a bucket that had none. So is a bucket taken from
  a device whose root says that the rule is in force.
- *Until then*, and for a bucket whose keeping device runs an earlier
  release, every device counts every device and all they say, as
  today. A device that is attached or stands by reads this in the root
  of the device of its circle that keeps the bucket at the highest
  number: a root without the mark, or with the mark not in force yet,
  is one of an earlier device, or of one that has just updated itself.
- *From then on* a claim counts only as a device that has this step
  writes it, which a flag on the claim says. An earlier device writes a
  claim, finds that it cannot take the bucket and gives the claim up: a
  keeping device that gave the bucket up for it would give it up for
  nothing, as often as that device tries. A `kps` of a device of the
  circle counts as it is written.
- *An earlier device that let a bucket go* stands by for it without
  saying for which device. A device still attached to it that finds no
  device of its circle keeping the bucket goes by every device there,
  as it did before this step, and finds the bucket.

**The records.** There is no new record. A `lnd` has two new flags. One
is for the device that waits. The other makes the mark: a `lnd` that
names nobody, whose number says that the rule is in force, 1, or not
yet, 0. A `clm` carries that second flag when a device that has this
step writes it. `sby` gains the key of a device, in the field every
record of the tail has, and `lnd` is written beside a `kps` that was
given up. A device of an earlier release reads a `clm` and a `sby` as
it reads them today. It does not read a `lnd` with a flag it does not
know, and a device that does not read a lending does not take the
bucket: so an earlier device takes no bucket whose root carries the
mark, which is every bucket with a number on a device that has this
step.

**Older agents.** The design first said that no guard is needed, since
a device that counts more devices than it has to is as safe as it is
today. That is so for one device. It is not so for two that can both
take a bucket, one of an earlier release and one that has this step:
the first counts a device that the second does not, and each can find
nobody ahead. The trial beside a device of the release before showed
it ("Step 5 as built"), and the mark is the answer: a root says which
rule holds, and an earlier device takes no bucket where the new one
does.

- An earlier device that stands by for a bucket whose keeping device
  has this step takes nothing, by itself or with `s3 take`: it writes a
  claim, says that it does not read the root, and gives the claim up.
  It is attached and follows as before, and stands by again once it has
  updated itself. Until then another device has to stand by for the
  bucket.
- A new device beside an earlier keeping device counts every device, as
  that one does, and takes the bucket by the rule of step 3. Once it
  keeps the bucket its root says the mark, and the rule is in force
  after its next reading.
- An earlier keeping device that updates itself says the mark in its
  first root, and puts the rule in force after the reading that
  follows, as it starts.
- A new device does not take a bucket from an earlier keeping device
  that gave it up and has not let it go, since that root names nobody:
  the earlier device takes it back after a minute and a half, as today.
- `s3 take` on an earlier device that the bucket is not shared with
  takes nothing either, and makes no bucket of that device's own.
- A keeping device that is put back to an earlier release writes its
  root without the mark, and every device counts for its buckets again.
- No order of release is asked: a hub and a storage server have no part
  in it.

**What changes for a person.**

- `s3 take` is refused on a device that is not attached to the bucket
  and never kept it: it attaches first, which says whose bucket it is.
- A bucket shared with every device of the member can be taken by
  every device. A bucket that devices stand by for is shared with those
  devices by name, and the docs say so.
- An attached device that slept through a switch, and whose device
  said nothing of where the bucket went, is attached again by hand.
- `s3 share` of a bucket that has a number is answered once the
  storage servers hold it, a second or two later. It is refused while
  they cannot be reached, and while a device claims the bucket.
- `s3 unshare` of a bucket that has a number says so when a device
  waits still: one that claims the bucket just then. Its claim is
  decided within a minute or two, and revoking a device that is lost
  with its claim ends the waiting.
- A device of an earlier release takes no bucket whose keeping device
  has this step, and says that it does not read the root: it is updated
  first. `s3 status` says, on a device that keeps a bucket or stands by
  for one, where every device counts for it still.

**What it does not do.** A device the bucket is shared with is trusted
with it as before: it can take it, and what its root then says of the
bucket counts, until the device is revoked. The first attachment is a
person's word, or the one device that answers for the name
(`--s3-attach`), and nothing here checks it. A seat reads no root and
is held to the devices its issuer named, as before.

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
the release before, 3.0.95. It is released in 3.0.96.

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
- **An agent of the release before refuses the seat.** The storage
  device on 3.0.95 refused the certificate, and what the seat stored
  went to the three others.
- **A device of the member on the release before does not read what the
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

- **Where the storage device of the release before dials**, the device
  on the seat does not see the refusal: the other end gives up its own
  handshake. Requests then wait for that storage device as for one that
  is switched off: their whole time in the first 45 seconds after the
  agent starts, and no wait after that.
- **A storage device of the release before dials a seat that ends about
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
the cluster. It is released in 3.0.96.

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
- Released binaries: those were the exits ("The exits").

## Step 3 as built

Built on 29 December 2026 and tried that day and the next, with a
build, on a test network and on the test cluster of step 2. The test
network had a hub, three storage devices under 2-of-3 and four devices
of one member: one that keeps a bucket, two that stand by for it and one
that is attached, where a tool writes. All ran on one machine. It is
released in 3.0.96.

### What it is

- **The records.** Five records stand in a device's tail through every
  fold: `kps`, that the device keeps a bucket at a number, or kept it
  at that number and gave it up; `clm`, that it claims a bucket at a
  number; `sby`, that it stands by for a bucket, with its wait; `wtd`,
  the wait it stood by with when it took a bucket it keeps; and `lnd`,
  whom a bucket it keeps is shared with and lent to. One record is a
  change, `gvn`: a bucket leaves this device because another keeps it,
  and nothing of it is deleted.
- **The reading before OK.** A device that keeps a bucket with a
  number reads the member's roots after the root that carries a change
  is confirmed, and answers OK only when the reading is sure and shows
  no device ahead. While nothing asks it reads every twenty to thirty
  seconds, and it answers a read within thirty seconds of a sure
  reading.
- **`s3 standby` and `s3 take`.** A device that is attached to a
  bucket stands by for it, with a wait of two minutes or the one given
  with `--after`, or takes it at once. Both are the command line's
  alone.
- **A taking.** The claim is written and confirmed, the roots are
  read, and the device gives way or makes the bucket its own from the
  root of whoever kept it last: the tree, the changes that waited,
  whom it is shared with and the issuers it is lent to.
- **The device that kept it** gives the bucket up when it reads a
  claim or a later number, forgets whom it shared and lent it to,
  attaches to the device that took it, lets go of the bucket and
  stands by for it in its turn.
- **A device that comes back** has its own root confirmed again and
  finishes what that root says, before it answers anything for a
  bucket that has a number.
- **The others follow.** A device of the member finds the device that
  keeps the bucket in the roots. A seat asks the devices its issuer
  named.
- **`issuer --standby KEY`**, and `identity.issuer.standbys` in the
  chart. The issuer's answer names the devices that stand by, and a
  device on a seat keeps them in a file of its own.
- **What is shown.** `s3 status` says of such a bucket who keeps it,
  at which number, who stands by, and on a seat how many devices it
  follows a bucket to.

### Where it differs from the design

- **A bucket is given its number when a device first stands by**, by
  the device that keeps it, which has to answer then. A bucket nobody
  stands by for has no number and reads no roots: it is answered as
  before this step.
- **Five records stand, not two**, and one more is a change. Who
  stands by is in the roots so that a second device knows to wait a
  minute longer than the first, in the order of their keys. Whom a
  bucket is shared with and lent to is in the root of the device that
  keeps it, since the lists themselves are files of that device: this
  is "the lendings in the root" of the steps. The wait a device took a
  bucket with is in its root for the device it took the bucket from.
- **A device that lets a bucket go stands by for it**, with nobody
  asking, so that a bucket that moved once has a second device again
  when the first is back, and moves back the same way. The root that
  says the bucket left the device says, too, that the device stands by
  for it: an agent that stops between the two finds both or neither.
  Its wait is the one the device that took the bucket stood by with,
  and two minutes where that device took the bucket by hand. `s3
  standby --off` there ends it, and is not overruled; so does `s3
  detach`, since a device stands by for a bucket it is attached to.
  The design had a person run `s3 standby` after every switch, and the
  step was first built so ("What the trial found", 16).
- **Such a device takes the bucket back only from a device that has
  answered it.** The silence of the device that took the bucket counts
  from its first answer, as `s3 standby` by hand asks the keeping
  device before a device stands by. Two devices that reach the storage
  servers and not each other would otherwise take the bucket from one
  another in turns (17). An agent that is started again knows only
  that it stands by, and counts from its start.
- **The devices a seat follows to come with the issuer's answer**, and
  are in no certificate. A device on a seat keeps them in
  `seat-standbys.json`, and `seat-keeper.json` is byte for byte what it
  was.
- **The keeping device reads the roots while nothing asks**, so it
  gives a bucket up without waiting for its next change.
- **A reading that ended beside a root of the device's own is made
  once more.** A fold has a root of the keeping device confirmed
  beside the changes, so a reading that a change waits for can end
  with an older root of that device than the one it confirmed. That
  looks like storage servers out of reach, and it is only so when a
  second reading says the same.
- **A keeping device that cannot read the roots tells the standby
  nothing.** After a minute without a sure reading it answers the
  question whether it keeps the bucket with "ask again", and the
  device that stands by counts that as no answer. So a keeping device
  that is cut off from the storage servers, and not from the standby,
  loses the bucket to it. The design had the standby take only when no
  answer came at all.
- **A bucket that was given up and that nobody took** is taken back by
  the device that gave it up, a minute and a half later. A claim whose
  device went away with it would otherwise leave the bucket with
  nobody.
- **Two questions between a member's devices are new**, who keeps a
  bucket and at which number, and that a bucket be given its number.
  They have version 2, and every question and answer of version 1 is
  byte for byte what it was. A device from before does not know them,
  and `s3 standby` says that it has to be updated.
- **A device that was told its keeping device at start**
  (`--s3-attach BUCKET=DEVICE`) asks that device and no other, as
  before. A seat with devices that stand by is the exception: the
  bucket is on the device that made the seat or on one of those.
- **What stands has a bound**, a quarter of the tail's hard limit,
  8 KiB: about a hundred buckets with an issuer each. Past it a bucket
  is given no number, shared with no further device and lent to no
  further issuer, and the device is told why. A device that takes a
  bucket has half as much again for what comes with it, so that it can
  take every bucket of a device that was at its bound.
- **The time counts from the first question that got no answer.** A
  device whose time is up is asked once more, with two seconds for its
  answer, and a look that comes round a moment early takes the bucket.
  A device that gave no answer is asked once in a look, whatever the
  number of its buckets, so they are taken together.
- **An attached device that is told the bucket went looks at once.**
  It waits twenty seconds only for a device that gives no answer, and
  not at all for one that left a request of its tool without an
  answer: it moves at its next look, which comes every ten seconds. A
  device that let go of a bucket answers for it as for one that is not
  there; the attached device tells its tool `503` for that, and passes
  the refusal on only once it looked and found the bucket with no
  other device.
- **A request that waits for a device the bucket left is released.**
  When an attached device moves, or takes the bucket itself, what its
  tools were still waiting for from the old device is answered `503`
  at once, and asked again of the new one. A device that is gone would
  have kept a request for as long as a question may take.
- **The status says when a device goes by its own root alone.** A
  device that has not read the roots since its start, or could not for
  a minute, says that it kept the bucket at its number and that
  another may have taken it, not that it keeps it.
- **`--after` is between ten seconds and a day.**
- **An issuer that was ended on a device is not lent again there**,
  whatever the root of another device says, and a seat that was lent
  as a text is not carried: it is the one device's that made it.
- **The page shows nothing of this.**

### What the trial showed

- **The keeping device killed in the middle of writes.** A tool wrote
  objects of 20 to 280 kB through the attached device, one after the
  other. The device that kept the bucket was killed with no warning,
  the other, which stood by with a wait of twenty seconds, took the
  bucket, and the killed device was started again and told to stand by
  in its turn. 45 rounds in eight runs, on the builds as they were
  mended, twelve of them in one run. In the last 25 the killed device
  kept two buckets, and both were taken in one look. After every
  round, every key the tool had been told OK for since the run began
  was read from the device that took the bucket, with the bytes it was
  stored with:
  18,200 keys over the eight runs, and none was missing or differed.
  On the build as it is (three rounds) both buckets were taken 22 to
  32 seconds after the kill: the device asks every ten seconds, the
  twenty seconds count from the first question that got no answer,
  and the claim and the reading took under half a second. The attached
  device moved at its next look, 3 to 9 seconds later, and the tool
  was told OK again 33 to 41 seconds after the kill, with three
  answers of `503` between. The killed device, started again, read the
  roots, gave the buckets up and was attached to the other within
  eleven seconds.
- **Switches in turns, with no command between them** (four rounds,
  on the build as it is). The first device kept two buckets and the
  second stood by with twenty seconds, which was the only standing by
  a person asked for. Each round killed the device that kept the
  buckets while the tool wrote through the third; the other took both,
  and the killed device was started again and nothing else was done.
  It let the buckets go and stood by for both, ten seconds after its
  start each time, with the twenty seconds of the device that had
  taken them. In the next round it was the one that took them, 22 to
  32 seconds after the kill, and the tool was told OK again 26 to 42
  seconds after the kill. Every key told OK since the run began was
  read after every round: 929 keys, and none was missing or differed.
- **Cut off from the device that stands by, and not from the storage
  servers** (two rounds; a tool writes to the keeping device itself).
  The device that stood by heard nothing and took the bucket after 24
  and 34 seconds. The keeping device went on telling its tool OK until
  then, for 731 and 1,102 keys, and gave the bucket up within a tenth
  of a second of that: the reading after its next change found the
  other device. Every one of those keys was read from the device that
  took the bucket. From then on the first device answered a change and
  a read `503`. With the cut mended it was attached to the other
  within four seconds, and its tool was told OK again through it.
- **Cut off from the storage servers and the hub, and not from the
  other devices** (two rounds, run twice; a tool writes through the
  third device). The keeping device told nobody OK: one key and none
  in the fifteen seconds after the cut, a change of its own tool
  `503`, a read `503` forty seconds in. After a minute it told the
  device that stood by nothing either, and that one kept the bucket 83
  to 96 seconds after the cut. Mended, the first device gave the
  bucket up and was attached to the other six seconds later. No key
  told OK was missing.
- **Two devices that take at the same moment** (eight rounds, four of
  them with the keeping device killed first; a tool writes through a
  third device). After every round one device kept the bucket and no
  other said that it did, and every key told OK was read from it,
  2,570 in all. One of the two took the bucket within a quarter of a
  second and the other was told that it gave way. In one round both
  gave way, and a device that stood by took the bucket by itself 33
  seconds later. Three of the rounds were no race: one of the two
  kept the bucket already (the seventh finding below).
- **A pod on a seat follows.** The chart's release on the test
  cluster, with `identity.issuer.standbys` set to the second device,
  which stood by with twenty seconds. The pod's agent said that it
  follows a bucket to one device. The keeping device was killed, four
  times in three runs after the last changes to the times: the other
  kept the bucket 25 to 30 seconds later, with its lending to the
  issuer, and restic in the pod read its repository again 27, 40, 69
  and 77 seconds after the kill, with no person and no restart. The
  pod asked the device nothing at the moment of a kill, so it found
  out at its next question to it, which comes once a minute, and
  waited twenty seconds for an answer: the times are that question's,
  and so were the 57 to 93 seconds of the builds before. The trial
  asked the pod's agent for its status all the while, and ended each
  call of restic after 25 seconds, before the agent counts a request
  as left without an answer: neither made it find out sooner. A backup
  was stored through the device that had taken the bucket each time.
  A new pod, started while the first device was away, asked the
  issuer, attached by itself to the second device and made its first
  backup 17 seconds after the restart. `s3 take` on the first device
  while the second kept the bucket, twice: the pod followed 34 and 68
  seconds later.
- **Switches in turns, with a pod and with no command between them**
  (the build as it is). The first device was killed and the second
  took the bucket; the first, started again, was attached to the
  second ten seconds after its start and stood by for the bucket by
  itself, with the second's twenty seconds, and the pod stayed where
  the bucket was. Then the second was killed: the first took the
  bucket back by itself 30 seconds later, the pod followed it there
  and stored a backup through it, and the second, started again, stood
  by in its turn. A file stored through the second device was read
  back through the first with the bytes it had, and `restic check
  --read-data` found no error in 25 snapshots, seven of them made
  through the second device.
- **Cut off from each other, with a device that stands by by itself**
  (one round, the build as it is; a tool writes through the third
  device). The device that stood by heard nothing and took both
  buckets after 20 seconds of silence. The first read that in the
  roots, let the buckets go, five and 25 seconds later, and stood by
  for each by itself. It could not reach the device that had taken
  them and had no answer of it: its status said that it waits for a
  first answer, its log said so once for each bucket, and for the
  hundred seconds the cut went on, five times its wait, the buckets
  stayed where they were, at the numbers they had. The tool wrote
  through the device that had taken them all the while: 2,029 keys
  told OK, and every one was read. Mended, the first device had its
  answer nine seconds later and stood by as any other.
- **A device that stands by is detached** (the build as it is). After
  `s3 detach` on the second device it stood by for that bucket no
  longer, and for its other bucket as before. Its log said so in a
  line that names no bucket, and `s3 standby --off` there answered
  that it stands by for no bucket of that name. Attached again and
  told to stand by, it was what it had been.
- **Storage servers that take no share** (not planned). The trial's
  machine ran out of room, the three storage servers refused every
  share, and the machine was busy with other work. The keeping device
  told its tools `503` for every change that needed a fold, and left
  the device that stood by without an answer for 42 seconds: that one
  took the bucket, since roots were still written, and the first let
  it go and stood by for it by itself. No key was read back after it.
- **The logs.** The logs of the four devices over the trial's hours,
  and the log of the pod's agent, name no bucket and no key of an
  object.

### What the trial found, and what was changed

1. **A device that took a bucket still said that it stood by for it**,
   in its status and in its root. It stands by for a bucket it keeps
   no longer.
2. **An attached device that looked before the bucket was taken
   waited five minutes.** It found the bucket where it was, looked
   again five minutes later, and its tool was refused all that time.
   It looks again every ten seconds for a minute and a half, and every
   twenty for ten minutes, where another device can have the bucket.
3. **After a question that got no answer, an attached device asked
   again a minute later**, unless a program's request had failed. It
   asks at every look from then on.
4. **A keeping device cut off from the storage servers went on
   telling the device that stood by that it kept the bucket.** Nothing
   was taken and nothing was answered. It says nothing after a minute
   without a reading ("Where it differs").
5. **A tool was answered `403` in the middle of a switch**, for up to
   ten seconds: the device that had let go of the bucket answers for
   it as for one that is not there, and the attached device passed
   that on until its next look. To a tool that is a refusal for good.
   The attached device answers `503` and looks at once.
6. **A request that waited for a killed device kept its tool waiting
   for about a minute** after the bucket was with another device. It
   is released when the attached device moves.
7. **`s3 status` said "this device keeps it" of a bucket another
   device had taken**, in the moments after a restart and for as long
   as the device was cut off. It says that the device kept the bucket
   and goes by its own root alone.
8. **About one change in a thousand was answered `503` for no
   reason.** The keeping device's reading ended just as a fold had a
   root of the same device confirmed, so the reading looked older
   than what the device had confirmed, and the log warned of storage
   servers out of reach. Such a reading is made once more. A storage
   server stores a root before it answers for it, so nothing was
   unsafe in it.
9. **The log said that a bucket "was deleted"** when it had gone to
   another device. It says what happened.
10. **Nothing bounded what stands in a root.** This came from reading
    the code again, and no trial reached it. It has a bound ("Where it
    differs").
11. **A device that stood by asked a lost device once for every bucket
    it kept**, one question after the other, each with its ten
    seconds. A device that gave no answer is asked once in a look, and
    its buckets are taken together.
12. **The silence was counted from the end of the first question that
    got no answer**, ten seconds after it was asked. It is counted
    from the moment that question was asked.
13. **A look that came round a few thousandths of a second early found
    the time not up**, and the bucket waited for the next look, ten
    seconds later. A device whose time was up was asked once more all
    the same, with the full ten seconds for its answer. A look takes
    the bucket when the time is up within a moment, and that last
    question has two seconds. With a wait of twenty seconds most
    rounds had taken the buckets after thirty of silence; they take
    them after twenty to twenty-two.
14. **An attached device waited twice.** The tool of the trial writes
    through the third device, which is attached and does not stand by.
    Its request to the killed device was left without an answer only
    when the connection was given up, about twenty seconds after the
    kill. Where the device's own question had come before that, it
    counted twenty seconds of its own from there, or looked again
    twenty seconds later. It moves at its next look whichever came
    first, its question or the request, asks a device that left a
    request without an answer with two seconds for the answer, and
    looks every ten seconds where it had looked every twenty.
15. **A request that waited was not released when the device took the
    bucket itself.** A device that stands by is attached too, and its
    own tools waited for the device it took the bucket from. This came
    from reading the code, and no trial showed it. Such a request is
    released then as well.

16. **A device that gave a bucket up did not stand by for it.** After
    a switch the bucket had one device, until a person ran `s3 standby`
    on the device that came back, and a second loss found nobody to
    take it. The pages said so, and it was left as it was at first. A
    device that lets a bucket go stands by for it by itself ("Where it
    differs").
17. **Two devices that could not reach each other took the bucket from
    one another in turns.** This came from the test written for the
    sixteenth, and no trial showed it: with the two cut off from each
    other and not from the storage servers, the device that came to
    stand by took the bucket back as soon as its wait was over, then
    the other did, and the bucket went from number 2 to number 8 in a
    second of the test's short waits. A device that stands by since
    its bucket was taken takes it back only from a device that has
    answered it.

18. **A line of the log counted the buckets beside the committer.**
    The race detector found it in the test for the seventeenth, run
    150 at once. The line that says how many buckets were read at a
    start counted them after the lock was let go, and since this step
    a device that was away lets a bucket go in that moment. They are
    counted under the lock.

With findings 6 and 11 to 15 the tool was told OK again 33 to 41
seconds after a kill, where it had been 67 to 71 in the first run.

### What was left as it is

- **A tool waits half a minute to forty seconds when the keeping
  device is lost**, with a wait of twenty seconds: up to ten seconds
  until the first question that gets no answer, the wait, and the
  attached device's next look. With the two minutes that are the
  default that is about two minutes and a quarter, which was not
  tried. Its requests are answered `503` meanwhile, and a request that
  was on its way to the lost device is left without an answer for the
  twenty to thirty seconds a connection is held.
- **A device that asks nothing finds out late.** An attached device
  and a pod ask the device that keeps the bucket once a minute while
  no tool asks, so an idle one follows about a minute and a half
  after the device was lost.
- **A change that was answered `503` during a switch may have been
  made.** The tool asks again, and a key stored twice is one key.
- **A device that comes back does not take its bucket back.** `s3
  take` there does.
- **A device that stands by since its bucket was taken waits for a
  first answer.** Where the device that took the bucket is lost before
  it has answered the first one once, the first does not take the
  bucket back by itself: `s3 status` there says that it waits, and `s3
  take` takes the bucket. That is the price of the seventeenth
  finding. An agent that is started again does not know that it
  waited, and counts the silence from its start.
- **The wait is the last one a person gave.** A device that lets a
  bucket go takes the wait of the device that took it, and hands its
  own on when it takes the bucket in its turn. Where a bucket was
  taken by hand by a device that never stood by, the device it was
  taken from stands by with two minutes.
- **A device a bucket was taken from by hand** lets it go at its next
  reading of the roots, 25 seconds later in the trial, and stands by
  from then on, also where the person meant to take the device out of
  use: `s3 standby --off` there says so.
- **A lending that was ended while the keeping device could not write
  its root** is in the root a device that takes the bucket reads.
  `seats end` says so when it happens, and `seats revoke` ends such an
  issuer for good.
- **A bucket's earlier states stay with the device that kept it**, as
  those of a deleted bucket do.
- **A keeping device whose S3 interface is off counts as silent.**
- **A pod knows the devices that stand by from the answer that gave it
  its seat.** A device that is named to the issuer later is known to a
  pod with its next seat.

### What was not tried

- Windows and macOS. Every device of the trial ran on Linux, and all
  on one machine: no device was far from another or behind a slow
  link.
- The default wait of two minutes. Every device stood by with twenty
  seconds.
- The cut from the storage servers and the two devices that take
  together, on the build as it is. They ran before the last changes
  to the times (findings 11 to 15); the kill rounds, the cut between
  the two devices and the cluster ran after them.
- A device that took a bucket and was lost before it had answered the
  device it took it from, and a pod while two devices cannot reach
  each other. A test has the first.
- More than three devices that can keep one bucket, and a root at the
  bound of what stands, which only a test fills.
- A bucket of more than 3 GB or 21,000 keys.
- A hub of another implementation.
- Released binaries: those were the exits ("The exits").

## Step 5 as built

Built on 31 December 2026 and tried that day, with a build, on a test
network: a hub, three storage devices under 2-of-3 and five devices of
one member, all on one machine. Four of the devices ran the build and
one the released 3.0.96; for the last parts two ran 3.0.96, and devices
were put from one to the other. The update of the devices, the device
of the release before that stands by and eight of the rounds were run
once more at the end, on the code as it is. It is not released yet.

### What it is

- **The circle.** `most`, `ahead`, `notBelow`, `keeper` and `standers`
  take the circle, and nothing reads a `kps`, a `clm` or a `sby` of
  another device past them. On the device that keeps the bucket it is
  its own lists (`goesBy`); on a device that is attached or stands by
  it is what the roots give from the device it is attached to
  (`seen.circle`).
- **The taker that is named.** A taking looks before it writes its
  claim and again once the claim is confirmed (`ErrNotNamed`), and a
  device that neither keeps the bucket nor is attached to it takes none
  (`ErrNotAttached`).
- **The device that waits.** One flag on a `lnd`. Sharing is `arrive`.
  Taking back is `stillCounted`, the file `s3-unsharing.json` and
  `settle`, which runs at every look of the device.
- **The mark.** One more flag: on a `lnd` that names nobody, beside
  every `kps`, and on a `clm`. `checked` puts the rule in force, and
  `place` begins again where the device's own root does not say so.
- **`sby` with the device**, and `lnd` beside a `kps` that was given
  up.
- **What a person sees.** `s3 status` names the devices that wait
  still, and says where every device counts for a bucket still. The
  keeping device's log says once an hour, by the device's short name,
  that a device the bucket is not shared with claims it, and says with
  a count when the rule comes into force. Neither names a bucket.

### Where it differs from the design

- **The rule is in force where a root says so** ("Where the rule is in
  force"). The design as first written held every device that has this
  step to the circle from its start, whatever the other devices ran
  (finding 2).
- **A device that stands by on an earlier release is not waited for**
  when a bucket is taken back from it. The design had it wait for as
  long as its root said that it stood by, since such a device goes on
  with a taking whatever a root says of it. With the mark it takes
  nothing, so what it claims holds nothing up.
- **A device that is attached again by hand looks anew** (finding 1).
- **A device that stands by and is not named reads the roots again
  after three looks**, not after thirty: the device that keeps the
  bucket may be back, and share the bucket with it.

### What the trial showed

The seconds are from the devices' logs.

- **The switches of step 3 pass as they did.** The device that stood
  by took the bucket 25 seconds after the keeping device was killed,
  with a wait of fifteen, and the attached device moved in the same
  second; the killed device, started again, gave the bucket up 10
  seconds after its start, attached and stood by; `s3 take` took the
  bucket back; a device that was off through a switch found the bucket
  at its first look.
- **Taking back and sharing while two devices take.** In each round a
  tool stored through two devices while the keeping device took the
  bucket back from one device, that device and a third ran `s3 take`,
  and the device that then kept the bucket shared it again while two
  took it. With the taking back begun first: 43 rounds, 20 of them with
  the mark, and the device the bucket was taken back from was refused
  the bucket in all but one. In that one, an early round, its claim had
  been written first and it took the bucket. With the takes begun first:
  40 rounds, 20 of them with the mark: that device took the bucket in 35
  and gave way to the other's claim in 5. After every round one device
  kept the bucket, and every key a tool had been told OK for since the
  trial began was read from it with the bytes it was stored with: 651
  keys at the end, none missing and none that differed. The bucket went
  from device to device 262 times in these rounds.
- **Sharing waits for the storage servers.** `s3 share` of a bucket
  with a number was answered in 32 to 55 ms on this one machine. With
  two of the three storage servers killed it was refused after 20
  seconds, and the bucket was shared as it was.
- **An attached device that was off through a switch** whose device
  then stood by for the bucket no longer stayed where it was, and its
  tool was refused with `403`. Attached again by hand it stored, and
  followed the next switch at its next look.
- **A device that goes to the build.** A device that kept a bucket at
  number 150 kept it again as it started on the build, and the rule
  was in force 10 seconds after its start. The same, in the same time,
  for two devices that kept a bucket on 3.0.96 and were started on the
  build.
- **A device of the release before that stands by** for a bucket whose
  keeping device ran the build claimed the bucket when that device was
  killed, once in one run and twice in the other, said each time that
  it did not read the root, and gave the claim up. The device of the
  build that stood by, with a wait of 45 seconds, kept the bucket 114
  and 118 seconds after the kill: its own wait and a minute more, as
  the second of the two that stood by in the order of their keys. The
  rule was in force at once. The earlier device followed 1 and 3
  seconds later, and the attached one at its next look, 10 seconds
  later. `s3 take` on the earlier device wrote a claim at the number
  after the keeping device's, was refused the same way and gave the
  claim up: the keeping device stayed at its number through it and for
  a minute after, and stored.
- **A bucket that a device of the release before keeps.** A device of
  the build took it with `s3 take`: its root said the mark, and the
  rule was in force 8 seconds later. The earlier device let the bucket
  go 27 seconds after the take and attached to it. An attached device
  of the build that was off meanwhile followed from the earlier device
  to the new one 10 seconds after its start. `s3 take` on the earlier
  device, and on a second earlier device that the bucket had been taken
  back from, took nothing: neither made a bucket.
- **Beside a keeping device of the release before**, with a device of
  that release and one of the build attached, and the bucket taken back
  from the first on the keeping device. The keeping device was killed
  twice. Once only the earlier device stood by: it kept the bucket 28
  seconds later, as a device of that release does, and the device of
  the build followed it a second later and stored through it. Once
  both stood by: the device of the build kept the bucket after 30
  seconds and the rule was in force 8 seconds later; the earlier device
  wrote no claim, and was refused as one the bucket is not shared with.
  Each time one device kept the bucket, and still one half a minute
  later.
- **A keeping device put back to 3.0.96** kept its bucket as it
  started, and the attached device of the build stored through it. Put
  to the build again, the rule was in force 10 seconds after its start.
- **The logs** of the five devices named no bucket and no key, after
  every part.

### What the trial found, and what was changed

1. **A device attached again by hand followed the next switch only
   after five minutes.** What it had noted of the device it was
   attached to before, that the roots were not to be read again for a
   while, stood for the new attachment. It is forgotten when a person
   attaches the device again, detaches it or has it stand by. A test
   has it.
2. **Beside a device of the release before, the first build let two
   devices take one bucket.** `s3 take` on a device of 3.0.96 that the
   bucket was shared with no longer gave that device a bucket of its
   own at the next number, while the keeping device, which did not
   count it, went on: two buckets of one name, and a device of that
   release that the bucket was shared with would have gone by the
   later number. And two attached devices did not follow a bucket that
   a device of 3.0.96 had let go, since that device's root does not say
   where the bucket went. The design had held that an earlier device
   which counts more than it has to is as safe as today. The mark is
   what was changed ("Where the rule is in force"), and both parts were
   run again on it.

### What was left as it is

- **A device of an earlier release that stands by for a bucket takes
  nothing once the keeping device has this step**, until it has updated
  itself. Where it is the only device that stands by, nothing takes the
  bucket when the keeping device is lost. Where another stands by
  behind it, in the order of their keys, that one still waits its
  minute more: the order counts every device that stands by. A device
  updates itself within an hour of a release.
- **An attached device that was off through a switch**, and whose
  device stands by no longer, is attached again by hand.
- **A tool's first request through an attached device after the
  keeping device was restarted is answered `503`**, until the attached
  device has found the connection gone, as before this step.
- **A device that is lost with its claim** keeps a device that the
  bucket was taken back from waiting, until it is revoked.

### What was not tried

- Windows and macOS. Every device of the trial ran on Linux, and all
  on one machine.
- A device the bucket is not shared with that says, with the mark and
  as a device of the build writes it, that it keeps the bucket and
  claims it. No agent writes such a root; a test has it. It was seen on
  the first build, by the device of 3.0.96 of finding 2: the keeping
  device stayed at its number, the device that stood by and the
  attached one stored through it, and its log named the other device.
- Two devices of different releases that both claim a bucket of an
  earlier keeping device. Once the earlier one took it and once the one
  of the build, and the other wrote no claim either time.
- A keeping device put back to an earlier release while another device
  takes its bucket.
- A cluster. A pod on a seat reads no root, and this step changes
  nothing a seat does.
- More than five devices of one member, and a root at the bound of what
  stands, which only a test fills.
- Released binaries: that is this step's exit, after its release.

## The exits

Run on 30 December 2026 with the released binaries of 3.0.96, each
archive held to the hash the signed index gives, and the index to the
release key in the source. Two test networks were made new for it, each
with a hub and storage devices under 2-of-3: one on a server (Debian
13, amd64) for step 1, and one in a virtual machine (Ubuntu 26.04,
arm64) for steps 2 and 3, beside the test cluster of step 2 (k3s 1.37,
one node, Velero 1.19.0, restic 0.20.0). The files of `agent/deploy`
were those of the release's tag.

The cluster pulled the released image, whose binary is byte for byte
the one of the arm64 archive, and the issuer's pods that `issuer.yaml`
makes ran it as pulled. Every other pod with the program in it, the
chart's issuer among them, ran an image made by the release's own
Dockerfile from that binary, with one certificate more in its
certificate file: the test network serves its manifest under an
authority of its own, which the released image does not know.

**Step 1**, on the server. A hub, three storage devices and the device
that keeps the bucket ran 3.0.96. A fourth storage device and a second
device of the member ran the release before, 3.0.95. Agents started as
`redundanet pod --seat-from` stood in the place of pods, with an issuer
started with `--local`.

- **An issuer is appointed**, for seats of one hour. Its text was
  written once, to a file for its owner alone, in one line. The book
  had version 3 and no text in it, `seats` listed the issuer by its
  key, and `seats show` read the file. No hub of that network has a
  status address the command reads: it said so and went on.
- **A program stores and reads through a seat that ends.** Two agents
  with no identity asked the issuer and had their seats at once. A 3 MB
  object was stored in 0.24 s and read back identical in under 0.1 s,
  the second device read what the first had stored, and the keeping
  device's status counted the changes under the issuer's lending.
- **Signed again at half of its life**, twice: thirty minutes after the
  seat was made and thirty minutes after that, each to the second. A
  read every second through that device was answered `200` all the
  while.
- **The seat is refused after its end.** A device that was started
  again without its issuer said in its status that it asks for no other
  seat. Its reads were answered `200` until the second its seat ended
  and `503` from that second on. The hub closed its channel three
  seconds later and the storage devices and the keeping device five
  seconds later, each naming the seat as ended.
- **An issuer is ended, then revoked.** A seat of a second issuer
  stored 1.5 MB and read it back. After `seats end` it was answered
  `403` for a read and for a change, in under 20 ms, and the seat of
  the first issuer stored on. `seats revoke` came a moment later: the
  hub, the keeping device and the storage devices closed the seat's
  connections within 20 ms of each other and named its issuer as
  revoked. That was one revocation, and all four storage devices took
  it, the one on 3.0.95 too. The issuer left the list.
- **One record ends every seat made before a moment.** `seats revoke
  --made-before now` reached the hub and three of the four storage
  devices: the fourth ran 3.0.95, which does not know the record, as
  the command says. The seat in use was answered `503` a second later,
  the book went back to version 1, and a device on a seat of an issuer
  appointed afterwards stored, and read what a seat had stored before
  the record.
- **A storage device of the release before refuses the seat.** The one
  on 3.0.95 refused the certificate as one it does not read, the
  devices on seats left it alone, and what they stored went to the
  three others.
- **A device of the member on the release before does not read what a
  seat stored on the storage servers.** Its restore of the bucket's
  state ended "complete with exceptions": four files of five, and one
  exception for the 3 MB object a seat had stored. Two objects of six
  bytes that seats had stored were restored there. An object of up to
  256 bytes is kept in its folder's listing, which the keeping device
  writes, so a device from before reads it. The keeping device restored
  all five, identical.
- **The logs.** Of the 5,576 lines in the logs of the exit's programs,
  none has the text of an issuer or of a seat and none names the
  bucket.

**Step 2**, on the cluster, with the device that keeps the buckets
outside it. The volumes were small, a few files each.

- **A pod asks and is given a seat.** The cluster put the agent first
  in a labelled pod, with the issuer's key from the ConfigMap and a
  token of the pod's own in the agent's container alone. The pod had
  its seat a second after its first question and was ready seven
  seconds after it was made, and restic stored a snapshot through it.
- **Ten pods at once** were each given a seat, ten different devices,
  four by one copy of the issuer and six by the other. All ten were
  ready three seconds after they were made, and each listed the bucket
  through its own agent.
- **What is refused.** Asked from the node: a question without a
  token; a token made for the cluster's own server; the token of a pod
  without the label; of a pod of another namespace; of a pod that was
  gone; of a pod that was gone with another of its name in its place;
  and a second key shown with a token whose pod had asked that copy.
  Each was refused with its reason. A labelled pod's own first key was
  given a seat, and the copy that pod had not asked gave a second key
  one, as "Limits" says. No token was in a log of the issuer.
- **Who reaches the port.** A labelled pod of the namespace did. A pod
  of the namespace without the label did not, and neither did a
  labelled pod of another namespace, by the issuer's name or by a
  copy's own address.
- **One copy killed.** Three pods made afterwards were given their
  seats by the other, and were ready within three seconds.
- **Both copies away for an hour.** The pods that had their seats went
  on, and one stored a snapshot at the end of the hour. A pod made
  meanwhile waited with its program not started. The cluster started
  its agent's container again three times in that hour, and it asked
  with the one key each time. It was ready seven seconds after the
  issuer was asked for again, given one seat by one copy.
- **Signed again at half of its life, in a pod.** A seat of one hour
  was signed again thirty minutes after it was made, to the second,
  for the same pod and the same key, with a token the cluster had made
  since. The agent was not started again, and the pod stored after it.
- **Without the ConfigMap.** In a namespace named for an issuer that
  had none, a labelled pod was refused with a reason that names the
  ConfigMap, and a pod without the label was made as ever. With the
  ConfigMap there the labelled pod was given the agent.
- **A namespace is backed up and brought back with one Secret in the
  cluster.** The chart with an issuer stored its first backup 21
  seconds after `helm install`. The pod that backs up mounted no
  Secret of the member's, and the backup held the namespace's objects
  and none of the issuer's. The namespace was deleted with its volume
  and brought back by the page's steps, with the issuer's Secret, the
  two settings and no phrase: the eight files of the volume were the
  same in content, the one that was looked at had its owner and its
  mode, and the new pod stored its first backup 45 seconds after the
  namespace was made again.
- **Velero with an issuer.** Velero's server was given the agent by
  the policy and a seat by the issuer, and called its location
  `Available`. A backup of a namespace with a volume completed in 12
  seconds: the pod Velero made for the volume asked and was given a
  seat. The namespace was deleted and restored, the files the same,
  and the pod Velero made for the restore was given its seat too.
- **The cluster is gone.** Velero was taken away with everything of
  its namespace, a new issuer was appointed on the keeping device and
  the old one ended. Velero listed its backup about a minute after it
  was installed again, and restored the namespace with the location
  read-only, the files the same: 110 seconds from the first command
  to the restored namespace.
- **A labelled pod in Velero's backup.** Velero took the program's two
  volumes and none of the four the policy adds. The namespace was
  deleted and restored: the ConfigMap and the namespace's label came
  back, the issuer's Secret did not, and the issuer's pods and the
  program's waited. 15 seconds after the Secret was made again the pod
  was ready, with one agent in it and its volume as recorded. The
  backup took nearly three minutes, on a machine busy with the other
  pods of the exit.
- **An issuer is changed for another.** In a namespace set up from the
  files, the Secret and the ConfigMap were made again from a new
  appointment and the issuer and the program were started again: the
  program's new pod asked the new key and was ready 33 seconds later.
  With the chart, `helm upgrade` with the same key left the issuer's
  pods as they were, and with the new key made them and the backup pod
  again: the new pod stored a backup 8 seconds later. The old issuer
  was ended after each, and the pod listed its snapshots.
- **An issuer is ended, then revoked, with its pods running.** After
  `seats end` on the keeping device, restic in a pod of that issuer
  was refused two seconds later. A pod made then was given a seat by
  the issuer, which still had its file, and was answered nothing: its
  bucket was not attached and its program did not start. `seats
  revoke` with the phrase took the four issuers that had been ended
  in the exit, four revocations of the 256. Within a twentieth of a
  second the keeping device, the three storage devices and the hub
  closed the connections of their seats and named the issuer as
  revoked, the hub for 16 devices, and a pod's agent left each peer
  that refused it alone for half a minute. The pods of the other
  issuers went on: two listed their snapshots, and Velero's location
  stayed `Available`.
- **The way of before, with the released binary.** A pool of two
  seats, the one that hands them over and a labelled pod in a
  namespace named for a pool: the pod was handed its seat, was ready
  eight seconds after it was made and stored, as before.

**Step 3**, on the same network: the device that keeps a bucket, two
more devices of the member that stand by for it and a fourth that is
attached, where a tool writes objects of 20 to 280 kB one after the
other. The devices stood by with twenty seconds unless a line says
otherwise.

- **The keeping device killed in the middle of writes.** Six rounds in
  one run, the first device and the second killed in turns with no
  warning, the other standing by. By the devices' own logs the bucket
  was taken 21 to 31 seconds after the kill, the claim and the reading
  taking under a tenth of a second of that, and the attached device
  moved within ten seconds more. The tool was told OK again 26 to 42
  seconds after the kill, with two or three answers of `503` between.
  After every round every key the tool had been told OK for since the
  run began was read from the device that had taken the bucket, with
  the bytes it was stored with: 3,402 keys, and none was missing or
  differed. The killed device, started again, was attached to the
  other within eleven seconds.
- **Cut off from the device that stands by, and not from the storage
  servers** (two rounds; a tool writes to the keeping device itself).
  The device that stood by heard nothing and took the bucket after 24
  and 40 seconds. The keeping device went on telling its tool OK until
  then, for 1,055 and 1,301 keys, and gave the bucket up 7 and 24 ms
  after the other's claim. Every one of those keys was read from the
  device that took the bucket, 3,291 keys in the two rounds. From then
  on the first device answered a change and a read `503`. In the
  second round it stood by for the bucket by itself while the cut went
  on: when its twenty seconds had passed it said that it waits for a
  first answer of the device that took the bucket, and took nothing.
  With the cut mended it was attached to the other within eight
  seconds, and its tool was told OK again through it.
- **Cut off from the storage servers and the hub, and not from the
  other devices** (one round; a tool writes through the fourth
  device). The keeping device told nobody OK: no key in the fifteen
  seconds after the cut, a change of its own tool `503`, a read `503`
  forty seconds in. The device that stood by kept the bucket 78
  seconds after the cut, and the tool was told OK through it. Mended,
  the first device gave the bucket up and was attached to the other
  two seconds later. No key told OK was missing, of 3,341.
- **Two devices that take at the same moment** (four rounds, two of
  them with the keeping device killed first; a tool writes through the
  fourth device). After every round one device kept the bucket and no
  other said that it did, and every key told OK was read from it,
  9,847 in all. In two rounds one of the two had the bucket within a
  twentieth of a second of its claim, and the other gave way. In the
  other two both gave way, each to the other's claim, within a
  hundredth of a second. Where the keeping device was there, it kept
  the bucket and the tool wrote on. Where it had been killed, a device
  that stood by took the bucket by itself 122 seconds after the kill:
  the device it stood by for had taken the bucket by a command and had
  no wait to pass on, so it stood by with the two minutes a device
  waits unless it is told otherwise.
- **A pod on a seat follows.** The chart's release, with
  `identity.issuer.standbys` set to the second device. The first
  device was killed: the second kept the bucket 21 seconds later by
  its own log, with its lending to the issuer, the pod's agent was
  attached to it 29 seconds after the kill, and restic in the pod read
  its repository again a second after that, with no person and no
  restart. A backup was stored through the second device. A new pod,
  started while the first device was away, asked the issuer, attached
  by itself to the second device and made its first backup 17 seconds
  after the restart. `s3 take` on the first device while the second
  kept the bucket: the pod followed 33 seconds later.
- **A pod that ran before the second device was named did not
  follow, until it was started again.** `helm upgrade` with the
  setting made the issuer's pods again and not the pod that backs up,
  which had its seat from before. With the first device killed it went
  on asking that one, and restic read nothing for seventeen minutes,
  until the pod was started again: then it asked the issuer, was told
  of the second device and attached to it. A device learns of the
  devices that stand by with a seat, so a pod that runs already learns
  of one named since at its next signing or its next start.
  The pod on a seat of one hour showed the first: the second device
  was named to its issuer while it ran, and from its next signing,
  five minutes later, its status said that it follows a bucket to one
  device, with no restart. `docs/kubernetes.md` and `docs/s3.md` say
  so now.
- **Switches in turns, with a pod and with no command between them.**
  The first device, started again, was attached to the second eleven
  seconds after its start and stood by for the bucket by itself, with
  the second's twenty seconds, and the pod stayed where the bucket
  was. Then the second was killed: the first took the bucket back by
  itself 30 seconds later, the pod's agent was attached to it 66
  seconds after the kill, and a backup was stored through it. The
  second, started again, stood by in its turn. A file stored through
  the second device was read back through the first with the bytes it
  had, and `restic check --read-data` found no error in the
  repository.
- **Two buckets in turns, with no command between the rounds** (three
  rounds; a tool writes to the first bucket through the fourth
  device). One device kept two buckets and the other stood by for
  both, for the first with two minutes and for the second with twenty
  seconds. The keeping device was killed in each round, the first, the
  second and the first again. By the devices' logs the other took the
  second bucket 23 to 30 seconds after the kill and the first 125 to
  130 seconds after it, and the tool was told OK again 129 to 148
  seconds after the kill. The killed device, started again, was
  attached to both within eleven seconds and stood by for both by
  itself, each with the wait the other had stood by with. Every key
  told OK was read after each round, 1,130 in all, and none was
  missing or differed.
- **The logs.** Of the 2,680 lines the four devices wrote from their
  start to the end of the rounds, none names a bucket. A whole key is
  in a device's snapshot of its own status and in the lines where it
  says which device it is, and in no other. The two lines at the
  level of an error are the setup's: a device started before it was
  given a free port for its S3 interface.

Not in these exits. Windows and macOS: every device ran Linux. A
cluster of several nodes, or one on amd64. A seat of a day signed
again: the seats that were signed again were of one hour. The
question `seats appoint` puts to a hub about the storage devices'
versions, since neither network's hub has a status address the
command reads, and an appointment that ran out its days. A hub of
another implementation. Of what was tried with a build, three things
did not run again: a device that stands by and is detached, storage
servers that take no share, and the device that keeps the bucket in
Velero's own pod. What the trials with a build left out is left out
here too, but for the two minutes a device waits unless it is told
otherwise, which four rounds here ran.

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
   release before refuses the seat and a laptop of the release before
   does not read what the seat stored. Built and tried: "Step 1 as
   built".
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
   seat follows the switch without a person. Built and tried: "Step 3
   as built".
4. **The release, and the exits** of the three with the released
   binaries, on the test network and the test cluster. Their record is a
   change of this document and of `docs/`. Released in 3.0.96 on 30
   December 2026 and run that day: "The exits".
5. **Whose word about a bucket counts.** The circle on the device that
   keeps a bucket and on a device attached to it, the taker that is
   named, the device that waits while a bucket is shared or taken back,
   `sby` with the device, and the mark that says where the rule is in
   force ("Whose word about a bucket counts"). A
   release of its own, after the three. *To try with a build on a test network:* a device the
   bucket is not shared with says that it keeps the bucket and claims
   it, and the keeping device, the one that stands by and an attached
   one go on as they were; the switches of step 3 pass as they did; a
   bucket is shared with a device and taken back from it while that
   device and another take it, many times, and every object a tool was
   told OK for is read back from the one device that has the bucket; an attached device that slept
   through a switch finds the bucket; the same beside a device of the
   release before. Built on 31 December 2026 and tried so ("Step 5 as
   built"); not released yet.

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
