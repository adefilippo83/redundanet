# RFC 0005: Devices that come and go

A program that runs for an hour gets an agent beside it, an identity and
its bucket, with nobody there. The twelve words stay outside.

- Status: Draft. Step 2 (a device attaches by itself and says when it is ready) is built and was tried on a test cluster with a build of it; its exit with released binaries is not run. Step 3 (seats) is not built
- Version: 2
- Date: 2026-12-23
- Author: Alessandro De Filippo
- Discussion: to be opened with the pull request that adds this document

---

## Summary

RFC 0004 lets several devices of one member use one bucket: one device
keeps it, the others attach to it. Every step of that is a person's. A
person gives a device its identity, and a person types `attach`.

Some devices have no person. A cluster of containers makes pods that live
for an hour. Velero makes one for every volume it backs up or restores,
and one for the upkeep of every repository. An orchestrator starts a
machine for a build and removes it. Nobody is there to type, and the
member's twelve words should not be left where such machines run.

This RFC adds what such a device needs. Nothing of it in the agent is
about containers.

1. **It attaches by itself.** `--s3-attach BUCKET`, given at start.
2. **It says when it is ready.** `redundanet s3 ready`, for whatever
   starts the program beside it.
3. **It is lent its identity.** The device that keeps the bucket makes a
   number of identities ahead, while the phrase is there, and lends one
   to a device for as long as it lives. Such an identity is a **seat**.
   The phrase is used once and goes away, as it does today.

For a cluster there are two files beside the agent's: a policy by which
the cluster itself adds the agent to the pods another program makes, and
a small program that hands the seats over.

The ground was tried on 23 December 2026 on a test cluster with Velero
1.19: with the released agent, a policy of the cluster, and a script in
the place of the person, Velero backed up and restored the files of
volumes and ran its upkeep through agents in the pods it had made. Step
2 was then built and the same was run with no script: nothing was typed
in any pod. The results of both are below. Seats are not built, and in
both trials every pod made itself a device from the phrase.

## Who it is for, and what it is not

It is for a device that something other than a person starts and ends:

- the pods a backup tool makes in a cluster, such as Velero's for the
  files of volumes and for its upkeep;
- a machine an orchestrator starts and removes, such as a build runner or
  a machine of a group that grows and shrinks.

A job that a cluster starts every night and that keeps its device on a
claim is one device that sleeps. It needs none of this.

It is not one agent for many pods. An agent beside every program was
decided for RFC 0004, and it stands.

It is not access from the network. The S3 interface listens on loopback
in every pod.

It is not a smaller kind of device. A seat is a device of the member like
any other: it holds the member secret and reads everything of that member.
A cluster that should not read your laptop's backups is a member of its
own, as `docs/kubernetes.md` says today.

It is not a take-over without a person. When the device that keeps a
bucket is lost, a person takes the bucket over, as in RFC 0004.

It is not a member made without a person. A cluster cannot make its own
member, and a seat is made with the phrase.

## Decided before the design

| Question | Decision |
| --- | --- |
| An agent beside every program, or one for the cluster | Beside every program. The maintainer, 21 December 2026. |
| For containers only, or for all | For all, as in RFC 0004. What is about a cluster is in files beside the agent, and not in it. |
| A lost keeping device | A person's command, as in RFC 0004. |

## What was tried

On 23 December 2026: k3s 1.37.4 on one node, Velero 1.19.0 with its AWS
plugin 1.15.0 and its node agent, the test network of the earlier trials
at 1-of-2. The agent beside Velero's server kept the bucket and ran the
released 3.0.81, to which it had updated itself. The agents in Velero's
pods ran a build of the same change. Each made itself a device from the
phrase, left in a Secret for the trial. A script did what a person would
type: `attach` in each new pod, and then it let the pod's program start.

| Tried | Result |
| --- | --- |
| The pod Velero makes for a volume, with no agent in it | It takes the node agent's environment, volumes and mounts, the place of the key file among them, and no container that comes before the program. It fails: no key file. |
| The cluster adds the agent to such a pod, by a policy | Added to the pods with Velero's labels in Velero's namespace. A pod without the label, and the same pod in another namespace, were left alone. The patch in the form that merges was refused ("may not mutate atomic array"); as a JSON patch it was taken. |
| A volume of 205 files, 34.6 MB, backed up | Completed. The agent in Velero's pod had its identity within 3 s and was attached 3 s later. 11 changes went through the keeping device. |
| The namespace deleted with its volume, then restored | Completed 97 s after it was asked for. Content, owners, modes and a link were identical. One folder was new: Velero's own marker. |
| Three volumes in one backup | Three pods of Velero's alive at once, three devices attached to one bucket. Velero ran them one after another, 26 to 37 s for 12.6 MB each. No error and no warning in any of them. |
| Velero's upkeep of two repositories | At first no pod was made: the job copies every volume of the server's pod, and the policy's volumes had the same names. Then the program could not read the key file, which the agent had written as another user. With names of its own and Velero's user, both finished in 11 and 14 s. |
| `attach` by the bucket's name alone | Refused every time: the roots of three devices name the bucket, two of them lost in earlier drills. With the device named: 2 to 3 s. |
| A program held back until the container before it is ready | It started 1 s after that container's probe passed. |
| A pod whose program has ended | It ended as completed. The agent did not keep it alive. |
| What was left | Ten devices of the member in half an hour. Each is a device for good, and each is a row on the hub's page for a week. |

### Step 2, with no script

The same day and cluster, after step 2 was built. The agents in Velero's
pods ran a build of this change, started with `--s3-attach` and with
`redundanet s3 ready` as their startup probe. The script was gone:
nothing was typed in any pod. The keeping device stayed on the released
3.0.81, which needs nothing new to answer. The identity was still the
phrase's Secret. The two backups were run again with the change as it
is handed over, after two corrections the first run led to: an agent
that reaches no storage server in its first second asks again within a
second and says nothing of it in its log, and an attachment moves only
when its device has answered nothing for thirty seconds.

| Tried | Result |
| --- | --- |
| A volume of 205 files, 34.6 MB, backed up | Completed 24 s after it was asked for (23 and 28 s in two more runs). The agent had its identity and its interface within a second, and was attached 12 s later: the roots of three devices name the bucket, and the two lost ones were waited for, 10 seconds. The program started one second after the agent said it was ready, and ran for 3 s. |
| The namespace deleted with its volume, then restored | Completed. Content, owners, modes and the link identical. |
| Three volumes in one backup | Completed in 43 s (43 and 39 s in two more runs). Three pods alive at once, each attached by itself 12 to 13 s after its start. The three waited side by side. |
| Velero's upkeep of two repositories | Both jobs succeeded, in 20 and 19 s, 12 of them the attaching. |
| What the cluster kept of the probe | Two lines for each pod, a dozen times: the buckets not read yet, then a bucket named at start not attached yet. Neither names a bucket. |
| A pod with `--phrase-file` and no Secret | It ran and waited, with no restart, and said so once in its log. `s3 ready` said no. The Secret was made, and 75 s later, when the cluster had put the file into the pod, the device made itself and the agent ran, in the same container. |
| The words of the phrase in the pods' logs | One of the twelve is in them, and is as often in the log of an agent that read no phrase: an ordinary word of the log. |

Not tried, of either: seats, since they are not built. Released
binaries. Several nodes. Velero's other way of moving volume data, from
snapshots: the policy names its pods' labels and no such pod was made. A
volume of many gigabytes. The keeping device or a pod killed in the
middle. Two devices that answer for one name, and a take-over followed,
which the agent's own tests cover and no cluster has seen. The whole
cluster lost and brought back with its volumes' files.

## What binds the design

Read in the released agent (3.0.81), or measured in the trial.

| Fact | What it means here |
| --- | --- |
| A device's certificate is signed with the member's signing key. That key is made from the twelve words and is on no device. The certificate has no end: it ends by a revocation, which travels in the manifest that the operators sign (`internal/identity`, `internal/manifest`). | Only the phrase makes a device. A device made for an hour is a device for good, unless the operators sign a revision for it. |
| What a device keeps is its key, the member secret and its certificate (`identity.State`). | Every device of a member reads everything of that member. A seat is no smaller. |
| An agent with no identity waits, and goes on in the same process within a second of its identity being written (`runSetupMode`). | A pod's agent can start before it is given its identity. |
| `pod --phrase-file` with a file that is not there ends with an error, and the cluster starts the container again and again. | A pod that is restored without the Secret loops. It should wait. |
| `attach` without `--from` reads the roots of the member's devices and counts every device whose root names the bucket (`keepers` in `internal/s3`). A lost device's root still names it. | After any take-over two roots name the bucket, and a device cannot attach by the name alone. |
| `share` without `--device` is for every device of the member, the ones added later too (RFC 0004). | Nothing is done on the keeping device for each new device. |
| A device that never wrote a root has none (RFC 0004). | An attached device with no bucket of its own leaves nothing on the storage servers. |
| A hub keeps a client device in its census for 7 days after its last report, and the status page lists it (`internal/collector`). | Devices made by the hour fill the page. Devices used again do not. |
| The file `--s3-credentials` writes is for its owner alone. | The agent runs as the user of the program it serves. |
| A cluster starts a pod's program only after a container that comes before it, and stays, has passed its startup probe (measured). | The agent's word that it is ready can hold the program back. |
| A cluster of version 1.36 or later changes pods as they are made by a policy that is an object like any other ([MutatingAdmissionPolicy](https://kubernetes.io/docs/reference/access-authn-authz/mutating-admission-policy/)). | The agent can be added to pods another program makes, with no program of ours in the way. |
| The cluster gives every container of a pod the pod's service account token, unless something is already mounted at its place (measured both ways). | An agent that is added to Velero's pods would hold Velero's token. The policy puts an empty volume there. |

## The design

```
Velero's server pod                     a pod Velero makes for a volume
  velero --S3, loopback--> agent K        velero --S3, loopback--> agent A
                           keeps the         ^                     |   |
                           bucket, and       | seat (once)         |   |
                           the seats --------+                     |   |
                              ^  |                                 |   |
                              |  +<------------ change ------------+   |
                              |  root                  encrypted bytes |
                              v                                        v
                       ------------------ storage servers ------------------
```

### It attaches by itself

`redundanet agent --s3-attach BUCKET`, which may be given several times
and which `pod` hands on. From the start, and until it is done:

- **The name is not this device's to make.** Until the bucket is attached
  every request for it is answered `503 SlowDown`, the request to make it
  too, and `s3 make` and `s3 copy` refuse the name. Without this a tool
  that makes the bucket it does not find, as restic does, would make one
  of this device's own, and the device could never attach to the other.
  A device that already has a bucket of its own of that name attaches to
  none, and is not ready.
- **Which device.** The agent reads the roots as `attach` does and asks
  every device whose root names the bucket, all at once. It attaches to
  the one that answers that it shares the bucket with this device. A
  device that has not answered when the probe's time is over, 10 seconds
  today, counts as away. The bucket is attached when every device asked
  has answered or that time is over. A device whose root does not read
  is asked like one whose root names the bucket.
- **None answers.** It asks again, a few seconds apart at first and then
  every thirty.
- **Two answer.** It attaches to neither and says so. Those are the two
  buckets RFC 0004 warns of, and a person decides which one lives. A
  device whose interface is off still answers that the bucket is its to
  share, and counts as one of the two.
- **An attachment it has.** It is kept while its keeping device answers
  for the bucket. When that device has answered nothing for thirty
  seconds, no request of a program and no question of the agent, and
  another one alone answers for the name, the attachment moves. That is
  how a device follows a take-over. One answer that is late moves
  nothing: a second device that shares a bucket of the same name is
  another bucket. While no other answers, it stays where it was. It is so
  only for the names given at start, and `s3 detach` refuses such a name:
  the agent would attach again.

The attachment is written where `attach` writes it, in the device's
`s3-shared.json`, with nothing added to that file: an agent started
later without the flag has an attachment like any other.

`--s3-attach BUCKET=DEVICE` names the device, as `--from` does. Nothing is
searched and no other device is asked.

### It says when it is ready

`redundanet s3 ready` ends with 0 when all of this is true: the device has
its identity, its S3 interface listens and has read its buckets, the key
file it was asked for is written, and every bucket named with
`--s3-attach` is attached, with a word from its keeping device no older
than thirty seconds. Otherwise it ends with 1 and one line that says what
is missing first. It is so too when no agent runs.

It waits for nothing. Whatever asks, asks again. In a cluster it is the
startup probe of the agent's container, and the cluster starts the program
when it passes.

Its line names no bucket. A cluster keeps what a probe prints among the
pod's events, which more people read than the agent's own commands.

### A seat

A seat is an identity of the member made ahead for a device that will come
later: a device key, its certificate and the member secret, as `identity
certify` makes them. The device that keeps the bucket keeps the seats too,
in its data directory, in a file that is read strictly.

Seats are made with the phrase, and only then:

- `redundanet seats make N`, which asks for the phrase as `device pair`
  does;
- `redundanet pod --phrase-file FILE --seats N`: at a start where the
  phrase file is there, the device makes its own identity if it has none,
  and then seats until it has N. In practice that is its first start: the
  file can go away after it, as today.

A seat is lent to one device at a time and comes back when that device is
gone. It is then lent again. So a member has as many devices as it has
seats, whatever number of pods came and went, and they are known by
number: one revision of the manifest ends them all.

A device that takes a seat starts with an empty data directory each time.
The agent already runs so: a device that lost its data directory reads
what it needs from the network. A seat's S3 key pair is made anew by each
device that takes it.

### Lending and taking

| Command | What it does |
| --- | --- |
| `redundanet seats make N` | With the phrase typed: makes seats until this device has N. |
| `redundanet seats` | The seats: free or lent, to which name, since when. |
| `redundanet seats lend NAME` | Writes the identity of a free seat to its output and notes NAME beside it. The same NAME again is given the same seat. When none is free it says so and ends with an error. |
| `redundanet seats return NAME` | The seat lent to NAME is free again. |
| `redundanet identity take` | On the new device: reads an identity from its input and makes it this device's. It writes over none. |

The agent of the new device was waiting for an identity and goes on with
it at once.

The text of a seat is what makes a device of the member. It travels from
one command's output to another's input and is never an argument, never a
file left behind and never in a log. The log of the keeping device says
that a seat was lent or came back, with the seat's short device name.

Whoever may run the keeping device's commands may lend its seats: on a
machine its user, in a cluster whoever may run a command in its
container. That is already whoever may read its S3 key pair.

The agent lends by the word of whoever runs its command. It does not know
whether the device it lent to is gone. The one that lends and returns is
the one that knows: in a cluster, the program below.

### In a cluster

Two files beside the agent's, and nothing in the agent.

**The policy.** A MutatingAdmissionPolicy and its binding, for one
namespace. To every pod that matches it adds:

- the agent, as a container that starts before the program and stays,
  with `--s3`, `--s3-credentials` and `--s3-attach`, and with `redundanet
  s3 ready` as its startup probe. It has `--no-update` too: a device that
  lives for an hour runs the agent of its image;
- the agent's user: the user of the program, which reads the key file;
- a read-only root, no capability, and an empty volume over the place of
  the service account's token;
- an empty volume for the device, under a name of its own;
- a label that says the pod waits for a seat.

It adds nothing else. The key file's place reaches the program from the
definition its maker copies from, which the person patched once.

**The one that hands seats over.** One small pod from the `kubectl` image
with a script, and a Role in the namespace that lets it list pods and run
a command in them. It looks again and again and does two things:

- for a labelled pod that has no seat yet: `seats lend` on the keeping
  device, piped into `identity take` in that pod, with the pod's own
  unique id as the name;
- for a name a seat is lent to whose pod is deleted or has ended: `seats
  return`.

It keeps nothing between two looks. The keeping device's list and the
cluster's pods are the whole state, so a restart of it loses nothing, and
a seat that was lent and not yet taken is lent to the same pod again.

It hands a seat back only for a pod the cluster says is gone. A pod on a
node that does not answer is not gone, and keeps its seat.

### When the keeping device is lost

As today a person brings it back: a new device from the phrase, the
bucket taken over, shared again. With `--seats N` that first start makes
new seats as well. The old seats were on the lost volume. The lost device
and its seats are revoked with one revision, which also stops their roots
from naming the bucket thirty days on.

The pods that come after attach to the new keeping device by themselves,
since each asks at its start.

### What is shown, and what is not

`redundanet seats` and `s3 status` show seats and attachments on the
device itself. The log carries counts, codes and short device names, and
no bucket name, no key and nothing of a seat. On a hub's page a seat is a
client device of the member, up while it is lent.

## With Velero

What a person does once, beyond what `docs/kubernetes.md` has today:

1. Velero is installed with its node agent.
2. The patch of Velero's server gains `--seats N`. The node agent is
   patched with the place of the key file, as the server is.
3. The policy and the one that hands seats over are applied.
4. On the keeping device: `s3 make velero`, as today, and `s3 share
   velero`.
5. The phrase's Secret is deleted, as today.

After that a backup with the files of volumes, a restore and the upkeep
make their own pods, and each gets its agent, its seat and the bucket.

## Older agents, and the order of release

Nothing that is stored changes and no record is new. A seat is an ordinary
device to every storage server and every hub, so no release is needed on
the network. The agents that take part are those of one cluster, from one
image, and need the release that has the flag and the commands. The
keeping device answers them with the questions of RFC 0004, released in
3.0.78.

## Limits, said plainly

- **No seat without the keeping device.** It is the bucket's single place
  already (RFC 0004), and now the seats' too.
- **The seats are a number.** A pod that finds none free waits, and its
  program does not start. Velero waits only so long for a pod it made to
  be ready, by a setting of its own.
- **A seat is a whole device.** Whatever holds one reads everything of the
  member. A cluster that uses seats is a member of its own.
- **The seats are at rest on the keeping device's volume**, as a headless
  device's identity is: in the clear, for the file's owner. Whoever owns
  the cluster owns them. What is gained over the phrase left in the
  cluster is this: they are a known number, they make no further device,
  and one revision ends them. That revision is the operators'.
- **The keeping device knows the seats' keys.** It made them.
- **The one that hands seats over runs commands in the pods of its
  namespace.** It is given that namespace and no other.
- **Whoever may make a pod in that namespace is given a seat.** A pod
  that carries the label gets one, whoever made it. The namespace is the
  line, as it is for a Secret.
- **A seat on its way passes through the cluster's own servers**, as a
  Secret does.
- **After a take-over a start is slower.** While the lost device's root
  still names the bucket, every device waits the probe's ten seconds
  before it is attached, unless the device is named: 12 seconds from the
  agent's start in the trial, where two lost devices' roots name the
  bucket. Pods made together wait together.
- **The policy needs Kubernetes 1.36.** On an older cluster the agent is
  written into a pod's own definition, which is possible only for pods
  whose definition is yours.
- **Velero's upkeep pod names the device's claim.** Velero copies the
  volumes of its server's pod. On a cluster of several nodes that pod then
  runs where the server runs. Not tried.
- **Every seat is a row on the hub's page.**
- **The volume's data is many changes through one device.** RFC 0004's
  limit on the tail that the devices share is for all the pods together.
- **Windows nodes are not built for.**

## Alternatives considered

- **The phrase stays in the cluster, and every pod makes itself a
  device.** It works today, and the trial ran on it. Ten devices in half
  an hour, each for good. The twelve words are in every such pod, so
  whoever owns the cluster is the member, and there is no way back but a
  new member and every byte stored again.
- **Certificates that end**, signed by a device the member appointed for
  it. The right form for machines by the thousand: each keeps its own key,
  and nothing is left to revoke. Every storage server, every hub and every
  device would have to read a new kind of certificate, which is a change
  of a signed record at the centre of the trust, and a release the whole
  network needs first. It can come later, if seats prove too few.
- **The keeping device keeps the member's signing key** and certifies each
  newcomer's own key. The signing key at rest in the cluster is the phrase
  at rest in the cluster.
- **One identity for all the short-lived pods.** A device is one agent
  (RFC 0004).
- **The seats in a Secret that every pod mounts**, each pod picking one.
  Nobody decides between two pods, and two agents run as one device.
- **An agent for each node**, on the node's loopback, for pods on the
  node's network. It is not an agent beside every program, and a backup
  pod on the node's network reaches more than it should.
- **A program of ours that changes pods as they are made**, a webhook. It
  is a server to run, to certify and to trust on the way of every pod's
  making. The cluster's own policy needs none.
- **A seat handed over by the agent itself**, through a port on the
  keeping device and a secret both sides hold. That is a listener on the
  cluster's network and one more secret to keep. The cluster already has
  an authenticated way to run a command in a pod.

## The steps, in order

Each ends with something that runs.

1. **The ground.** No code. Tried on 23 December 2026: "What was tried",
   above.
2. **Attach and ready.** Built. `--s3-attach`, `redundanet s3 ready`, and
   a `pod` that waits when its phrase file is not there. The docs of the
   three. Tried on 23 December 2026 with a build of it: "Step 2, with no
   script", above. Exit, with released binaries on a test cluster: that
   trial again, the identity still from the phrase's Secret, which is for
   a trial and is not what the page tells anyone to do.
3. **Seats.** `seats make`, `lend`, `return`, `identity take`, `pod
   --seats`; the policy and the one that hands seats over, in
   `agent/deploy/velero`; the hard rules below in `CLAUDE.md`; the page
   says that Velero keeps the files of volumes. Exit, with released
   binaries: backups, restores and upkeep with the phrase's Secret
   deleted; more pods than seats; a pod and the keeping device killed in
   the middle; the one that hands seats over restarted in the middle; the
   whole cluster lost and brought back with its volumes' files; the seats
   of a lost cluster revoked on the test network; everything under "not
   tried" that a single node allows.
4. **Later, each its own decision:** certificates that end; a hub that
   shows seats apart from a person's devices; an attachment that only
   reads, for a pod that only restores; a general policy for any pod that
   carries a label; databases and the attack drill, which are the next
   part of the cluster plan and not of this document.

The hard rules of step 2, which are in `CLAUDE.md` with it:

- A bucket named with `--s3-attach` is never made by this device, and
  until it is attached its requests are answered `503`.
- A device that finds two devices answering for one name attaches to
  neither.
- `redundanet s3 ready` names no bucket.

The hard rules of step 3:

- A seat is made with the phrase, and with nothing else.
- A seat is lent to one name at a time. Its text is on no command line,
  in no file left behind and in no log.
- `identity take` writes over no identity.

## What this changes in RFC 0004

- Its step 4 listed "what a cluster of containers needs on top (an image,
  and identities for devices that nobody pairs by hand)". The image is
  released (3.0.80). The identities are this document.
- "A hand-over that needs no person" stays where it was: later, and not
  planned. A device that follows a take-over by itself is here; the
  take-over is a person's.
- `attach` by the name alone still asks for `--from` when two roots name
  the bucket. The flag at start has the rule above, since nobody is there
  to be asked.

## The questions of the draft, as decided

The draft ended with seven questions. The maintainer answered them on 23
December 2026, each as the draft recommended, and the text above follows
the answers.

| | Question | Decided |
| --- | --- | --- |
| 1 | Where a short-lived device gets its identity | Seats. The phrase left in the cluster works today and is the one thing the page should not tell anyone to do. Certificates that end are a release for the whole network. |
| 2 | Who hands a seat over in a cluster | The cluster's own way of running a command in a pod, by a small pod with a script. No port and no further secret. |
| 3 | The word | "Seat": lent, taken, free, returned. |
| 4 | How many seats the patch makes | 16. Each is one more identity at rest, and each is a row on the hub's page. In the trial Velero kept a pod alive for each of a backup's three volumes at once. |
| 5 | Two devices answer for one name | Attach to neither. The other choice, the newer root, writes into one of two buckets without a word. |
| 6 | The releases | Step 2 by itself, then step 3, and the page says that Velero keeps the files of volumes only with step 3. |
| 7 | The policy: for Velero's pods, or for any pod with a label | Velero's first, which is tried. The general one later. |
