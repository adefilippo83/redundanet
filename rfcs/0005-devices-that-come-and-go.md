# RFC 0005: Devices that come and go

A program that runs for an hour gets an agent beside it, an identity and
its bucket, with nobody there. The twelve words stay outside, and so does
every key of the member.

- Status: Implemented for steps 1 to 6. Step 2 (a device attaches by itself and says when it is ready) is released in 3.0.82, and its exit was met with released binaries on a test cluster. Step 3 (the network knows a seat: the role, the list a seat is held to, version 2 of an object's descriptor) is released in 3.0.83, and its exit was met with released binaries on two test networks. Step 4 (seats: the device that keeps a bucket makes, lends, ends and revokes them, and an agent runs on one) is released in 3.0.84, and its exit was met with released binaries on a test network. Step 5 (the cluster: the chart and Velero on seats, the policy and the one that hands seats over) is released in 3.0.85, and its exit was met with released binaries on a test cluster. Step 6 (a lending that only reads, the policy for any pod with a label, and the attack drill) is released in 3.0.86, and its exit was met with released binaries on that cluster; the finding of its drill, that an hour of a bucket's history is one state, is closed by a state made before a removal, released in 3.0.88 and tried with a build of it on that cluster ("A state before a removal, with a build"), and from 3.0.89 every such state is kept for a day ("Every entry for a day"). Step 7, what else was put off, is not started: each thing waits for its own decision
- Version: 4
- Date: 2026-12-23; brought up to the released agent 3.0.92 on 2026-12-26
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
   number of identities ahead, while the phrase is there, and lends them.
   Such an identity is a **seat**. A seat holds no key of the member. It
   uses the buckets it was lent for, through the device that keeps them,
   and nothing else of the member: not its other buckets, not its backups,
   not its other devices. It is ended with one command, and what replaces
   it is lent with another.

For a cluster there are two files beside the agent's: a policy by which
the cluster itself adds the agent to the pods another program makes, and
a small program that hands the seats over.

Version 3 changed what a seat is. In versions 1 and 2 it was a whole
device, with the member secret. The maintainer asked on 23 December 2026
for something else in a cluster's Secret than the twelve words: something
that can be changed, and that does not open everything when it is read by
the wrong person. A whole device in the Secret would not have been that.
The member secret is on every device, it opens every backup of the member,
and a copy of it opens them for good. So a seat no longer has it, and the
device that keeps the bucket can be outside the cluster, where the member
secret then stays.

The ground was tried on 23 December 2026 on a test cluster with Velero
1.19: with the released agent, a policy of the cluster, and a script in
the place of the person, Velero backed up and restored the files of
volumes and ran its upkeep through agents in the pods it had made. Step
2 was then built and the same was run with no script: nothing was typed
in any pod. The results of both are below. In both trials every pod
made itself a device from the phrase. Seats came with steps 3 and 4, and
with step 5 the same was run on seats, with no word of the phrase and no
key of the member in the cluster.

## Where it stands

On 26 December 2026, with the released agent 3.0.92. Version 4 of this
document changes nothing of the design: it says where each step is.

| Step | What | Released | Its exit |
| --- | --- | --- | --- |
| 1 | The ground | No code | Tried on 23 December 2026 |
| 2 | A device attaches by itself and says when it is ready | 3.0.82 | Met, with released binaries on a test cluster |
| 3 | The network knows a seat | 3.0.83 | Met, with released binaries on two test networks |
| 4 | Seats are made, lent, ended and revoked, and an agent runs on one | 3.0.84 | Met, with released binaries on a test network |
| 5 | The cluster: the chart and Velero on seats, the policy, the one that hands seats over | 3.0.85 | Met, but for a volume of many gigabytes |
| 6 | A lending that only reads, the policy for any pod with a label, the attack drill | 3.0.86 | Met, with released binaries on that cluster |
| After 6 | A state of a bucket before a removal, which closed the drill's finding | 3.0.88, and kept for a day from 3.0.89 | Tried with a build on that cluster, not with released binaries |
| 7 | What else was put off | Not started | |

**Not built.** Everything of step 7: a keeping device with keys of its
own, certificates that end, a seat handed over with no Secret at rest, a
point in time between two dumps of a database and a database that an
operator runs. Two things the trials named beside them: an entry that says
which lending's change made it, and an index that is not stored whole at
every fold.

**Not tried.** Windows, on either side, and Windows nodes. A cluster of
several nodes. A volume of many gigabytes: the largest was 229 MB. Velero's
way of moving a volume's data from snapshots. Of a database: a dump of more
than tens of megabytes, its roles, and any database but PostgreSQL. An
attacker who fills the member's allocation, and one who waits longer than
the bucket's history days. A cluster that ran for a day, so the thinning of
the entries by the hour and the day is what the tests hold. Each of these
is said again where its trial is recorded, under "What was tried".

**Changed by a later document.** A storage node that is paired without its
member's key (3.0.92, [RFC 0006](0006-a-storage-node-without-the-key.md))
has no S3 interface and no book of seats: it keeps no bucket and lends no
seat. The device that keeps a bucket is one that holds the member's key.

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

It is not a way to keep the device that keeps a bucket out of reach. That
device holds the member secret, as every device does but a seat and a
storage node paired without the key. Where it
runs is a choice: "Where the keeping device is", below.

It is not a take-over without a person. When the device that keeps a
bucket is lost, a person takes the bucket over, as in RFC 0004.

It is not a member made without a person. A cluster cannot make its own
member, and a seat is made with the phrase.

It is not new keys for a member. What was stored stays under the keys it
was stored with. A seat that is ended reads nothing new; what it read
while it was lent, it read.

## Decided before the design

| Question | Decision |
| --- | --- |
| An agent beside every program, or one for the cluster | Beside every program. The maintainer, 21 December 2026. |
| For containers only, or for all | For all, as in RFC 0004. What is about a cluster is in files beside the agent, and not in it. |
| A lost keeping device | A person's command, as in RFC 0004. |
| What is left in a cluster: the twelve words, or something that can be changed | Something that can be changed, and that opens little. The maintainer, 23 December 2026. |
| Where the device that keeps a cluster's bucket is | Outside the cluster first. Inside stays possible. The maintainer, 23 December 2026. |
| `pod --phrase-file` | It stays, as the simple way for a cluster at home. The page tells a cluster of an organisation to use a seat. The maintainer, 23 December 2026. |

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
binaries, until "Step 2's exit" below. Several nodes. Velero's other way
of moving volume data, from snapshots: the policy names its pods' labels
and no such pod was made. A
volume of many gigabytes. The keeping device or a pod killed in the
middle. Two devices that answer for one name, and a take-over followed,
which the agent's own tests cover and no cluster has seen. The whole
cluster lost and brought back with its volumes' files.

### A device without the member secret

The same day and cluster, for version 3. The question was what a device
that is attached to a bucket uses the member secret for. The agents in
Velero's pods ran trial builds of step 2's change that throw the member
secret away at their start, in part or whole, and were started with the
keeping device named (`--s3-attach BUCKET=DEVICE`). Each still got its
certificate from the phrase: the trial was of the secret, and not of
seats. The keeping device stayed a whole device on the released 3.0.81.

| Tried | Result |
| --- | --- |
| The whole member secret thrown away, and nothing else changed | The agent was attached a tenth of a second after it had read that it keeps no bucket: with its device named, it read no root. Then every read failed: "the plaintext does not match the capability's key". The backup failed. |
| Only the key of the roots thrown away | Everything passed, in seven agents with no warning in any: a volume backed up, the namespace deleted and restored with content, owners, modes and the link identical, three volumes in one backup in 29 s (39 to 43 s when the device is searched for), and the upkeep of both repositories. |
| The whole member secret thrown away, each agent making its objects' keys from a secret of its own, and no key check on a read. A new namespace, so that Velero made a repository of its own for it | The backup completed. The namespace was deleted with its volume and restored: content, owners, modes and the link identical. The keeping device logged no warning. |
| The keeping device, a whole device, reads what those agents wrote: Velero deleted that backup, which opens the repository from its server's pod | Refused: "the plaintext does not match the capability's key", three times in four seconds. |

So an attached device uses the member secret for one thing when its
device is named: the secret that an object's key is made from, at a write
and in the last check of a read. Without it, it stores and reads. What it
stored is then closed to every whole device of today, which takes the
object for a damaged one. That is why the object has to say what its key
is, and why every agent has to read that before a seat writes.

Not tried, of version 3: anything of a seat's role, which no agent knows
yet; the list a seat is held to; version 2 of the descriptor; a seat
taken from a file; the keeping device outside the cluster; the upkeep
with the last of the three builds. A repository that only an agent
without the key check reads is left in the test bucket.

### Step 2's exit, with released binaries

The same day and cluster, after 3.0.82 was released. Every pod Velero made
took the released image, `ghcr.io/adefilippo83/redundanet:3.0.82`, with
`--s3-attach` and with `redundanet s3 ready` as its startup probe. The
keeping device ran the released 3.0.81. Nothing was typed in any pod. The
identity was still the phrase's Secret, which is for a trial and is not
what the page tells anyone to do.

| Tried | Result |
| --- | --- |
| A volume of 205 files, 34.6 MB, backed up | Completed 24 s after it was asked for. |
| The namespace deleted with its volume, then restored | Completed. Content, owners, modes and the link identical. |
| Three volumes in one backup | Completed in 49 s. Each agent was attached about 12 s after it had read its buckets. |
| Velero's upkeep of two repositories | Both jobs succeeded, in 21 and 19 s. |
| The keeping device's log | No warning and no error. |
| A pod with `--phrase-file` and no Secret | It ran and waited, with no restart, and said so once in its log. The Secret was made, and 64 s later the device had made itself and `s3 ready` said yes. |
| At the end | The policy's binding and the phrase's Secret were removed, and no pod held the phrase's file. |

### A seat held to its list

The same day, for step 3, with a build of it. On one machine, on its
loopback: two hubs, three storage servers, and a device of a member with
its S3 interface on and a bucket shared with every device. Each was a real
agent started from a signed manifest file. One hub and one storage server
ran the code of the release before, 3.0.82, built from its tag. A tool of
the trial, which is no part of the agent, made a certificate with the role
`seat` for that member and asked for everything. Then it asked the same as
a device of the member that is no seat.

| Asked by the seat | Answered |
| --- | --- |
| A channel to the hub of this build | Up. The hub's page does not list the seat. It lists the other device, which sent the same report. |
| A channel to the hub of the release before | Refused: "bad certificate". |
| The storage servers of this build: store a share of an object of version 2 that it signed, ask whether it is there, read a share of it, read a share of an object of its member | Taken, each. |
| The same servers: store a share of an object another device signed | Refused: "a seat stores only an object that it signed itself". |
| The same servers: the list of the member's objects, what the member holds, the member's roots, a root, a delete token, an object brought back, a revocation | Refused, each: "a seat may not ask this". |
| The storage server of the release before | No session. |
| The device of its member: its status, and something to start | Refused, each. |
| The same device: the listing of a bucket shared with every device | Answered as for a bucket that is not there. The other device was given the listing. |

The device that is no seat was given each of these, or was refused for a
reason that is not the role: an object touched within seven days is not
deleted, and an action nobody knows is not started.

The agent's own tests hold the same and more, on a hub, a transport and a
store in one process: every request and every frame by its name, against
a list that a new one has to be added to; a seat with a second role; a
delete token and a root that a seat signed, brought by another device; an
object of version 2 read by a device of the member; such an object
repaired by a storage node at the hub's word, with no key. Each rule was
taken out in turn, and each time a test failed.

Not tried in that trial: released agents and several machines, which are
step 3's exit, below. A device of the member reading a seat's object with
the agent's own commands, which need a network that was joined: the trial
ran from a manifest file, and the tests read one. A revocation that a
seat hands to a hub, which the tests cover: a hub that runs from a
manifest file keeps none.

### Step 3's exit, with released binaries

The same day, after 3.0.83 was released. First the same network on one
machine's loopback, from the released binaries of 3.0.83 and 3.0.82,
each checked against the signed index: a hub, two storage servers and the
member's device on 3.0.83, a hub and a storage server on 3.0.82. The tool
of the trial, built from the tag of 3.0.83, made the seat again and asked
for everything, as the seat and as a device of the member that is no
seat.

| Asked by the seat | Answered |
| --- | --- |
| A channel to the hub on 3.0.83 | Up. The hub's page lists the other device, which sent the same report, and not the seat. |
| A channel to the hub on 3.0.82 | Refused: "bad certificate". |
| The two storage servers on 3.0.83: the four requests a seat may make | Taken, each: a share of an object of version 2 that it signed stored, found and read, and a share of an object of its member read. |
| The same servers: the eight other requests | Refused, each, in the words of the table above. |
| The storage server on 3.0.82 | No session. |
| The device of its member, on 3.0.83: its status, and something to start | Refused, each. |
| The same device: the listing of a bucket shared with every device | Answered as for a bucket that is not there. The other device was given the listing. |

The device that is no seat was given each, or was refused for a reason
that is not the role, as before.

Then on a test network that was joined, whose storage servers are on
another machine and update themselves. The tool made a seat for a member
of that network from the member's phrase, which is a trial's, and ran
from a laptop. It reached the storage servers through a hub's relay. At
its first run, seventeen minutes after the release, one of the four had
taken 3.0.83; the three others followed at their next hourly look.

| Asked by the seat | Answered |
| --- | --- |
| The storage server that had taken 3.0.83 | Held to the list, request by request: the four taken, the eight refused in the same words. |
| The three storage servers still on 3.0.82, and a device of its member on 3.0.82 | No session, each. |
| The four servers 37 minutes later, all on 3.0.83 | Held to the list, each, the same. |
| The device of its member, by then on 3.0.83: its status, and something to start | Refused, each. The device that is no seat was given the status. |
| All of it once more with the seat's channels to the hubs on TCP | The same, every answer. |

Not tried, of step 3. A device of the member reading a seat's object with
the agent's own commands: an object comes into a bucket through the
device that keeps it, which is step 4. A seat that an agent made: no
agent makes one yet, so the certificate came from the tool and the device
behind it was the tool. A device of the member on Windows asked by a
seat: the tests run there, and no trial did.

### Step 4, with a build

The same day, for step 4, with a build of it. Three networks.

First one machine's loopback, on a network that was joined: two hubs and
three storage servers, of which one hub and one storage server ran the
released 3.0.83 and the rest this build. A device of the member kept a
bucket there and made the seats. A second device, with an empty data
directory, took one. Then the same with two of the three storage servers
on the released 3.0.82, which does not know a seat.

Then a test network that was joined, whose hubs and storage servers are
on other machines and run 3.0.83. The keeping device was a laptop, a new
device of a member of that network made from the member's phrase, which
is a trial's. The devices on seats were two virtual machines. They
reached the keeping device and the storage servers through a hub's relay
and, once the paths were made, directly.

| What was done | What happened |
| --- | --- |
| `seats make`, with the phrase typed | The seats are made and listed as free. |
| `seats lend NAME --bucket BUCKET --out FILE` | One line, in a file for its owner alone. The same name again wrote the same seat. |
| `identity take`, on a device with no identity | The seat is the device's identity: its key, its certificate and the device that made it, and no secret of the member. A second `identity take` was refused. |
| The agent on the seat, with `--s3 --s3-attach BUCKET` | `s3 ready` answered within two seconds. `s3 status` says that the device runs on a seat, and which device made it. |
| rclone through the seat: 22 files, one of 23 MB in parts | Stored. The seat and the keeping device each read them back, byte for byte. |
| The seat reads a file that the keeping device stored | Read. |
| restic through the seat: `init`, `backup`, `check --read-data`, `restore` | No error, and the restored files are the ones backed up. |
| The seat's program makes a bucket, and lists a bucket shared with every device and one shared with nobody | `403` for the first. The two others are answered as a bucket that is not there, and the program is shown the lent bucket alone. |
| On the seat: `s3 make`, `s3 share`, `s3 history`, `seats`, `backup run`, `restore list`, and attaching to another bucket | Refused, each, with the reason. |
| A start as a container makes it, `pod --seat-file FILE`, with the file not there | It waits and says so. Two seconds after the file came, `s3 ready` answered. |
| The same, started again: with the same seat in the file, with the file gone, with another seat in the file | It goes on, it goes on, and it stops: a device that takes a seat starts with an empty data directory. |
| `identity take` beside an agent that was waiting for its identity | The agent goes on with the seat at once. |
| Two seats that each store an object every second, and one of them is ended | The ended seat's next request, a second later, is answered `403`, and so is every one after it. The other seat stored on, and no request of its failed. |
| `seats revoke`, with the phrase typed | The storage servers and the hubs refuse the seat's device, its program hears `503`, and the seat left the list. The other seat stored on. |
| A seat that stores while two of three storage servers are on 3.0.82 | The two refuse its connection. The shares they refused went to the server that knows seats, and the object was stored and read. With that server stopped as well: `503`, and one line in the agent's log that says why. |

No log of any run, on either side, has a bucket's name, a key, the name
of a lending or the text of a seat. On the test network the keeping
device's log has no warning.

The agent's own tests hold the same and more, in one process: every
command of what a seat keeps none of; a seat's identity beside a member
secret; a file that names no keeper, or the device itself; a seat that
is ended while its change waits; a bucket deleted while it is lent; the
bytes of a seat's object stored again by the seat after the member's
cleanup deleted it, which an upload of the owner's brings back as it
does for any device. Each rule was taken out in turn, and each time a
test failed.

Not tried in these trials. Released binaries, which are step 4's exit. A
seat that an agent made, asking for everything it may not with a tool:
step 3's trials did so with a certificate that the tool made, and the
exit does it with a lent seat. Windows, on either side: the tests run
there, and no trial did. A cluster, which is step 5. More seats than a
handful, and the member's bound of 256 revocations met in a trial: the
tests meet it.

### Step 4's exit, with released binaries

The same day, after 3.0.84 was released, with its released binaries, each
checked against the signed index: for macOS on the keeping device, for
Linux on the devices that took seats. The network is the test network of
the trial above, which was joined: its hubs and its four storage servers
are on other machines. The keeping device was a laptop, a new device of a
member of that network made from the member's phrase, which is a trial's.
The seats were taken on two virtual machines. The storage servers ran
3.0.83 when the trial began and updated themselves while it ran: three
were on 3.0.84 at its end. No request of a program failed for it.

| The exit asks | What happened |
| --- | --- |
| A program stores and reads through a seat | rclone stored 22 files through a seat, one of 23 MB in parts. The seat and the keeping device each read them back, byte for byte, and the seat read a file that the keeping device stored. restic through the seat: `init`, `backup`, `check --read-data` and `restore` with no error, and the restored files are the ones backed up. Making a bucket was answered `403`, and the program was shown the lent bucket alone. |
| An ended seat is answered nothing | A program stored an object every second through a seat, 103 in a row. The seat was ended: the request of that second failed, and every one after it. A store and a read were each answered `403`. |
| A revoked one is refused by the storage servers | After `seats revoke`, with the phrase typed, the seat's agent is refused its certificate wherever it turns, its program hears `503`, and the seat left the list. |
| A seat that asks for everything it may not is given nothing | The tool of step 3's trials, built from the tag of 3.0.84, took a seat that the keeping device had lent, and asked. Each of the four storage servers took the four requests a seat may make and refused the eight others, in the words of step 3's trials. The keeping device refused it its status and something to start, gave it the listing of the bucket it was lent with, and answered alike, `403`, for a bucket shared with every device, one shared with nobody and one that is not there. The same tool as a device of the member that is no seat was given the listing of the bucket shared with every device. A revocation that the seat handed to the hubs was not passed on: the member's revocations were as many after it as before. |
| The seats are changed while a program stores | A start as a container makes it, `pod --seat-file`, waited for its file and was ready two seconds after the file came, and its program stored an object every second. A new seat was made and lent. The agent was stopped and started again with an empty data directory and the new seat in the file, as a cluster does when a Secret is replaced and a pod restarted, and the old seat was ended and revoked. The program was given no answer for two requests, in the two seconds without an agent, and `200` for every other: 21 before and 132 after. What the first seat stored was read through the second. The other seat's program stored on through all of it. |

No log of the run, on either side, has a bucket's name, a key, the name
of a lending or the text of a seat. The logs of the keeping device and of
the two agents on seats have no warning but the one that says a container
waits for its file.

Not tried, of step 4. Windows, on either side: the tests run there, and
no trial did. A cluster, which is step 5: the container's start was a
process on a virtual machine, with the ports a container has. More seats
than a handful.

### Step 5, with a build

On 23 and 24 December 2026, for step 5, with a build of it: the agent
with `seats show`, and the files of `agent/deploy`. The cluster was the
test cluster of the trials above, one node of Kubernetes 1.37, with
Velero 1.19.0. The network was the test network of step 4's exit, whose
hubs and four storage servers are on other machines. The keeping device
was outside the cluster: the laptop of step 4's exit, on the released
3.0.84, which the pods reached through a hub's relay and, once the paths
were made, directly. No word of a phrase and no key of the member was in
the cluster in any of the lines below but the one that says so.

| What step 5's exit asks | What happened, with the build |
| --- | --- |
| Backups, restores and upkeep | Velero's server ran on a seat from a Secret, and each pod Velero made was given the agent by the policy and a seat by the one that hands seats over. A volume of 205 files was backed up and, after its namespace was deleted, restored: content, owners, modes and a link the same. Three volumes went in one backup on three seats. Velero's upkeep of two repositories finished in both. In every pod the agent started within a second of the pod and Velero's program three to four seconds after it. Nothing was typed in any pod. |
| More pods than seats | Three pods on a pool of two: the third waited with its program not started, the log of the one that hands seats over said so, and it was handed the first seat that came free. In a restore, six pods on a pool of three. With a pool that held no seat, and Velero's time for a pod it made set to three minutes for the trial: the pod waited with its program not started, Velero called the volume `Failed` and the backup `PartiallyFailed` after the three minutes and removed the pod, and with the pool back the next backup completed. |
| A pod killed in the middle | Velero's program killed in a pod: that volume `Failed`, the backup `PartiallyFailed` after 70 s, the next one whole. The agent killed in a pod: it started again in the pod on its seat, and the backup completed. The pod deleted by force: its seat went to the next pod, and Velero went on waiting for the pod until its server and node agent were started again, which is Velero's own. |
| The keeping device killed in the middle | Killed for 45 s while a pod sent a volume's files, and started again: that backup completed, and so did the next. A longer absence was tried with the chart's pod, below. With the keeping device away Velero did not get on with its own uninstall, which deletes what a restore left in the bucket: it got past that when the device was back. |
| The one that hands seats over restarted in the middle | Deleted while two pods held seats and a third waited. Its next pod asked each of the three which device it was, handed out nothing until they had answered, and gave the third the seat that came free. The pods were asked every two seconds which device they were: no two living pods were ever the same one. |
| The seats changed between two backups, and the old Secret tried after | New seats were lent and the old ones ended, with no phrase; the two Secrets were replaced and Velero's server restarted. The one that hands seats over read the new pool by itself, and the next backup stored through a new seat. An agent started with the old Secret never said that it was ready: the keeping device answered it nothing. After `seats revoke --seat-file`, with the phrase typed on the keeping device, the hubs refused its certificate. |
| The whole cluster lost and brought back with its volumes' files, the phrase not typed | The cluster's whole state and every volume were removed and an empty cluster started on the same machine. Velero was installed with the files and with seats that the keeping device lent that minute, and listed its backups 73 s after. The last backup of the whole cluster was restored in 19 minutes, six volumes through a pool of three seats: the six volumes were the same as recorded before the loss in content, owners and modes (303 MB in some 4,200 files), and a backup was stored after. Nothing was taken over. Of the 19 minutes, most went to 3,100 files of a few bytes each, which Velero asks for one by one. |
| The chart with a seat in the phrase's place | The pod took its seat from the Secret and made its first backup by itself. The pod was deleted: the next one, with an empty folder, was the same seat on the same snapshots. The namespace was deleted with its volume and brought back with a seat and no phrase, with nothing taken over: the 206 files the same, 39 s after the namespace was made again. With the keeping device killed, a backup was answered `503`, waited the quarter of an hour that restic tries for, and failed; a pod made meanwhile was not ready and said why, and went on by itself when the keeping device was back. restic killed in the middle of a backup, and the pod deleted by force in the middle of one: the next backup stored what was missing each time. |
| The keeping device in the cluster | The one line of this table with the phrase in the cluster. Velero's pod made a device of the member from the phrase in a Secret, with `--seats 16`, and made the bucket; the Secret was deleted. A pool of four seats was lent from the pod into a Secret without touching a file. A backup of two namespaces with four volumes completed, on up to three pods at once; a namespace was deleted with its three volumes and restored the same; Velero's upkeep finished. The upkeep's pod names the claim of the device's volume, which Velero copies from its server's pod, and mounts it in no container. |

What the trial found, and what was changed for it:

- **A folder of a device in a backup.** A backup of Velero's own
  namespace with the files of volumes took five volumes of Velero's pods,
  the S3 key file of the server's pod among them. With Velero's label on
  every pod that carries the agent and on every claim of a device's
  volume it took none. The label is in every file now, and the policy
  adds it.
- **Two revocations at once.** A pod's agent that was handed several
  revocations as it started logged that one was not kept. Every write of
  the revocation file went through one name on its way with nothing to
  order them, in the released agent too, so one write could find the
  file of another gone and an older list could be written last. The
  writes are ordered now (`storeRevocations` in `internal/membership`),
  with a test that failed before. With a build of that, no pod's agent
  logged the warning again.
- **`kubectl` in a pod.** With `--request-timeout` it did not go by the
  pod's account. And to run a command in a pod it reads the pod first:
  the Role has `get` on pods beside `list`.
- **What Velero does when a pod it made is deleted by force.** It waits,
  for hours by its own setting, until its server and node agent are
  started again. The page says so.
- **What a restore of a whole cluster brings back of Velero's own.** The
  backup held Velero's namespace, and the restore put back Velero's
  record of an earlier restore of a volume, with no state. It did
  nothing, and later it kept `velero uninstall` from finishing until its
  finalizer was taken off by hand. The page says so. Whether leaving
  that kind out of the restore is the better way is for the exit.

No log of an agent in a pod, nor the keeping device's, has a bucket's
name, a key or the text of a seat. The log of the keeping device in
Velero's pod has one warning: a cleanup that stopped and deleted
nothing, because the storage servers' answer about the device's own root
was older than the root it had confirmed. The next run tries again.

The first run with the keeping device in the cluster stopped at its
backup: the trial's member had used its allocation up. Velero called the
backup `Failed`, and the reason it gave was the agent's own words, with
the numbers. The trial went on with more room and smaller volumes.

Not tried, of step 5. Released binaries, which are its exit. A cluster of
several nodes. A volume of many gigabytes. A pool of more than four
seats. Velero's other way of moving a volume's data, from snapshots: the
cluster's volume driver makes none. Windows nodes.

### Step 5's exit, with released binaries

On 24 December 2026, after 3.0.85 was released, with its released
binaries: the image `ghcr.io/adefilippo83/redundanet:3.0.85` in every
pod, pulled by the name the files have, and the archive for macOS on the
keeping device, checked against the signed index. The files of
`agent/deploy` were the ones of the tag. The cluster, Velero and the
network were those of the trial above, and the keeping device was the
same laptop outside the cluster, with the bucket of that trial. No word
of a phrase and no key of the member was in the cluster at any moment.

The volumes were small on purpose. The trial's member had little of its
allocation left, since what a trial deletes counts until it is purged:
twelve volumes, nine of them of 5 to 9 MB, one of 2 MB, one of 69 MB
to 106 MB and one of 229 MB in 4,100 files.

| What step 5's exit asks | What happened |
| --- | --- |
| Backups, restores and upkeep with no phrase and no member secret in the cluster | Velero was installed with the tag's files, its server on a seat from a Secret and a pool of two seats: all of it ran 34 s after Velero's own installer was started. A volume was backed up in 30 s. Its namespace was deleted with the volume and restored: 204 files, with content, owners, modes and a link the same. Three volumes went in one backup. Velero's upkeep finished for both repositories. In every pod Velero made the agent started within a second of the pod and Velero's program three to five seconds after it, and nothing was typed in any pod. |
| More pods than seats | Three pods on a pool of two: the third waited with its program not started, the log of the one that hands seats over said so, and it was handed the first seat that came free, 13 s later. A pool of six: six pods at once, each on a seat of its own. A backup of the whole cluster took twelve volumes through that pool, and a restore put twelve back through a pool of three. With a pool that held no seat, and Velero's time for a pod it made set to three minutes for the trial: the pod waited with its program not started, Velero called the volume `Failed` and the backup `PartiallyFailed` after the three minutes, and removed the pod. With Velero's own time, a pod waited 23 minutes for a seat, by a slip of the trial that left the pool empty, and stored its volume within 30 s of the pool holding seats again. |
| A pod killed in the middle | The pod deleted by force before Velero had called its volume done: Velero went on waiting for it until its server and node agent were started again, then called the backup `Failed`, and the next one was whole. Velero's program killed in a pod when the agent beside it had been handed 4 of 16 new megabytes: the volume `Failed`, the backup `PartiallyFailed` after 80 s, the next one whole. The agent killed in a pod at the same point: it started again in the pod on its seat, and that backup completed. |
| The keeping device killed in the middle | Killed for 45 s before a pod's volume was done, and started again: that backup, which was ten seconds from its end in the runs before it, completed about 20 s after the device was back. So did the next. |
| The one that hands seats over restarted in the middle | Deleted while two pods held seats and a third waited. Its next pod asked each of the three which device it was, handed out nothing until they had answered, and gave the third the seat that came free. The pods were asked every two seconds which device they were: no two living pods were ever the same one. |
| The seats changed between two backups, and the old Secret tried after | Seven new seats were lent and the three old ones ended, with no phrase; the two Secrets were replaced and Velero's server restarted. The one that hands seats over read the new pool by itself, and the two backups after it stored through new seats. An agent started with the old Secret did not say that it was ready in the 90 s it was asked: the keeping device answered it nothing. After `seats revoke --seat-file`, with the phrase typed on the keeping device, that device refused its certificate. An agent started with that Secret afterwards was refused by the hubs as well, and said that the device that keeps the bucket does not answer for it. |
| The whole cluster lost and brought back with its volumes' files, the phrase not typed | A backup of the whole cluster took twelve volumes, 397 MB in 4,777 entries, in four minutes. The cluster's whole state and every volume were removed and an empty cluster started on the same machine, twice. Each time Velero was installed with the tag's files and with seats that the keeping device lent that minute, and listed its backups 73 s and 75 s after. The second time, with the command the page has now, the restore was `Completed` in 28 minutes, twelve volumes through a pool of three seats. Every entry of every volume was as recorded before the loss, in path, kind, owner, group, mode, link and content, and so were the namespaces, their objects by name, the cluster's own objects of the trial and two custom resources. Velero counted 149 warnings, each for an object the new cluster had already, and brought back no record of an earlier restore. A backup was stored after. The phrase was not typed and nothing was taken over. The first time is below, under what the exit found. |
| The chart with a seat in the phrase's place | The chart as it ships, which starts from the image 3.0.84. The pod took its seat from the Secret and made its first backup by itself. The pod was deleted: the next one, with an empty folder, was the same seat on the same snapshots, and `restic check` read them without an error. The namespace was deleted with its volume, its Secret and the release, and brought back with a seat and no phrase, with nothing taken over: the 203 files and the link the same in content, owners and modes, and the program running 27 s after the namespace was made again. restic killed in the middle of a backup, which left a lock, and the pod deleted by force in the middle of one with `backup.keep` set: each time the next backup stored what was missing and kept what the rule says, and `restic check` found no error. Then the release was given the image 3.0.85: the same seat, a backup by itself, and `restic check` without an error. |
| Everything under "not tried" that a single node allows | Released binaries, in every line of this table. A pool of more than four seats, above. A volume of many gigabytes was not tried: the trial's member had no room for one. |

What the exit found:

- **A restore that leaves a namespace out leaves the cluster's own
  objects out too.** The restore of the whole cluster left Velero's own
  namespace out, which answers the question the build's trial left: the
  new cluster has a Velero of its own, and no record of the old one came
  back. But with a namespace left out, Velero puts back the objects that
  belong to no namespace only when it is asked to. The first restore
  ended `PartiallyFailed`, with two errors: two custom resources whose
  definition was not there, and a cluster role and its binding were
  missing too. The volumes, the namespaces and their other objects were
  whole. The same restore asked again on that cluster with
  `--include-cluster-resources=true` put them back in 18 s, and the
  cluster was lost a second time to try the command whole: that is the
  line of the table. The page gives the command with
  `--include-cluster-resources=true`.
- **A hub keeps the channel of a revoked seat that is open.** The pod
  with the old seat ran through its revocation. The keeping device
  refused its certificate from that moment, and the pod's channels to the
  two hubs, made before, were still up when it was looked at two and a
  half minutes later. A hub holds a certificate to the revocations when a
  channel is made, and closes none that is open; a device and a storage
  server close theirs. Nothing is given to a seat through a hub but a
  relay to devices that refuse it. Not changed in the release the exit
  ran with. From 3.0.86 a hub closes the channel of a device it no longer
  admits, when a revocation arrives and when it applies a new revision.
- **A kill that came late.** With volumes this small the trial's first
  kill of Velero's program came when the program was done, and killed
  nothing: it waited for Velero to say that bytes had moved. The kills
  of the program and of the agent in a pod were made again, going by
  what the agent's process had been handed, and those are the ones in
  the table.

No log of an agent in a pod, nor the keeping device's, has a bucket's
name, a key or the text of a seat, and the one that hands seats over
printed none. The keeping device's log has no warning, and neither has
the log of any agent in a pod of Velero's or of the chart. The pods
started with the old Secret logged that their bucket was not attached
and, once the seat was revoked, that the channels to the hubs were down.

Not tried, of step 5. A cluster of several nodes. A volume of many
gigabytes: the largest was 229 MB. The keeping device in the cluster with
released binaries, and the chart's pod while the keeping device is away
for longer than restic tries: both were tried with the build. Velero's
other way of moving a volume's data, from snapshots: the cluster's volume
driver makes none. Windows nodes.

### Step 6, with a build

On 24 December 2026, with a build of step 6: the agent with `seats lend
--read-only`, and `agent/deploy/pods`. The cluster, Velero and the
network were those of step 5's exit, and the keeping device was the same
laptop outside the cluster, on the build.
The volumes were small again: a few files to 28 MB.

| What was asked | What happened, with the build |
| --- | --- |
| A pod that asks with a label | A Deployment with the label, a user, the key file's place, a container of its own before its program and a volume of its own. The cluster put the agent first, the pod was handed a seat seven seconds after it was made by the one that hands seats over, which was Velero's file with the namespace changed, the container before the program saw the key file, and the program, restic, made its repository and a snapshot. The key file was the pod's user's and nobody else's. |
| A pod that cannot be given the agent | Asked of the cluster without making anything: no volume for the key file, no user, root, a label that names no bucket, a namespace that was not named. Each was refused, with its reason. A pod without the label was left as it was, in a named namespace and in another. |
| Velero and such a pod | A backup of the namespace with the files of volumes took the program's two volumes and none of the device's three, with no warning, and a pod that had a note of its own for Velero kept it. The namespace was deleted with its volume and restored: everything came back but the pool's Secret, which no backup holds, the pod waited for a seat, and three seconds after the Secret was made again it ran, with one agent in it and its volume as recorded. |
| A seat that only reads | A pod on one restored with restic before its program started, and listed and checked the repository, each with `--no-lock`. With restic's lock, and to back up and to forget, it was refused with the keeping device's words, and the bucket had as many snapshots after as before. The keeping device counted no change for that lending. |
| Velero on seats that only read | Its server and its pool. Velero itself refused a backup to a location it was told is read-only. A deleted namespace was restored, objects and volume, by pods on such seats. Then Velero's server was refused the four files it stores about a restore: the restore stayed `FinalizingPartiallyFailed`, tried again seventeen times in nine minutes, and ended `PartiallyFailed` within seconds of the server being given a seat that writes. |
| A database in a labelled pod | PostgreSQL 18.7 as its image's user, with a job that dumps it into a bucket with restic and a container before the database that fills an empty volume from the newest dump. A dump taken while four clients wrote 324,311 transactions was one moment: restored beside the database, its four tables added up to the same sum. Five jobs ran one after another on one seat of the pool. The namespace was deleted with the volume and restored by Velero, which took no volume: 26 seconds after the pool's Secret was made again the database was up, every row of four tables the same as recorded. With the keeping device off, a pod made over an empty volume waited before its first container, and the database was up 21 seconds after the device was on again. |
| An earlier agent put back | The released 3.0.85 on the keeping device, with four seats lent to read only in its book. It said that it does not read the book, lent nothing and answered no pod, the one on a seat that writes included. The file was the same after, byte for byte, and with the build back both pods were answered. |

**The drill.** Somebody who has taken the cluster, with Velero on seats
that write. The bucket held 1,027 keys and 1.3 GB, the backups of the
trials before.

| | |
| --- | --- |
| The attacker | One seat of the pool, copied from the Secret to another machine, which ran the released 3.0.85 on it and was ready ten seconds later. It listed the whole bucket, wrote other bytes over five keys, deleted all 1,027 with two requests in one second and stored three keys of its own. |
| What it was refused | Another bucket of the same keeping device, lent to other seats: answered as one that is not there, to list, read and write. Making a bucket and deleting the bucket: `403`. A setting of the bucket: `501`, there is none. |
| What the owner saw | Velero's location `Unavailable` a minute later. `s3 status` on the keeping device: 1,035 changes under the name of the pool's lending. |
| `seats end`, for every seat the cluster held | Two seconds later the copied seat was refused its listing and a write, with `403`. |
| `seats revoke`, with the phrase | Both hubs closed the seat's channel in the second the revocation reached them, the storage servers refused its certificate, and its agent reached nobody: a request to it was answered `503` after 45 seconds. |
| `s3 set-back`, to the last state kept before the attack | One second. The bucket had 1,012 keys and 1.3 GB again. |
| The cluster again | New seats, lent that minute, in the two Secrets: Velero's location was `Available` eight seconds after the Secrets were replaced, and it listed its backups. A namespace of three volumes was deleted and restored from a backup made before the attack: `Completed`, and all 150 entries of the volumes, 132 files, the same as recorded before the attack in content, owners and modes. |
| What was lost | The fifteen keys stored in the hour of the attack, before it, among them a backup stored 16 minutes earlier. The bucket keeps the last state of each hour, and that hour's was the attacker's. |

What the trials found.

- **A revoked seat does not fail, it waits.** A seat that is ended is
  refused at once, and its program fails. Once it is revoked too, its
  agent reaches neither the keeping device nor a hub, and tells its
  program `503`, which a program tries again. An upkeep job of Velero's
  ran on a seat that was ended and revoked under it, and went on for 45
  minutes. Velero's server waited for it, and meanwhile set up no
  repository for a namespace that was new: that namespace's backup
  failed in part. Deleting the job did not free the server, which waits
  for a job that is gone. Starting the server again did. The page says
  so now, where it tells how the seats of a cluster are changed.
- **Velero names a volume that no container of the program mounts.** The
  first form of the note named the device's folder and the key file's
  place. Velero then warned of the third volume, the empty one over the
  service account's token, at every backup. The note names all three.
- **The cluster refused the policy's first form**: a list of the agent's
  arguments made of words and of the label's value, which are of two
  kinds to it. The value is turned into a word first.
- **An hour of a bucket's history is one state.** The drill's bucket
  went back to the last state it kept before the attack, and what was
  stored since in the same hour was gone with the attack. That is the
  history as RFC 0003 made it. A state kept before the first change of a
  lending in a while, or more states of the last hour, would close it,
  and is not built.

Not tried, of step 6. Of a database: a dump of more than tens of
megabytes, its roles, a point in time between two dumps, a database
other than PostgreSQL, and one that an operator runs. An attacker who
fills the member's allocation,
or one who waits longer than the bucket's history days. A cluster of
several nodes. Released binaries: the lines above are a build's.

The refusal of `seats lend --read-only` beside an earlier agent was
added after that build, and tried with a second one. Beside the released
3.0.85 the command was refused and named the file to remove, and no seat
was lent. With the file removed it lent. When the lendings that only
read were ended, the book was version 1 again without the word in it,
and the released 3.0.85 read it.

### Step 6's exit, with released binaries

On 24 December 2026, after 3.0.86 was released, with its released
binaries: the image `ghcr.io/adefilippo83/redundanet:3.0.86` in every
pod, and the archive for macOS on the keeping device, checked against
the signed index. The files of `agent/deploy` were the ones of the tag.
They name the image of 3.0.85: the trials ran them with the image of
3.0.86, and the labelled pod once more with the image the files name.
The cluster, Velero and the network were those of the trial above, and
the keeping device was the same laptop outside the cluster. The volumes
were small again: a few files to 9 MB each.

| What step 6's exit asks | What happened, with released binaries |
| --- | --- |
| A pod that asks with a label | The Deployment of the trial above. The cluster put the agent first, the pod was handed a seat six seconds after it was made by the one that hands seats over, the container before the program saw the key file, which was the pod's user's alone, and the program, restic, saved a snapshot. With the image the files name, 3.0.85, the same. |
| A pod that cannot be given the agent | Asked of the cluster without making anything: no volume for the key file, no user, root, a label that names no bucket, a namespace that was not named. Each was refused, with its reason. A pod without the label was left as it was, in a named namespace and in another, and a pod with a note of its own for Velero kept it. |
| Velero and such a pod | A backup of the namespace with the files of volumes took the program's two volumes and none of the device's three, with no warning. The namespace was deleted with its volume and restored: `Completed`, everything came back but the pool's Secret, which no backup holds, the pod waited for a seat, and five seconds after the Secret was made again it ran, with one agent in it. The ten entries of its volume were as recorded before, in content, owners and modes, a file made by hand among them. |
| A seat that only reads | A pod on one restored with restic before its program started, and listed and checked the repository, each with `--no-lock`. With restic's lock, to back up, and to forget and prune, it was refused with the keeping device's words, and the bucket had as many snapshots after as before. The keeping device counted no change for that lending. |
| Lending to read only beside an earlier agent | With the released 3.0.85 kept beside the keeping device's agent, `seats lend --read-only` was refused and named the file to remove: no seat was lent, no file was written and the book stayed version 1. A lending that writes was made beside the same file. With the file removed the seat was lent to read only, and the book was version 2. |
| Velero on seats that only read | Its server and its pool. Velero itself refused a backup to a location it was told is read-only. A deleted namespace was restored, objects and both volumes, by pods on such seats. Then Velero's server was refused the four files it stores about a restore: the restore stayed `FinalizingPartiallyFailed`, tried again seventeen times in nine minutes, and ended `PartiallyFailed` eight seconds after Velero was given seats that write. |
| A database in a labelled pod | PostgreSQL 18.7 as its image's user, on a bucket that was empty. A dump taken while four clients wrote was one moment: 93,092 transactions were made while it ran, and restored beside the database its four tables added up to the same sum. Five jobs ran one after another on one seat of the pool. The namespace was deleted with the database's volume and restored by Velero: 27 seconds after the pool's Secret was made again the database was ready, filled from the newest dump, and its four tables were the same as recorded, row for row. The password of before opened it over the network, and no password was refused. With the keeping device away, the pod and its volume were deleted and the pod made again: it waited, with nothing started and the volume empty, and half a minute after the keeping device was back the database was there, the same again. |
| An earlier agent put back | The released 3.0.85 on the keeping device, with five seats lent to read only in its book. It said that the book is not the file it writes, lent nothing when asked, and answered no pod, the one on a seat that writes included. The file was the same after, byte for byte, and with the released 3.0.86 back both pods were answered. When the lendings that only read were ended the book was version 1 again without the word in it, and the released 3.0.85 read it. |

**The drill, again.** Somebody who has taken the cluster, with Velero on
seats that write. The bucket held 1,135 keys and 1.3 GB.

| | |
| --- | --- |
| The attacker | One seat of the pool, taken out of the cluster's Secret and run outside the cluster with the released 3.0.86, as an agent of its own: ready within ten seconds. It listed the whole bucket, wrote other bytes over five keys, deleted all 1,135 with two requests in four seconds and stored three keys of its own. Fifteen seconds, all of it. |
| What it was refused | Another bucket of the same keeping device, lent to other seats: answered as one that is not there, to list, read and write. Making a bucket and deleting the bucket: `403`. A setting of the bucket: `501`, there is none. |
| What the owner saw | Velero's location `Unavailable` within ten seconds. `s3 status` on the keeping device: 1,166 changes under the name of the pool's lending, 1,143 of them the attacker's. |
| `seats end`, for every seat the cluster held | Two seconds later the copied seat was refused its listing and a write, with `403`. |
| `seats revoke`, with the phrase | Both hubs closed the channel of the copied seat, and of the server's, in the second the revocation reached them, and refused its certificate after. Its agent had no path to any device: a request to it was answered `503` after 40 seconds. |
| `s3 set-back`, to the last state kept before the attack | One second. The bucket had 1,113 keys and 1.3 GB again. |
| The cluster again | New seats, lent that minute, in the two Secrets: Velero's location was `Available` seven seconds after the Secrets were replaced, and it listed its backups. A namespace of three volumes was deleted and restored from a backup made before the attack: `Completed`, and all 150 entries of the volumes, 132 files, the same as recorded before the attack in content, owners and modes. |
| What was lost | The 22 keys stored in the hour of the attack, before it: a backup that Velero had called `Completed` thirteen seconds before the attacker's agent was started. Velero no longer listed it. |

What the exit found.

- **Nothing that the build's trials had not found.** Every line went as
  it did with the build. The hour of a bucket's history is the same
  limit as before, and is in "Limits".
- **The files name the image of the release before.** A pod's agent on a
  seat does the same in 3.0.85 and in 3.0.86, since what step 6 added is
  held by the keeping device alone, and the labelled pod ran on both.
  The files are as they were.
- **The earlier agent is looked for beside the agent that runs.** It is
  the agent that writes the book, so a file beside the command that
  asks, in another folder, holds nothing back. The first try of the
  trial put the file there and lent a seat, which was ended.

No log of an agent in a pod, nor the keeping device's, had a bucket's
name, a key or the text of a seat, and the keeping device's log had no
warning.

Not tried, of step 6, still. Of a database: a dump of more than tens of
megabytes, its roles, a point in time between two dumps, a database
other than PostgreSQL, and one that an operator runs. An attacker who
fills the member's allocation, or one who waits longer than the bucket's
history days, and an attacker's agent on another network than the
keeping device's. A cluster of several nodes.

### A state before a removal, with a build

On 24 December 2026, for the finding of step 6's drill: an hour of a
bucket's history was one state, and a backup stored seconds before a
bucket was emptied was in none. The keeping device ran a build of 3.0.88;
the attacker's agent was the released 3.0.86 and the pods ran the image
of 3.0.86. The cluster, Velero and the network were those of the trials
above. Nothing in a seat, in a pod or in the cluster's files changed:
the states are the keeping device's.

**What is built.** Before a key is deleted or given other content, the
keeping device folds the bucket and makes an entry of what it holds, a
snapshot of the same tree in a hidden set of its own, `s3:.before.NAME`.
`s3 history` lists it, and `s3 set-back` and `s3 copy` take it.

- A key that holds something no entry has, because it was stored since
  the last one or the last one is older than an hour, is never taken
  away without one. The request waits for the fold. No count and no time
  leaves that fold out, and a removal whose entry cannot be made is
  answered `503 SlowDown` and not made.
- A key the last entry holds, while other keys were stored since, has an
  entry made for five such requests in a row and then for one every ten
  seconds. That entry is the bucket as it was the moment before, and a
  bucket can go without it: what was stored in between is in an entry
  before it is taken away in its turn. So writing over many keys does
  not cost a fold for each.
- With nothing stored since the last entry, none is made. Emptying a
  bucket costs one.
- Every entry is kept for two hours, then the first of each hour for a
  day and the first of each day for the history days (from 3.0.89 for a
  day and then the first of each day: "Every entry for a day", below).
  The first, where
  the bucket's own states keep the last: nothing that comes later in the
  hour takes the place of the entry made before it began.

An agent before this one makes no entry and lists none. The set's name
is no bucket's to it, so it leaves the entries it finds as they are.

**Two designs that failed the drill.** Both limited every entry by time,
and both times the cluster's own program fell into the gap.

| | What it did | How the drill ended |
| --- | --- | --- |
| First | A state before a removal when the bucket's newest state was a minute old or older, and the first and the last state of each minute kept for an hour. | Velero's upkeep deleted a key 47 seconds before the backup was complete, which made that minute's state. The attack came a second after the backup, inside the minute: the backup's 22 keys were in no state. |
| Second | An entry in a set of its own whenever something was stored since the last, five at once and then one a minute. | Velero took keys of its own away five times in 20 seconds during its backup. The five were used, the backup stored nine more keys, and the attack a second later had no entry. |

A rate is a gap, whoever uses it up, and an attacker who knows it can
use it up on purpose. What is built has no rate on the entry that keeps
content from being lost. The count that is left limits only entries a
bucket can go without.

**The drill, a third time.** The bucket held 1,126 keys and 1.3 GB.

| | |
| --- | --- |
| The backup | Velero backed up a namespace of two volumes in half a minute, and called it `Completed`. It deleted or wrote over keys of its own six times as it went: six entries, each a wait of about 1.2 seconds for the one request. The last has all 1,148 keys. |
| The attacker | A seat lent for the drill under a lending of its own, run outside the cluster with the released 3.0.86. It was not copied out of the cluster's Secret this time: what a copied seat does was tried twice above. Two seconds after the backup was complete it wrote other bytes over five keys, in six seconds since each waited for an entry, deleted all 1,148 keys with two requests in four seconds, and stored three keys of its own. |
| What the bucket had | The entry the attacker's first change made: the bucket as Velero left it, 1,148 keys. One from two and a half seconds before, which Velero's own last write made: copies of the bucket at the two differed in one key of Velero's. And five that the attacker's next changes made: four before its other overwrites, each with all 1,148 keys and the attacker's bytes in one to four of them, and one in the deleting, with 1,144 keys, before the first key was taken away whose content no entry held, which was the attacker's own. |
| `seats end` | 36 seconds after the attack began. The seat was refused its listing with `403`. |
| `s3 set-back`, to the entry before Velero's last write | Two seconds. The bucket had 1,148 keys and 1.3 GB again. The entry after it, the attacker's first change's, was the one to take, and was taken for one of the attacker's. |
| The cluster again | Velero listed the backup. The namespace was deleted and restored from it: `Completed`, and the 13 entries of its volume were the same as recorded before the backup in content, owners and modes, a file written just before the backup among them. |
| What was lost | Nothing that was stored: the entry of the attacker's first change has every key as Velero left it. The bucket itself went back one write of Velero's further, and Velero restored from that. |

What it found.

- **A program's own removals are many.** Velero deletes and writes over
  keys of its own during a backup, several in seconds. Each costs it a fold,
  about 1.2 seconds on this bucket. The backup took half a minute with
  them, as it did without.
- **A removal waits for a fold that is at work.** Before this, a fold
  wrote its listings beside every change. A change that takes a key away
  now waits for it, and then for its own.
- **The history does not say who.** Seven entries were made in ten
  seconds, six of them with 1,148 keys: Velero's, the one of the
  attacker's first change, which is the bucket as it was, and the
  attacker's. In the trial the one before the right one was taken. The
  owner goes by the time of the first change that was not theirs, and an
  entry of that time or before it. An entry that said which lending's
  change made it would settle that, and is not built.
- **The entries count.** A program that stores a key and deletes it at
  once, time and again, has an entry made each time and is slowed to
  about one such pair a second; all of them stay in the device's index
  for two hours.

No log of the keeping device had a bucket's name, a key or the text of a
seat.

Not tried. The two hours after which the entries are thinned, and the
first of an hour and of a day: the tests hold them, and no cluster ran
that long. A bucket of many more keys, where a fold takes longer. restic,
which makes one entry in a run when it takes its lock off. A seat copied
out of the Secret, with this build. Released binaries: these lines are a
build's.

### Every entry for a day

On 25 December 2026, for 3.0.89. With the entries thinned after two
hours, an attack that was seen the next morning cost the hour it began
in. Every entry is now kept for a day after the removal that went by it
(`beforeAll`, 25 hours after it was made), and then the first of each
day for the history days. Nothing else changed: no format, and when an
entry is made is as it was.

- **It is a time and no count.** A count of entries is one that
  whoever empties a bucket can reach by storing and deleting in it, and
  so push out the entry made before they began. No number of entries
  drops one within its day (`TestEveryStateBeforeARemovalForADay`).
- **What it costs is the device's index.** An entry is a line of about
  260 bytes in it, and the index is stored whole at every fold. A
  replaced index counts against the allocation as deleted data does,
  for 37 to 44 days.
- **restic**, through the interface in a test with a moved clock, two
  weeks of it: 3 entries a day on a daily schedule and 26 on an hourly
  one, and under a megabyte of index written a day with every entry
  kept for a day.
- **Velero with the files of volumes**, on the test cluster for three
  hours on an hourly schedule: about 30 entries in a backup of 14
  volumes and 16 in a run of its upkeep, and about one fold an entry.
  Multiplied to a day that is 720 to 1,100 entries. A test that took
  keys away that often for three days, with a moved clock, wrote 144
  to 333 MB of index a day with 754 to 1,154 entries held: 5 to 15 GB
  of the allocation at any time. With two hours it wrote 21 to 41 MB a
  day, an eighth. The cost grows with the square of the entries a day:
  on a daily schedule it is a megabyte or two a day.
- **Why not the history days.** Seven days of every entry is seven
  times that again, and the history days go to 3,650.

Not tried: a cluster for a day, so the figures of an hourly schedule
are three hours multiplied; the day itself, which the tests hold. An
index that is not stored whole at every fold would take the cost away,
and is a change of format: not built.

## What binds the design

Read in the released agent of the day (3.0.81), or measured in the trials.
These were the ground the design stood on, and they are left as they were
read. What was built from them changed four: a certificate now says what a
device is by its roles; a seat and a storage node paired without the key
keep no member secret; such a device may not delete or list the member's
objects, publish a root, or see and start anything on the member's other
devices; and `pod --phrase-file` waits for a file that is not there.

| Fact | What it means here |
| --- | --- |
| A device's certificate is signed with the member's signing key. That key is made from the twelve words and is on no device. The certificate has no end: it ends by a revocation, which the member signs with the phrase too (`device revoke`). A running agent hands the revocation to every storage server and hub at once, and the manifest carries it for the record. A device keeps at most 256 revocations of one member (`internal/identity`, `internal/membership`). | Only the phrase makes a device, and only the phrase ends one. A device made for an hour is a device until somebody types the twelve words for it, and a member cannot end devices without number. |
| What a device keeps is its key, the member secret and its certificate (`identity.State`). The member secret is made from the twelve words and is the same on every device. | Every device of a member reads everything of that member. |
| A storage server gives a share to any member's device that asks for it by its index, since repair needs that (`get` in `internal/shareproto`). | What keeps a member's backups closed is the member secret alone. A copy of it opens them for good, and revoking the device it was on changes nothing. |
| The member secret is used for two things: the key of the roots, and the secret from which the key of every object is made (`internal/engine`, `internal/object`). | A device that reads no root and makes its objects' keys another way has no use for it. Measured: "A device without the member secret", above. |
| Any device of a member may ask a storage server to delete an object of the member and to list them all, may publish a root, and may see and start things on the member's other devices (`delete`, `list` and `putRoot` in `internal/shareproto`, `redundanet open`). | A device without the member secret is not small yet. Its certificate has to say what it is, and every storage server, hub and device has to hold it to that. |
| A certificate with a role that an agent does not know is refused whole, and so is an object whose descriptor has a version it does not know (`Certificate.check`, `Descriptor.check`). | A new role and a new kind of object are refused by every agent from before, and are never taken for the old kind. |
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
outside the cluster                   in the cluster
  agent K                               program --S3, loopback--> agent A
  keeps the bucket,                                               a seat:
  the member secret,  <-- questions, changes of its buckets --    no key
  the seats                                                         |
     ^                                                              |
     | root                                         encrypted bytes |
     v                                                              v
  ----------------------- storage servers -----------------------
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
later. It is three things: a device key, a certificate that the member's
signing key signed and whose one role is `seat`, and the key of the device
that made it, which keeps its buckets. The member secret is not among
them. The device that keeps the buckets keeps the seats too, in its data
directory, in a file that is read strictly.

**What a seat may do** is a short list. Every storage server, hub and
device holds it to the list by the role in its certificate:

- reach other devices through the hubs, as any device does;
- on a storage server: store a share of an object that it signed itself,
  and read a share of an object of its member or ask whether one is
  there;
- ask the device that made it about the buckets it was lent for, with the
  questions of RFC 0004.

Everything else is refused to it.

- A storage server takes from a seat no request to delete and none to
  bring back, no root and no revocation. It gives it no list of the
  member's objects, no root and no count of what the member holds. It
  takes from it no share of an object another device signed, and tells it
  nothing of another member's object. A delete request or a root that a
  seat signed is refused, whoever brings it.
- A device of the member gives a seat no status and starts nothing for it
  (`redundanet open`).
- The device that made it answers it for the buckets lent with it and for
  no other. A bucket shared with "every device" is not shared with a seat.
  It answers for any other bucket as for one that is not there.
- A hub connects a seat and relays for it. It takes from it no report, no
  statement, no revocation and no word of a task, and its page does not
  list it.

A seat's certificate has that one role: a certificate that names `seat`
beside another role is no certificate.

**What it writes.** A seat encrypts an object and sends the shares to the
storage servers itself, as an attached device does today. The object's key
is made from a secret of the seat's own, which comes from its device key,
so that the same bytes stored twice by one seat are one object. The object
says so: its descriptor has version 2, "the key is the writing device's
own". The capability goes to the keeping device with the change, as today.

**What it reads.** It asks the keeping device for an object's entry and
reads the shares itself. Every block is held to the signed share roots,
the whole ciphertext to its hash, and every segment opens only with the
object's key, as today. The one check a seat does not make is the last:
that the plaintext gives the object's key under the member's secret. It
has no such secret. Nobody makes that check for an object of version 2,
whose key came from no secret of the member.

**What its agent does not do.** It keeps no bucket and no backup, writes
no root, runs no cleanup and no restore test, answers none of the member's
devices and is no storage node. The commands of those things say that a
seat keeps nothing.

**`--s3-attach BUCKET` on a seat** attaches to the device that made the
seat. No root is read and nothing is searched. The attachment follows no
take-over: after one, the new keeping device lends new seats.

Seats are made with the phrase, and only then:

- `redundanet seats make N`, which asks for the phrase as `device pair`
  does;
- `redundanet pod --phrase-file FILE --seats N`, for a keeping device that
  runs in a cluster: at a start where the phrase file is there, the device
  makes its own identity if it has none, and then seats until it has N.

A seat is used by one device at a time. A device that takes a seat starts
with an empty data directory each time, and makes its S3 key pair anew.
The agent already runs so: a device that lost its data directory reads
what it needs from the network, and a seat needs nothing from it.

### Lending, ending and taking

| Command | What it does |
| --- | --- |
| `redundanet seats make N` | With the phrase typed: makes seats until this device has N that are free. With the phrase there, it also revokes the seats that were ended. |
| `redundanet seats` | The seats: free, lent or ended; to which name, since when, for which buckets. |
| `redundanet seats lend NAME --bucket BUCKET` | Writes the text of a free seat to its output, or with `--out FILE` to a file for its owner alone, notes NAME beside it and shares the bucket with it. `--bucket` again for another bucket, `--count N` for N seats under one name, a line each. The same NAME again writes the same seats. When too few are free it says so and ends with an error. |
| `redundanet seats end NAME` | The seats lent to NAME are answered nothing from that moment, and are never lent again. They wait for the phrase to be revoked. |
| `redundanet seats revoke` | With the phrase typed: signs a revocation for every seat that was ended and hands them to the storage servers and hubs, as `device revoke` does. With `--seat-file FILE`, for the seats in a file: those of a keeping device that is lost. |
| `redundanet identity take` | On the new device: reads a seat from its input and makes it this device's identity. It writes over none. |
| `redundanet pod --seat-file FILE` | At a start where the device has no identity: takes the seat in FILE. While the file is not there it waits, as with `--phrase-file`. |

The agent of the new device was waiting for an identity and goes on with
it at once.

The text of a seat is what makes a device be that seat. It is written to
the output of `seats lend`, and read from the input of `identity take` or
from the file `--seat-file` names. It is never an argument and never in a
log. The log of the keeping device says that seats were lent or ended,
with each seat's short device name.

Whoever may run the keeping device's commands may lend its seats: on a
machine its user, in a cluster whoever may run a command in its
container. That is already whoever may read its S3 key pair.

A lending is not changed. Other buckets are another name, and the seats
of a name are ended together. A bucket that is deleted is lent no longer:
the keeping device forgets its lendings and its sharing in its files
before the bucket goes, and when it cannot, the bucket stays and the
request is answered `503`. A bucket made again under the name is not the
seat's.

**A lending that only reads** (step 6, from 3.0.86): `seats lend NAME
--bucket BUCKET --read-only`, for what only restores. Its seats are
answered what any seat is when they list and read, and are refused every
change: a write, a delete, an upload in parts. Three things follow from
where the word is kept.

- *It is the keeping device's word.* The seat's text, its certificate and
  the question it asks are what they were. None of them says that a seat
  only reads, and a device on such a seat finds out when its program
  first writes, by `403 AccessDenied`. So nothing a seat holds, and
  nothing a cluster can change, makes it more than it was lent as. The
  keeping device asks its book once for each question, and the book
  answers both things at once: lent with this bucket, and how.
- *What is a read is a list.* The entry of a key, a page of a listing
  and the state of an upload in parts are reads. Every other question is
  a change, and so is a kind of question that does not exist yet.
- *An earlier agent never takes it for a seat that writes.* The book of
  seats has version 2 while a lending in it only reads, and is version 1,
  byte for byte, when none does. An agent from before 3.0.86 does not
  read version 2, and then lends nothing and answers no seat at all. The
  command asks for such a lending by a request of its own on the local
  API, which an earlier agent does not know: a word added to the request
  that lends would have been left unread by it, and the seats lent to
  write.

A name is lent one way or the other, since a lending is not changed. To
turn seats that write into seats that read, other seats are lent under
another name and these are ended.

### Changing what a cluster holds

What a cluster holds is seats, and seats are changed without the phrase
for as long as free ones are left:

```
redundanet seats lend january --bucket velero --count 9   # on the keeping device
# the cluster's Secrets are replaced with what that wrote, its pods restarted
redundanet seats end december
```

From `seats end` on, the old seats are answered nothing. A copy of the old
Secret opens nothing and learns nothing new, and held no key to begin
with. What it can still do, until the phrase is next typed and the seats
are revoked, is store: "Limits", below.

A change after somebody read the Secret, and a change by the calendar, are
the same three lines.

### In a cluster

A Secret or two, and two files beside the agent's. Nothing in the agent
is about a cluster.

**A pod that stays**, such as Velero's server or the pod of the chart
`redundanet-backup`: a Secret with one seat, mounted as a file, and the
agent started with `--seat-file`, `--s3`, `--s3-credentials` and
`--s3-attach`. The device's volume can be an empty one that ends with the
pod: at each start the agent takes the seat that is in the Secret then.

**The pods that come and go**, such as the ones Velero makes for a volume:
a Secret with a number of seats, the pool, which no pod mounts, and the
two files.

*The policy.* A MutatingAdmissionPolicy and its binding, for one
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

*The one that hands seats over.* One small pod with a script, and a Role
in the namespace that lets it read the pool's Secret, read pods and run
a command in them. As built in step 5 it is a shell from one image, with
`kubectl` and the agent taken out of their own images and mounted as
volumes, which a cluster of 1.36 does: the `kubectl` image has no shell
of its own. It looks again and again:

- which device each line of the pool is, it asks the agent (`redundanet
  seats show`, which takes none and is new with step 5);
- to a labelled pod whose agent runs and that it gave no seat, it gives
  the first seat of the pool that no pod runs on, piped into `identity
  take` in that pod.

Which pod runs on which seat it keeps in its own memory, and not by
asking every pod at every look, as the first design had it: a command
run in every pod every two seconds is much to ask of a cluster. A new
pod of it knows nothing, so it asks each labelled pod that was there
before it which device it is (`identity show`), and hands out nothing
until each has answered, has ended or is gone. The pool and the
cluster's pods are still the whole state, and a restart of it loses
nothing. Only one of it runs.

A seat is free again only when the pod that was it has ended or is gone,
by the cluster's word. A pod on a node that does not answer is not gone,
and keeps its seat.

*No folder of a device in a backup.* Velero backs up the files of every
volume a pod's containers mount, and the pods these files make are pods
like any other: in step 5's trial a backup of Velero's own namespace took
the S3 key file of Velero's pod. So every pod that carries the agent,
and every claim of a device's volume, has Velero's label
`velero.io/exclude-from-backup`, and the policy adds it to the pods it
changes.

### Any pod with a label

Step 5 gave the agent to the pods Velero makes. Step 6 gives it to any
pod that asks (`agent/deploy/pods`, from 3.0.86), with the same three
parts: a policy by which the cluster changes a pod as it is made, a pool
of seats in a Secret, and the one that hands them over, which is step 5's
unchanged, in the pod's namespace.

A pod asks with the label `redundanet.com/bucket`, whose value is the
bucket. It says which user it runs as, and it has an empty volume named
`redundanet-s3` that its program mounts. What was decided:

- *The agent is the first container of the pod*, before the ones the pod
  runs ahead of its program. Each of those starts when the agent has its
  seat and the bucket, so a container that restores before the program
  starts can read from S3.
- *The agent runs as the pod's user*, and the policy gives it none. The
  S3 key file is for its owner alone, and a policy for any pod cannot
  know a number, as Velero's patch knows the user of Velero's image. So
  the pod has to say one, and root is refused.
- *A pod that asks and cannot be given the agent is refused.* A policy
  that changes pods says nothing of a pod it does not match: the pod
  would start, and its program would find no S3 address. So a second
  policy refuses a pod that carries the label and has no agent, and says
  what is missing: the volume, the user, a namespace that was not named,
  or a label that names no bucket.
- *The namespaces are named*, by the label `redundanet.com/seats=on`,
  and a pool is its namespace's. Every pod of the namespace that carries
  the label is handed a seat of that pool, whatever bucket its label
  names: the namespace is the line, as it is for a Secret.
- *The pod is not left out of Velero's backups.* It is a program's own,
  and its volumes are what a backup is for. The policy names the volumes
  of the device to Velero on the pod instead
  (`backup.velero.io/backup-volumes-excludes`: the device's folder, the
  empty volume over the service account's token, and the place of the
  key file), and keeps a note of that kind the pod already had. That is
  the one pod with an agent that does not carry Velero's label.

### Where the keeping device is

**Outside the cluster**, on a machine of the member's that is on: a
storage node, which a member that stores has already, or any machine with
an agent. That is the way the page gives a cluster of an organisation.
The cluster then holds seats and nothing else: no words, no member secret,
no key that opens anything. What the cluster stores waits when that
machine is away, as RFC 0004 says of any attached device.

**Inside the cluster**, as `docs/kubernetes.md` has it today: the agent
beside Velero's server, or the chart's pod, is a whole device, from the
phrase or a pairing, and keeps its own bucket. It is the simple way, for
a cluster at home. Its volume holds the member secret, so the cluster is
then a member of its own, as the page says today. Such a device lends
seats to the pods that come and go as one outside would.

### When the keeping device is lost, and when the cluster is

**The keeping device is lost.** A person brings it back, as today: a new
device from the phrase, the bucket taken over, new seats made and lent,
the cluster's Secrets replaced. The seats the lost device made were on its
volume. The cluster's old Secrets still name them: `seats revoke
--seat-file FILE` revokes the seats a file holds.

**The cluster is lost and the keeping device is outside it.** Nothing is
taken over and the phrase is not needed. A new cluster is given seats, the
ones it had or new ones, and reads its bucket.

### What is shown, and what is not

`redundanet seats` and `s3 status` show seats and attachments on the
device itself. The log carries counts, codes and short device names, and
no bucket name, no key and nothing of a seat. A hub's page does not list
a seat.

## With Velero

What a person does once, with the keeping device outside the cluster:

1. On the keeping device: `s3 make velero`, `seats make 16` with the
   phrase typed, and `seats lend NAME --bucket velero --count 9`: a seat
   for Velero's server and eight for the pods it makes.
2. Two Secrets in Velero's namespace: the server's seat, and the pool.
3. Velero is installed with its node agent. The patch of its server has
   `--seat-file` and `--s3-attach velero` where it has `--phrase-file`
   today, and no claim for the device. The node agent is patched with the
   place of the key file, as the server is.
4. The policy and the one that hands seats over are applied.

After that a backup with the files of volumes, a restore and the upkeep
make their own pods, and each gets its agent, its seat and the bucket. No
word of the phrase and no key of the member was in the cluster.

## Older agents, and the order of release

Two things are new to every agent: the role `seat` in a certificate, and
version 2 of an object's descriptor. Neither changes the form of a signed
record. A role is a word in a list that is there, and the version is a
number in a field that is there.

An agent from before refuses both whole, so nothing of a seat is taken
for the old kind. A storage server or a hub from before refuses a seat's
connection. A device from before does not read an object a seat wrote,
and says that it does not know the version.

So who reads comes first, as with the listings of RFC 0003:

1. A release in which every agent knows the role, holds a seat to its
   list, and reads version 2. Nothing makes a seat yet.
2. When the storage servers and hubs of a network run it, a release in
   which seats are made, lent and taken.

A seat stores only on storage servers that know it. While too few of them
do, what its program stores is refused with `503`, and the agent's log
says why. `seats lend` refuses while the earlier agent that the updater
keeps beside this one does not read version 2: a way back to it would
leave the keeping device unable to read what its seats wrote.

A lending that only reads (step 6) is new to the keeping device alone:
no storage server, hub or other device learns of it. Its one question is
what an earlier agent on that same device does with the book. It does
not read a book of version 2, so it lends nothing and answers no seat,
the ones lent to write included, until the newer agent is back; the
updater goes back to the earlier agent by itself when a new one does not
start well. So `seats lend --read-only` refuses while the earlier agent
kept beside this one is before 3.0.86, and names the file to remove. A
device that lends no seat to read only keeps a book that every agent
since 3.0.84 reads.

Step 2 of this document needs none of this, and nothing it does changes.

## Limits, said plainly

- **No seat without the keeping device.** It is the bucket's single place
  already (RFC 0004), and now the seats' too. With the keeping device
  outside the cluster, what the cluster stores and reads waits while that
  machine is away or cannot be reached.
- **A seat that is lent reads its buckets.** Whoever holds it then reads
  everything in the buckets lent with it, writes to them and deletes in
  them. What was deleted is kept for the bucket's history days, and by the
  two-phase deletion after them.
- **What was read, was read.** Ending a seat takes nothing back. Whoever
  used it while it was lent learned the keys of the objects they asked
  for, and those objects stay open to them wherever they can still get the
  shares. Nothing stored is encrypted again.
- **A seat can stand in an object's way.** Under the index of an object
  it read, it can store other bytes on a storage server that holds no
  share of that object yet, and a share of the object is then refused
  there. It changes and removes no share that is held. A device with the
  member secret can do as much today.
- **A seat that was ended can still store, until it is revoked.** Its
  certificate is good until the phrase is typed. It is answered nothing
  and reads nothing new, but a storage server takes its shares, and they
  count against the member's allocation until a cleanup removes them.
- **Ending seats for good takes the phrase, and has a bound.** A device
  keeps at most 256 revocations of one member. Seats that pods take in
  turn are not ended. The seats of a cluster's Secrets are, at every
  change.
- **The keeping device holds the member secret.** Outside the cluster,
  that is one more machine of yours that holds it. Inside, it is the
  cluster.
- **The seats are at rest** on the keeping device's volume, in the clear
  for the file's owner, and in the cluster's Secrets. Whoever reads a
  Secret holds its seats. The keeping device knows them all: it made them.
- **The seats are a number.** A pod that finds none free waits, and its
  program does not start. Velero waits only so long for a pod it made to
  be ready, by a setting of its own.
- **Two seats that store the same bytes store two objects.** Each makes
  keys of its own. The tools that store to S3 keep one copy of what
  repeats already.
- **A network must know seats first**: its storage servers and its hubs,
  and the member's devices that read the bucket.
- **The one that hands seats over reads the pool and runs commands in the
  pods of its namespace, and may delete a pod of it.** It is given that
  namespace and no other. It deletes one kind of pod: one that will not
  start again and that the cluster does not call ended, which would keep
  its seat for good.
- **Whoever may make a pod in that namespace is given a seat.** A pod
  that carries the label gets one, whoever made it. The namespace is the
  line, as it is for a Secret.
- **A seat on its way passes through the cluster's own servers**, as a
  Secret does.
- **A device that is no seat and attaches by the name alone waits after a
  take-over.** While the lost device's root still names the bucket it
  waits the probe's ten seconds: 12 seconds from the agent's start in the
  trial. A seat names its device and does not wait.
- **The policy needs Kubernetes 1.36, and so does the one that hands
  seats over**, which takes two programs from their images as volumes.
  On an older cluster the agent is written into a pod's own definition,
  which is possible only for pods whose definition is yours.
- **Many small files are slow to read back.** A program that asks for
  each file by itself, as Velero's restore does, makes a request through
  the keeping device for each: about four a second in step 5's trial.
- **What needs the bucket waits with the keeping device**, and that is
  more than backups: Velero does not finish deleting a backup or a
  restore, nor its own uninstall, while that device is away.
- **With the keeping device beside Velero's server**, Velero's upkeep pod
  names that device's claim: Velero copies the volumes of its server's
  pod. No container of it mounts the claim, and on one node the upkeep
  ran. On a cluster of several nodes that pod then runs where the server
  runs, which was not tried.
- **A seat that only reads still reads, and still stores.** It reads
  everything in its buckets. What its program tries to write is on the
  storage servers before the keeping device refuses the change, where
  nothing names it, and counts against the member's allocation until a
  cleanup takes it. Such a seat can fill the allocation as any seat can.
- **A tool that writes when it reads is refused.** restic wants
  `--no-lock`. Velero restores and then does not call the restore
  complete, since it stores its own record of one in the bucket.
- **A bucket goes back to what it held the moment before a removal for
  a day, and after that to a state it kept, and no further.** From
  3.0.88 the keeping device makes an entry before a key is taken away
  ("A state before a removal, with a build"), and the entry a removal
  goes by is there for at least a day after it (an hour with 3.0.88,
  where past two hours a bucket has the first entry of each hour for a
  day). Past the day a bucket has the first entry of each day for the
  history days, beside the last state of each: what was stored after
  the one it goes back to and before an attack is lost with it. With a
  keeping device before 3.0.88 that is so from the first minute. An
  attack that nobody sees for longer than the history days has deleted
  the backups. A seat cannot change the history days, and it cannot
  drop an entry.
- **Every pod of a named namespace that carries the label is handed a
  seat of that namespace's pool**, whatever bucket its label names. A
  database's pod, which only reads its dumps, holds a seat that can
  delete them, as the job that writes them does.
- **A pod that asks with the label runs as one user that is not root**,
  and a container of it that sets another user does not read the key
  file.
- **The volume's data is many changes through one device.** RFC 0004's
  limit on the tail that the devices share is for all the pods together.
- **Windows nodes are not built for.**

## Alternatives considered

- **The phrase stays in the cluster, and every pod makes itself a
  device.** It works today, and the trial ran on it. Ten devices in half
  an hour, each for good. The twelve words are in every such pod, so
  whoever owns the cluster is the member, and there is no way back but a
  new member and every byte stored again.
- **A seat that is a whole device**, as versions 1 and 2 of this document
  had it. It takes the making of devices out of the cluster and leaves the
  member secret in it, in every seat: whoever reads one reads everything
  of the member, for good, whatever is revoked after.
- **The Secret wrapped**, by a vault or by a cloud's key service. That
  changes who can read the Secret, and the wrapping can be changed. What
  is inside is the same once it is read. It goes with seats as with
  anything else: `--seat-file` reads a file, whoever put it there.
- **A cluster that is a member of its own, and nothing more.** It bounds
  what the cluster's key opens to the cluster's backups. It cannot be
  changed: a new member is every byte stored again.
- **New keys for the whole member**: a member secret for each period,
  made from the phrase and a number, and the roots sealed under the
  newest. It would help a stolen laptop as much as a cluster. It is the
  largest change of all: the form of the roots, the new secret handed to
  every device that stays, and everything stored before still under the
  old one. A cluster that holds no member secret does not need it.
- **A keeping device with keys of its own**, made from the member secret
  and its device key, so that it could run in the cluster and still open
  nothing of the member's other devices, and be changed as seats are. It
  changes the form of the roots, and a cleanup by a device that cannot
  read the member's other roots has no rule yet. Later, if a machine
  outside the cluster proves too much to ask.
- **A second secret of the member for what seats write**, given to a seat
  by its keeping device, so that every device could still make the key
  check. The seat would hold a secret of the member after all, small as it
  is: with it somebody can tell whether a file they hold is among what the
  member's seats stored. And an agent from before would take such an
  object for a damaged one, where it says of version 2 that it does not
  know it.
- **No Secret at all.** The cluster proves what it is with its own
  short-lived token to a device outside it, which lends a seat for it, as
  clouds do for their own services. It needs a device that checks a
  cluster's tokens and a rule for which pod may have what. Later.
- **Certificates that end**, signed by a device the member appointed for
  it. The right form for machines by the thousand: each keeps its own key,
  and nothing is left to revoke. Every storage server, every hub and every
  device would have to read a new kind of certificate, which is a change
  of a signed record at the centre of the trust, where a seat's role is a
  word in a record that stays as it is. And a key that signs would be at
  rest beside the cluster. It can come later, if seats prove too few.
- **The keeping device keeps the member's signing key** and certifies each
  newcomer's own key. The signing key at rest in the cluster is the phrase
  at rest in the cluster.
- **One identity for all the short-lived pods.** A device is one agent
  (RFC 0004).
- **The seats in a Secret that every pod mounts**, each pod picking one.
  Nobody decides between two pods, and two agents run as one device. The
  pool is a Secret, and one pod alone reads it and decides.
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
2. **Attach and ready.** Released in 3.0.82. `--s3-attach`,
   `redundanet s3 ready`, and a `pod` that waits when its phrase file is
   not there. The docs of the three. Tried on 23 December 2026 with a
   build of it: "Step 2, with no script", above. Exit, with released
   binaries on a test cluster: met the same day, "Step 2's exit, with
   released binaries", above.
3. **The network knows a seat.** Released in 3.0.83. The role, and the
   list a seat is held to, on storage servers, hubs and devices; version
   2 of the descriptor, read by every agent. No command makes a seat, and
   an agent does not start on a seat's identity. Tried on 23 December
   2026 with a build of it: "A seat held to its list", above. Exit: on a
   test network of released agents, a certificate with the role, made for
   the test, is held to the list by every server, hub and device, request
   by request; an agent of the release before refuses it whole. Met the
   same day: "Step 3's exit, with released binaries", above.
4. **Seats.** Released in 3.0.84. `seats make`, `lend`, `end`, `revoke`,
   `identity take`, `pod --seat-file`, `pod --seats`, and the agent that
   runs as a seat. Tried on 23 December 2026 with a build of it: "Step 4,
   with a build", above.
   Exit, with released binaries and the keeping device on another
   machine: a program stores and reads through a seat; an ended seat is
   answered nothing; a revoked one is refused by the storage servers; a
   seat that asks for everything it may not is given nothing; the seats
   are changed while a program stores. Met the same day: "Step 4's exit,
   with released binaries", above.
5. **The cluster.** The chart and the patch of Velero with a seat in the
   phrase's place; the policy and the one that hands seats over, in
   `agent/deploy/velero`; the hard rules below in `CLAUDE.md`; the page
   says that Velero keeps the files of volumes, and how what a cluster
   holds is changed. With it `redundanet seats show`, which says which
   device a seat is without taking it, so the step is in the release
   after 3.0.84. Tried on 23 and 24 December 2026 with a build of it:
   "Step 5, with a build", above. Exit, with released binaries: backups, restores and
   upkeep with no phrase and no member secret in the cluster; more pods
   than seats; a pod and the keeping device killed in the middle; the one
   that hands seats over restarted in the middle; the seats changed
   between two backups, and the old Secret tried after; the whole cluster
   lost and brought back with its volumes' files, the phrase not typed;
   everything under "not tried" that a single node allows. Met on 24
   December 2026 with 3.0.85, but for a volume of many gigabytes: "Step
   5's exit, with released binaries", above.
6. **Two of the things that were put off, and the drill.** Released in
   3.0.86. A lending that only reads, for a pod that only restores:
   `seats lend --read-only`, held by the keeping device alone, with
   version 2 of its book while such a lending stands. A policy for any
   pod that carries a label: `agent/deploy/pods`. Both were tried with a
   build, a database's own dump in a labelled pod with them, and the
   attack drill was run: "Step 6, with a build". Exit: the same with
   released binaries. Met on 24 December 2026 with 3.0.86: "Step 6's
   exit, with released binaries", above.
7. **Later, each its own decision.** None of these is started.
   - *A keeping device with keys of its own.* It would take the member
     secret off the keeping device, which is what "Limits" says of it. It
     changes who may write a device's root and who may make a seat, the
     two things every other rule here stands on. It waits for a member
     whose keeping device cannot be trusted with the member's keys.
   - *Certificates that end.* A seat's certificate would stop being good
     by itself, and the 256 revocations would stop being a bound. It is a
     new field in a signed record, which is a new version that every
     storage server, hub and device must read first: two releases, in the
     order of step 3. It waits for a network that changes its seats by
     the calendar.
   - *No Secret at all.* A pod would be given its seat with no text at
     rest in the cluster, which needs something in the cluster that the
     keeping device can tell from an attacker's copy of it. Nothing here
     does that yet.
   - *More of databases.* A database's own dump in a labelled pod was
     tried with step 6, with PostgreSQL, and the page says how. What a
     dump does not give is a point in time between two dumps, which
     takes the database's log stored as it is written, by a tool that
     speaks S3 itself; and nothing here is for a database that an
     operator runs. Each is the cluster plan's, when it is asked for.

The hard rules of step 2, which are in `CLAUDE.md` with it:

- A bucket named with `--s3-attach` is never made by this device, and
  until it is attached its requests are answered `503`.
- A device that finds two devices answering for one name attaches to
  neither.
- `redundanet s3 ready` names no bucket.

The hard rules of step 3, which are in `CLAUDE.md` with it:

- A seat is held to its list by the role in its certificate, on every
  storage server, hub and device. What is not on the list is refused to
  it, and a new thing a device may ask is not a seat's until the list
  says so.
- An object of version 2 is written by a seat and by no other device.

The hard rules of steps 4 and 5:

- A seat holds no key of the member: not the member secret, and nothing
  made from it.
- A seat is made with the phrase and with nothing else, and it is ended
  for good with the phrase and with nothing else.
- A bucket is shared with a seat by lending, and in no other way.
- A seat's text is on no command line and in no log.
- `identity take` writes over no identity.

The hard rule of step 6:

- A lending that only reads is the keeping device's word, held in one
  place: the book answers in one answer whether a seat was lent with a
  bucket and whether to read only, what is a read is a list, and the
  book has version 2 while such a lending stands, so that an earlier
  agent answers no seat and never takes one that only reads for one that
  writes.

And of step 5 alone, for the files in `agent/deploy`:

- The one that hands seats over gives a seat to one living pod: it hands
  out nothing until every pod from before its start has said which
  device it is, has ended or is gone, and only one of it runs. A pod
  that will not start again and is not called ended it deletes, and
  waits until that pod is gone: it counts no pod as ended by itself. A
  pod whose agent ran and is not running is one that cannot be asked,
  also when the cluster counts no restart of it, as it does of a pod
  that was stopped with its node: the script first went by that count,
  and could hand such a pod's seat to another (found on the test
  cluster, corrected in the files of 3.0.89).
- No folder of a device is in a backup: every pod that carries the agent
  and every claim of a device's volume has the label by which Velero
  leaves it out. A program's own pod, which step 6's policy changes, has
  the device's volumes left out by name instead, and its own stay.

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
- "Every device of yours", in `share`, does not count a seat. A bucket is
  shared with a seat by lending.
- An attached device holds nothing of a bucket. One that is a seat holds
  nothing of the member either.

## The questions, as decided

The draft ended with seven questions. The maintainer answered them on 23
December 2026, each as the draft recommended. Version 3 follows three
more decisions of that day, in "Decided before the design", and keeps the
seven: a seat is still what a device that comes is lent, the cluster's own
way of running a command in a pod still hands it over, and there are
still 16. What a seat is has changed.

| | Question | Decided |
| --- | --- | --- |
| 1 | Where a short-lived device gets its identity | Seats. The phrase left in the cluster works today and is the one thing the page should not tell anyone to do. Certificates that end are a release for the whole network. |
| 2 | Who hands a seat over in a cluster | The cluster's own way of running a command in a pod, by a small pod with a script. No port and no further secret. |
| 3 | The word | "Seat": lent, taken, free, returned. |
| 4 | How many seats the patch makes | 16. Each is one more identity at rest, and each is a row on the hub's page. In the trial Velero kept a pod alive for each of a backup's three volumes at once. |
| 5 | Two devices answer for one name | Attach to neither. The other choice, the newer root, writes into one of two buckets without a word. |
| 6 | The releases | Step 2 by itself, then the seats, and the page says that Velero keeps the files of volumes only with the seats (step 5, as the steps are numbered now). |
| 7 | The policy: for Velero's pods, or for any pod with a label | Velero's first, which is tried. The general one later. |

Version 3 had six questions of its own. The maintainer answered them on
23 December 2026, each as the text recommended, and the text above follows
the answers.

| | Question | Decided |
| --- | --- | --- |
| 8 | How a seat makes the keys of what it writes | Keys of its own, and the object says so (version 2). The other way, a second secret of the member that a seat is given, keeps the key check and leaves a secret of the member in the cluster. |
| 9 | `share` for every device, and seats | Not a seat. A seat has the buckets it was lent with and no other. |
| 10 | How a seat is ended for good | With the phrase, as any device is, after `seats end` has cut it off at once. The other way is a new signed record by which a keeping device ends the seats it made, which every server would have to read. |
| 11 | The releases | Two: the network knows a seat, then seats are made. One release would make seats that most servers refuse for the first hour. |
| 12 | Where the seats for the pods that come and go are | In a Secret that one pod alone reads and hands out from. Version 2 had them on the keeping device, asked by a command in its container, which needs that device in the cluster. |
| 13 | A hub's page | It lists no seat: a seat reports nothing. `redundanet seats` on the keeping device shows them. |
