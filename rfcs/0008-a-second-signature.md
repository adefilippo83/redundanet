# RFC 0008: A second signature

Every signature in RedundaNet is Ed25519, which a large quantum computer
would forge. A signer gains a second key of another kind, ML-DSA, and what
it signs counts only with both signatures.

- Status: Draft. Nothing is built. Steps 1 and 2 (the release index, the manifest) are designed here; steps 3 to 5 (members and devices, connections, what is stored) are outlined, and each is designed in this document before it is built
- Version: 1
- Date: 2026-12-31, held against main at the released agent 3.0.100
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RedundaNet uses two kinds of cryptography. What keeps a backup secret is
symmetric: AES-256, keys made by hashing from the recovery phrase. What
says who may do something is a signature, and every signature is Ed25519.

A quantum computer large enough to matter does not exist. If one is built,
it breaks the second kind and not the first. It finds an Ed25519 private
key from the public key, and public keys are public: the release key is in
the source, the operators' and the members' keys are in the manifest. It
does not open a backup, read a connection that was recorded today, or find
a recovery phrase.

So nothing here is urgent, and nothing stored today is at risk. What is at
stake is the day after: on that day a forged signature is as good as a
real one, and the keys that would be forged are built into every binary
and written into every member's place in the network. Changing them takes
releases, and for members it takes people. The cheap part is worth doing
long before it is needed.

This RFC is the plan for that. Its rule is small:

- **A signer is a pair of keys.** The Ed25519 key it has, and an ML-DSA
  key (FIPS 204), which is what the standards bodies chose against such a
  computer and what the standard library of Go 1.27, which builds the
  agent, has.
- **Both sign the same record.** No signed record changes its encoding.
- **A signature counts only with both**, wherever the one who checks
  already trusts a second key for that signer. Ed25519 holds if ML-DSA
  turns out to be flawed, which a new algorithm can be. ML-DSA holds if
  the computer is built. Whoever forges has to break both.
- **One secret makes both keys.** The second key is derived from the
  secret a signer already keeps: the release key file, the operator key
  file, the recovery phrase, a device's key. Nobody has a new file to
  keep, to back up or to lose.

It is built in five steps, from the signature most worth forging to the
ones that are most work: the release index, the manifest, members and
their devices, connections, and the records that are stored. The first two
are designed here in full. They are small, they touch no member, and a
build from before goes on as it does. The other three are outlined: each
needs a design of its own, written into this document before it is built.

A network, a fork or a build that names no second key is unchanged, down
to the bytes of every file.

## Where the program stands today

Read from the source of 3.0.100 and, where it says so under "What was
measured", tried.

| What | With what | Against a quantum computer |
| --- | --- | --- |
| A backup's objects on other members' servers | AES-256-GCM, one key for each object, made with BLAKE3 from a secret that comes from the phrase | Holds |
| A device's index (its root) | AES-256-GCM under a key from the same secret | Holds |
| The identity file, when it has a passphrase | Argon2id and XChaCha20-Poly1305 | Holds |
| A connection, what it carries | TLS 1.3 over QUIC; the key exchange is X25519 together with ML-KEM-768, which Go offers by default and the agent does not switch off | Holds, also for a connection recorded today |
| A pairing | X25519 and the 160-bit secret of the code, mixed into one key; AES-256-GCM | Holds unless the code itself was recorded: without it the exchange gives nothing |
| The S3 interface and the local API | HMAC-SHA256, on loopback | Holds |
| **Every signature** | **Ed25519** | **Does not hold** |

No public-key algorithm protects stored data. The member secret that
every data key comes from and the member's signing key are derived from
the phrase under two labels, so the signing key, were it found, says
nothing of the secret.

What is signed, and by whom:

| Key | Where its public half is | What it signs |
| --- | --- | --- |
| A release key | In every build's source (`internal/version`) | The release index: what every device installs. A rotation record |
| An operator key | In the manifest and in the descriptor | The manifest: who is a member, the hubs, the rules of the network |
| A member key, made from the phrase | In the manifest | A device's certificate, a revocation, an issuer's appointment, the record that ends seats |
| An issuer's key | In its appointment | A seat's certificate |
| A device key | In its certificate | Its end of every connection. An object's descriptor, its root, a delete token, its statements, a join request, an invite, a pairing |
| A hub's device key | In the manifest | A repair task, a report |

About twenty kinds of record, each under a domain of its own, with
known-answer tests that pin the encodings. `docs/security.md` says what
the holder of each key can do. Whoever forges its signature can do the
same, and no more: a forged signature admits, removes, installs or deletes
by the rules that bind the real one, the two-phase deletion among them,
and it reads nothing.

## The rule

### A signer is a pair

A signer keeps its Ed25519 key and gains an ML-DSA key. It is still named
by the Ed25519 key, in the 52 letters it has today: no name, no display
code and no file name changes.

Where something pins a signer (a build's source, a manifest, a
descriptor), it pins the second key beside the first, by its hash:

    SHA-256("redundanet/3/second-key" 0x00 SET 0x00 KEY)

SET is the name of the parameter set, `ML-DSA-65` or `ML-DSA-44`, and KEY
the public key's bytes. The hash is written like a key, in 52 letters. An
ML-DSA public key is 1,312 or 1,952 bytes, which is too much for a line of
a manifest; the signature that uses the key carries it in full, and the
one who checks holds it to the hash. A hash is not something a quantum
computer inverts.

### One secret, two keys

An ML-DSA private key is made from 32 bytes. Those bytes are derived, with
HKDF-SHA256 under a label of their own, from the secret the signer already
has:

| Signer | The secret it keeps | Where that is |
| --- | --- | --- |
| A release key, an operator key | The 32 bytes in its key file | Offline, with its holder |
| A member | The recovery phrase | Twelve words, written down |
| A device, an issuer | The 32 bytes of its key | Its identity file, the issuer's file |

Nothing new is kept and no key file changes by a byte. `redundanet`
prints the second key's hash where it prints a public key today.

This is sound because of what a quantum computer finds. From an Ed25519
public key it finds the number that signs. That number is a hash of the
secret, and the secret itself stays unknown. The second key comes from
the secret under another label.

The other way, a second secret in a second file, protects against nothing
this RFC is about, and is one more thing to lose. The format does not
care: a signature carries its public key, wherever the private one came
from.

### Both sign the same bytes

The ML-DSA signature is over the bytes the Ed25519 signature is over: the
record in deterministic CBOR, under its domain. ML-DSA's own context
string is left empty. So no record changes its encoding, the known-answer
tests stay as they are, and a tool that has one signature in hand can add
the other without the first signer.

Signing uses the standard library's default, which mixes fresh randomness
into each signature, and checking uses the standard library too. No
dependency is added and nothing needs cgo.

### Who asks for the second signature

Never the file that is checked, and never the version of the program that
checks. A signature is held to both keys exactly where the one who checks
already trusts a second key for that signer:

- a build, for a release key: in its own source;
- a device, for an operator: in the manifest it has in force, or in the
  descriptor when it has none;
- a device, for a member and a hub: in the manifest in force;
- a device, for another device: in that device's certificate, as its
  member signed it.

A signer for whom no second key is pinned counts as it does today. A file
or a record that offers a second signature nobody asked for is not held
against anything.

This is the rule the quorum already follows ("a revision cannot lower the
bar for itself", RFC 0002), and for the same reason. If a record said for
itself whether it needs a second signature, whoever forges the first would
leave the second out.

### Which parameter set

ML-DSA has three sizes. This document assumes:

- **ML-DSA-65 for release keys and operators.** They are few, they sign
  two files that everything else rests on, and nobody notices a few kB
  more in a file that is fetched every five minutes or every hour. It is
  the level of ML-KEM-768, which the connections already use.
- **ML-DSA-44 for members, devices, issuers and hubs**, where a signature
  travels with every connection and may be stored with every object. A
  member's keys come from a phrase of 128 bits, so a larger set would buy
  them nothing. Step 3 confirms it with measurements.

The hash that pins a key names its set, so the two cannot be confused.

## Step 1: the release index

Whoever signs the release index decides what every device runs within the
hour. It is the signature most worth forging, and the one a build checks
against keys in its own source, so nothing but a release is involved.

### The source

`internal/version` lists the release keys and the number of them that must
sign (`ReleaseKeys`, `ReleaseQuorum`). It gains `ReleaseSecondKeys`: for
each release key that has one, the hash of its second key. As today, no
variable, secret or workflow input sets any of it.

### The file

`index.sig` gains one key:

```yaml
revision: 127
issued_at: 2027-01-10T09:00:00Z
sha256: <of index.yaml>
signer: <release key>
signature: <base64, Ed25519>
mldsa:
  - signer: <the same release key>
    key: <base64, that signer's ML-DSA public key>
    signature: <base64, ML-DSA, over the same record>
```

One entry for each signer that made one, the first signer and those under
`cosignatures` alike. The signed record is what it was: the revision, the
time and the hash, under the domain `release-index`. A file with no entry
is byte for byte today's file.

### The count

In the one place that counts, `Signature.VerifyTrust` in
`internal/release`:

- A release key for which the source names no second key counts as today.
- A release key for which it names one counts when its Ed25519 signature
  verifies and the file has one `mldsa` entry of that signer, whose key
  has the hash the source names and whose signature verifies.
- Such a key without an entry is not counted. The file may still be good
  and short, as it can be today, and a tool goes on collecting.
- An entry of such a key that has another hash, that does not verify or
  that is there twice makes the build refuse the whole file: a damaged
  file is not half believed.
- An entry of a signer the build does not carry, or names no second key
  for, is not looked at.
- The quorum counts release keys, as it does. A pair is one signer.

### Rotation records

A build with one release key follows rotation records in the index, each
signed by the key it retires, with Ed25519 alone. A build whose source
names a second key follows none: its keys change with a release whose
source lists the new ones, which is already the rule for a build with
several keys. The live index holds no rotation record.

### A build from before

It reads `index.sig` as YAML and passes a key it does not know over. That
was tried against the parser of today and read in the source of 3.0.0,
3.0.62 and 3.0.99: every release reads the file that way. So a build from
before finds the signature it has always found and updates as it always
did, and the build it updates to is under the new rule. Until then one
signature decides for that build, which is what RFC 0002 says of a build
from before the quorum.

A second kind of signature could not go under `cosignatures`: every build
since 3.0.63 refuses a file with a cosignature whose signer is not an
Ed25519 key. Tried.

### The tools

Nothing changes for the person who signs. `scripts/sign.sh release X.Y.Z`
is the same command with the same key file.

- `release sign` and `release cosign` make both signatures from the one
  key file. `cosign` by a key that signed already adds the second
  signature where it is missing, and nothing else.
- `release verify` says for each signer whether it found one signature or
  both, and ends with status 3 for a file that is good and short.
- Where the key's public half is printed, the hash of its second key is
  printed beside it.
- The `validate` check runs `release verify` with the source's keys, as it
  does, so main takes an index only with what the source asks for.

### The order

One release, in two pull requests with one signature between them.

1. The code: the file's new key, the count, the tools, the docs. The
   source names no second key yet, and every file and every check is what
   it was.
2. The maintainer adds the second signature to the index in force, with
   `release cosign` built from main. The index does not change and its
   revision does not rise: the record that was signed is the same.
3. The source names the second key. The test that pins the source's keys
   to the repository's own index fails unless point 2 was done.
4. The release is tagged and signed as every release is. From it on, a
   build installs only from an index that carries both.

### Exit

On a repository made for the trial, with real processes: a build whose
source names a second key refuses an index with the Ed25519 signature
alone, one with an entry of another key and one with an entry that does
not verify, and installs from one with both. A build of 3.0.100 updates
across the change by itself. A source that asks two of three signers, each
a pair, is met by two signers with both signatures each, and not when one
of the two has only the first. A source without a second key produces and
takes the files of today, which a test holds to bytes made before the
change.

### What it buys, and what it does not

From that release on, a device installs nothing on the strength of a
forged Ed25519 signature. That closes the one path by which a forger
would change the program itself, and with it every rule the program
enforces.

It does not make the network safe against such a computer. The manifest,
the members and the devices are still one signature each, until their
steps. And a first install trusts the site and the repository as served,
as it does today.

## Step 2: the manifest and the operators

The same rule for the member list. It is designed like step 1 and rolls
out the way every new key of the manifest does, because it adds one.

### The manifest and its signature file

An operator gains one key in the manifest:

```yaml
operators:
  - name: adefilippo83
    key: <operator public key>
    mldsa: <hash of the operator's second key>
```

and `manifest.sig` gains the same key as `index.sig`:

```yaml
operator: <key of the first signer>
signature: <base64, Ed25519>
mldsa:
  - operator: <the same operator's key>
    key: <base64, that operator's ML-DSA public key>
    signature: <base64, ML-DSA, over the same record>
```

The signed record is unchanged: `{network, revision, issued_at, sha256}`
under the domain `manifest`. A network whose operators have no second key
keeps `manifest.sig`, `operators.yaml` and its descriptor byte for byte.

### The count

In `Signature.Verify` in `internal/manifest`, which stays the one place.
A revision is counted against the manifest in force, never against
itself: an operator for whom the manifest in force names a second key
counts only with both signatures, by the rules of step 1's count. The
revision that first names second keys is therefore counted under the rule
before it, and a revision that leaves a second key out is itself still
counted with that key.

A device with no manifest counts against its descriptor, which gains the
second keys beside the operators it lists, left out when there is none. So
does `operators.yaml`, where a device keeps what it pinned. The count a
joining device makes (`Signature.Joins`, against the revision's own
operators) follows the same rule, so the revision that first names second
keys carries both signatures already, or the check before publishing says
that a device joining now would refuse it.

Every signed revision is kept under its number with its signature file,
as now, and a device that asks for the revisions in between applies each
through the same count.

### A device from before

It passes the new key of `manifest.sig` over, as a build does with
`index.sig`. Tried. But a manifest is read strictly, and an agent refuses
one with a key it does not know: it stays on the revision it had. Tried
too. So the order is the one every new manifest key has had:

1. The release that knows the key. Nothing changes on any network.
2. Every device of the network runs it. The status page shows the
   versions.
3. One revision that names the operators' second keys and raises
   `min_version` to that release, with the new descriptor in
   `agent/internal/version` in the same change. It is signed by the
   operators in force, each with both signatures.
4. The next release brings that descriptor to new installs.

A descriptor with second keys is one an agent from before does not read.
It is handed over by a link, an invite or a pairing, and the device that
is refused is told to update, which is what should happen: it would
otherwise join under the old rule.

### Elsewhere

A program other than `redundanet` that signs a manifest makes the second
signature where it signs, or the network it serves names no second key. A
hub's report is checked along the chain of revisions through the same
count, so it follows without a change of its own.

### Exit

On a network made for the trial, with real processes and a hub: every
device applies the revision that names the second keys; the next revision
with the Ed25519 signature alone is refused by every device and `network
status` says why; with both it is applied; a new device joins from the new
descriptor; a device on the release before stays on its revision and takes
the newest after its update; a device that was away follows through the
revisions in between, across the change. With a quorum of two of three,
two pairs sign.

### With the quorum

RFC 0002's step 3 is a revision of the live manifest that lists new
operators. Naming their second keys in the same revision changes the
operators once, not twice. Whether the two wait for each other is question
5.

## Step 3: members and devices

An outline. Its design is written here before it is built.

A member's second key is made from the phrase, as the first is. The
manifest gains its hash in the member's entry. From the revision that
names it, a certificate of that member counts only with both signatures
of the member, and the certificate names the device's own second key.

What is known already:

- **It is taken one member at a time.** A member whose entry names no
  second key is as today. There is no day on which everybody must have
  moved.
- **Each member acts once, with the phrase.** Nobody else can make the
  key. A new member's join request carries the hash from the start. A
  member of today types the phrase on one device, which makes the request
  that the operators put in a revision.
- **Every device of the member is certified again.** On a device where
  the phrase is typed, by one command. A storage node asks again in a
  pairing, as a node that gives up its key does today (RFC 0006). A pod's
  issuer is appointed again, and signs seats with both keys.
- **The certificates come first, the manifest after.** A device presents
  its second certificate before anybody asks for it. The request for the
  manifest is made when every device of the member has one, and the tool
  that makes it says which device has not.
- **The certificate of today stays byte for byte.** A new field in a
  certificate is a device from before that refuses it, and here that is
  not what should happen: a member's laptop has to reach a storage server
  that updates an hour later. The second part travels beside the
  certificate, where an agent from before does not look.
- **The member's other records** (a revocation, an appointment, the
  record that ends seats) gain the second signature the same way.

Not designed: the frames, the commands and what the page shows, in ten
languages; how a member who lost every device but has the phrase arrives;
and what a hub's own key needs.

## Step 4: connections

An outline.

What a connection carries is already safe. What says who is at the other
end is one Ed25519 signature in the TLS handshake, by the device key.

- **The leaf stays Ed25519.** An agent from before refuses a leaf with
  any other key, and passes over an extension it does not know
  (`PeerFromRaw` in `internal/identity`, read and not run). So the second
  certificate rides in a second extension, and every release so far
  connects as before.
- **The second key is proven for this connection**, by a signature over a
  value both ends derive from the handshake, sent on the connection's
  first stream under a protocol name that is offered beside
  `redundanet/1`. A static extension proves nothing about who holds the
  key now.
- **A peer that must have a second certificate and proves no second key
  is not admitted**, by the rule of step 3 and in the one place a device
  is admitted (`AllowAt`).

The other way is a leaf with an ML-DSA key, which Go 1.27 and the QUIC
library in use both take: tried, and it connects. It was not chosen
because an agent from before hangs up on it, and because the handshake
would then rest on ML-DSA alone.

To measure before it is built: the handshake over real links and through
a hub's relay with several kB more of certificates each way, where QUIC
lets a server send three times what it received before the address is
proven; and the cost on a small device. The channel to a hub and the
issuer's own listener are part of the step.

## Step 5: what is stored

An outline, and the step that most needs a design of its own.

A device signs what it stores: an object's descriptor, kept with every
share; its root; a delete token; its statements. A hub signs repair tasks
and reports. Today such a record carries the device's certificate and one
signature:

| Record | Today | With a second certificate and a second signature, added as they are |
| --- | --- | --- |
| A device's certificate | 228 bytes | about 5.3 kB |
| An object's descriptor, 2-of-4 | 650 bytes | about 8.1 kB |
| An object's descriptor, 3-of-10 | 854 bytes | about 8.3 kB |
| A delete token | 493 bytes | about 8.0 kB |

The first column was measured; the second is that plus an ML-DSA-44
signature of the device (2,420 bytes), one of the member (2,420) and the
two public keys (1,312 each).

A descriptor is stored once with every share of every object. On a
network of 185,000 objects in four shares each, 7.5 kB more is about
5.5 GB that holds no data. That is not what this step should cost, so the
second signature is not simply added to every record. Three ways are
named here and none is chosen:

- **The second certificate is stored once.** A server keeps it for each
  device and a record names it by its hash. That removes two thirds of
  the cost and leaves one signature of 2.4 kB a record.
- **One signature for many records.** A device signs the root of a tree
  over the descriptors of one run, and each record carries its path, some
  hundreds of bytes.
- **Only what removes or replaces asks for both.** A read by a device
  with the member's secret is already held to the object's key, which
  comes from that secret, and to the hash of the content: neither is a
  signature. A seat's objects are the exception. What a descriptor's
  signature says is whose the object is, to servers that cannot read it.
  A delete token and a root are what a forger would want, and they are
  few.

Whatever is chosen:

- These records are decoded strictly, so a second signature is a new
  version of the record, read one release before it is written.
- What was stored before stays as it is, and is read as before. What it
  is trusted for after the step is part of the design.
- A report is something a person may check years later. One made before
  this step proves what it says for as long as Ed25519 holds.

## What changes for a person

| Who | Steps 1 and 2 | Steps 3 to 5 |
| --- | --- | --- |
| The maintainer, with the release key and the operator key | The same commands with the same two key files. One extra signature of the index in force, once | The same |
| A member | Nothing | Types the phrase once, and certifies each device again |
| Whoever runs a storage node | Nothing: the node updates itself | Pairs the node again, once |
| A cluster with an issuer | Nothing | A new appointment, once |
| A fork, another network | Nothing unless its source or its manifest names a second key | The same |

## What it costs

Measured on the Mac this was written on (Apple silicon, Go 1.27.5), 300
runs each:

| | Public key | Signature | To sign | To check |
| --- | --- | --- | --- | --- |
| Ed25519 | 32 bytes | 64 bytes | 0.03 ms | 0.05 ms |
| ML-DSA-44 | 1,312 | 2,420 | 0.29 ms | 0.08 ms |
| ML-DSA-65 | 1,952 | 3,309 | 0.44 ms | 0.12 ms |
| ML-DSA-87 | 2,592 | 4,627 | 0.51 ms | 0.19 ms |

For steps 1 and 2 the cost is two files that grow by about 7 kB for each
signer: `index.sig`, fetched once an hour, and `manifest.sig`, every five
minutes. For steps 3 to 5 the cost is the size of what travels and what is
stored, which is why they are measured before they are designed.

In work: step 1 is about the size of the release quorum of RFC 0002, and
step 2 about the size of its manifest quorum. Step 3 is the largest, about
the size of the seats of RFC 0005. A rough count for all five is eight to
twelve releases.

## What was measured

On 31 December 2026, with tests written for the purpose and removed after,
on main at 3.0.100, Go 1.27.5, macOS on Apple silicon.

- **The key exchange.** A connection made with the agent's own TLS
  settings over QUIC agrees on X25519 with ML-KEM-768.
- **ML-DSA in the standard library.** A key made twice from the same 32
  bytes is the same key. Sizes and times are in the table above.
- **A signature file that gains a key.** `index.sig` and `manifest.sig`
  with a key the reader does not know are taken, by today's parser. The
  same lines are in 3.0.0, 3.0.62 and 3.0.99. A cosignature whose signer
  is no Ed25519 key is refused. A manifest with a key the reader does not
  know is refused.
- **A connection with ML-DSA leaves.** Both ends presenting a self-signed
  ML-DSA-44 leaf: it connects. The leaf is 4,208 bytes against 548, and a
  handshake on loopback took 1.8 ms against 1.1.
- **The records of today.** The sizes in step 5's table.

Not measured: a small device (a Raspberry Pi, a 32-bit NAS), Windows, a
real link, a relay. Nothing was run against a network.

## Limits, said plainly

- **Each step protects what it covers and nothing else.** After step 1 a
  forged signature installs nothing. It can still do what an operator, a
  member or a device can, until steps 2 to 5. Nothing we write says more
  than a step has built, and the network is not called safe against a
  quantum computer before step 5 is done.
- **A build from before is under the rule it has** until it has updated,
  which a device that is switched on does within the hour.
- **A first install trusts the site and the repository as served**, over
  HTTPS that is somebody else's to make safe.
- **The phrase has 128 bits.** That is the strength of everything made
  from it, with one signature or two. It is the level of AES-128, which
  the standards accept against such a computer. A longer phrase is not
  part of this RFC.
- **ML-DSA is young.** A flaw in it, or in its code, is a reason to keep
  Ed25519 beside it and not a reason to wait: with both asked for, a flaw
  in one alone forges nothing.
- **Two who agree, and one who holds both keys, can do what they can
  today.** A second algorithm is not a second person. That is RFC 0002.
- **One secret makes both keys**, so a stolen key file is as stolen as it
  is today.
- **Not covered:** the accounts and the commits on GitHub, the join
  pipeline's scripts, and any program outside this repository.

## Alternatives considered

**ML-DSA alone.** One signature, and no Ed25519 to carry. It puts
everything on an algorithm that was standardized in 2024, in an
implementation that is newer still. Keeping Ed25519 costs 64 bytes.

**A composite algorithm.** One key and one signature with both inside,
as the IETF's work on composite ML-DSA has it. Its use in TLS was a first
working-group draft in October 2026, and Go's standard library has none
of it. The records here have formats of their own already, so two plain
signatures side by side, each checked by the standard library, are less to
get wrong.

**A hash-based signature (SLH-DSA, FIPS 205).** It rests on a hash
function alone, the most cautious choice there is, and would suit a
release key that signs a few times a month. Its signatures are 8 to 50
kB, and the standard library of Go 1.27 does not have it: it would be a
dependency to choose and to check. The files leave room for it, a key of
its own beside `mldsa`, should that change.

**A second secret for the second key.** See "One secret, two keys".

**The whole public key where a hash is pinned.** About 3,000 letters for
each operator in the manifest and for each release key in the source. The
hash pins the same key.

**Waiting.** It costs nothing today. But the release key is built into
every binary and a member's key into the manifest, the change takes
releases and people, and steps 1 and 2 ask nothing of anybody but the
maintainer. NIST's report on the transition (IR 8547, final since October
2026) has EdDSA, the standard Ed25519 belongs to, deprecated after 2030
and disallowed after 2035 for the United States' own use, and says that
an executive order asks high-impact federal systems to have moved their
signatures by 2031.

## The steps, in order

Each ends with something that runs, and each updates `docs/` and the hard
rules in `CLAUDE.md` in the same change.

1. **The release index.** One release. Exit above.
2. **The manifest and the operators.** One release, one revision of the
   manifest, and the next release for the descriptor. Exit above.
3. **Members and devices.** Design first. At least two releases, and each
   member acts once.
4. **Connections.** Design and a trial on real links first.
5. **What is stored.** A design of its own, with what steps 3 and 4
   measured.

Steps 1 and 2 do not depend on each other and can be built in either
order or together. Step 3 needs step 2, since a member's second key is
named in a manifest that is itself held to two signatures. Steps 4 and 5
need step 3.

## What this changes in other RFCs

- **RFC 0001.** Its threat table gains a line when step 1 is released,
  and `docs/security.md` says which keys are pairs.
- **RFC 0002.** The quorum counts signers and this RFC makes a signer a
  pair. The two rules are in the same two functions and do not touch each
  other: two of three stays two of three.
- **RFC 0005 and RFC 0007.** An issuer's appointment and a seat's
  certificate are part of step 3.

## Questions for the maintainer

| | Question | What this document assumes |
| --- | --- | --- |
| 1 | Which parameter sets? | ML-DSA-65 for release keys and operators, ML-DSA-44 for everything else, confirmed by step 3's measurements. |
| 2 | One secret for both keys, or a second key file? | One secret: nothing new to keep. |
| 3 | Is the second key pinned by its hash, or written out in full? | By its hash. |
| 4 | Which steps are asked for now? | Step 1. Step 2 with it or after it. Steps 3 to 5 are not started without a word. |
| 5 | Does step 2 go on the live network by itself, or with the revision that names the quorum's operators (RFC 0002, step 3)? | The code now. The live revision whenever the maintainer signs it: alone it changes one operator's entry, with the quorum it changes the operators once. |
| 6 | What may the site say, and when? | After step 1: that releases are signed with two algorithms, one of them chosen against quantum computers. Nothing broader before step 5. |
