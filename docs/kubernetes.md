# Back up a Kubernetes cluster

A namespace of a Kubernetes cluster can back itself up to the network: its objects, and the volumes you name. A pod in the namespace does it, with the agent in one container and restic in another, and what it stores leaves the pod encrypted and erasure coded like any other backup of a member. When the namespace is lost, or the whole cluster, it comes back on another cluster from the member's twelve words. This page is the install, what the pod does, and the way back, each as it was tried ([What was tried](#what-was-tried)).

It is built from three things: the agent's container image ([agent/deploy/image](../agent/deploy/image/README.md)), the S3 interface ([s3.md](s3.md)) and a Helm chart, `redundanet-backup` ([agent/deploy/chart](../agent/deploy/chart/redundanet-backup/README.md)). The chart is used from a checkout of the repository, and needs Kubernetes 1.29 or later.

A cluster that runs Velero can keep Velero's backups on the network instead, with the agent beside Velero's server and in the pods Velero makes: [With Velero](#with-velero). That is for the whole cluster, its objects and the files of its volumes; the chart is for one namespace, and the two can run on one cluster.

Any other pod that stores to S3, such as a database's own backup or a program that keeps its files in a bucket, is given the agent by a label ([Any pod with a label](#any-pod-with-a-label)).

A cluster does not have to hold the twelve words. A pod can run on a **seat** that a device of yours outside the cluster lends it. The seat opens one bucket, which that device keeps, and nothing else of yours, and it is ended from that device at any time ([A seat in the phrase's place](#a-seat-in-the-phrases-place), [Velero with seats](#velero-with-seats)). A cluster that held seats comes back without the phrase being typed.

Seats do not have to be lent ahead either. The device outside the cluster can appoint an **issuer**, whose one file the cluster holds, and each pod asks it for a seat as it starts. Such a seat ends by itself, a day later unless you say otherwise, and the pod asks for the next one before that. There is no pool of seats to size and nothing that hands them over ([An issuer in the cluster](#an-issuer-in-the-cluster), [Velero with an issuer](#velero-with-an-issuer)).

| | The chart | Velero with the agent |
| --- | --- | --- |
| Backs up | one namespace: its objects and the files of the volumes you name | the whole cluster, or the namespaces you choose: the objects, and the files of volumes |
| The files of volumes | yes, with restic | yes, with Velero's node agent, and seats or an issuer ([The files of volumes](#the-files-of-volumes)) |
| Runs as | a pod of its own in the namespace | a container beside Velero's server, and one in each pod Velero makes |
| After a loss | [The namespace is gone](#the-namespace-is-gone) | [The cluster is gone](#the-cluster-is-gone) |
| What you keep outside the cluster | the member's twelve words, or with a seat or an issuer the device that keeps the bucket | the same |

## What is backed up

One release of the chart backs up the namespace it is installed in.

**The objects.** Every kind of object the namespace can hold is read through the cluster's API, custom ones included, with the rights of a service account that reads and changes nothing. Secrets are read too: they are encrypted on the device with everything else. Events, endpoints, endpoint slices, leases, pods and pod metrics are not read: the cluster makes them again.

The backup keeps the objects twice. `objects/raw/` has one file for each kind, as the API gave it, for looking something up. `objects/apply/` has two lists that `kubectl apply` takes back: `1-first.json`, with everything but the workloads, and `2-workloads.json`, with the Deployments, StatefulSets, DaemonSets, CronJobs and ReplicationControllers. The two are applied with the volumes' files put back in between, so that no program starts on an empty volume. In the lists an object has lost what a cluster adds to it (its status, its identifiers, the address of a Service, the volume a claim was bound to), and these are left out:

- what another object owns, such as the ReplicaSets of a Deployment: the owner makes them again;
- Jobs: applying one runs it again;
- what every namespace is given: the `kube-root-ca.crt` ConfigMap, the `default` service account, the tokens of service accounts;
- the release's own objects, and an object that was being deleted.

**The volumes.** Each claim named in `backup.volumes` is mounted in the backup pod, read-only, and restic reads its files while your program runs: owners, modes, links and empty folders are kept. This is a copy of files, not a snapshot of the volume. A program that needs more than that to be consistent, such as a database, writes its own dump to a volume first.

**Not backed up:** what belongs to the cluster and to no namespace (custom resource definitions, cluster roles, storage classes, the volumes behind the claims), and other namespaces, which take a release each.

## Before you start

- A member of the network, and its twelve words. A member is made on a machine with a screen ([join.md](join.md)), not in a pod. What the pod stores counts against that member's allocation.
- Read [The member, and what the cluster can read](#the-member-and-what-the-cluster-can-read) before you use the member of your laptop.
- `helm` and `kubectl`, with the rights to install into the namespace.
- For a pod on a seat, instead of the twelve words in the cluster: a device of yours that stays on, with the agent and its S3 interface on ([A seat in the phrase's place](#a-seat-in-the-phrases-place)).

## Install

```bash
git clone https://github.com/adefilippo83/redundanet
helm install backup redundanet/agent/deploy/chart/redundanet-backup -n web \
  --set backup.bucket=web \
  --set 'backup.volumes={web-data,web-uploads}'
```

`backup` is the release's name, and the pod's. The settings that matter most:

| Setting | Default | |
| --- | --- | --- |
| `backup.bucket` | `cluster` | the bucket the backups go to. Give each namespace its own name: it is how you tell them apart when one has to come back |
| `backup.volumes` | none | the claims to back up, by name |
| `backup.objects` | `true` | the namespace's objects |
| `backup.every` | `6h` | a backup when the pod starts, and then this long after the last one ended |
| `backup.keep` | empty | what restic keeps, as the flags of `restic forget`, for example `--keep-daily 14 --keep-weekly 8`. Empty keeps every backup |
| `identity.phraseSecret` | empty | a Secret that holds the twelve words ([below](#the-identity)) |
| `identity.seatSecret` | empty | a Secret that holds a seat, in the phrase's place ([A seat in the phrase's place](#a-seat-in-the-phrases-place)) |
| `identity.issuer.secret`, `identity.issuer.key` | empty | a Secret that holds an issuer's file, and the issuer's public key, in the phrase's place: the pod asks for its seat ([An issuer in the cluster](#an-issuer-in-the-cluster)) |
| `network.descriptor` | empty | for a network that is not the one built into the agent: its descriptor |
| `restore` | `false` | `true` makes no backup and mounts the volumes writable ([The namespace is gone](#the-namespace-is-gone)) |

The rest is in the chart's [values.yaml](../agent/deploy/chart/redundanet-backup/values.yaml). Keep the settings you install with somewhere outside the cluster: the release's own record is not in the backup, and the way back asks for them again.

## The identity

The pod is a new device, and a device belongs to a member. It gets its identity in one of the three ways of the image ([agent/deploy/image](../agent/deploy/image/README.md#the-identity)); none of them puts the phrase or a code in the pod's log. Until it has one the agent waits, and so does the backup, which says so in its log.

By pairing, from a device of yours that has its identity. The phrase never comes near the cluster:

```bash
kubectl -n web exec -it deploy/backup -c agent -- redundanet identity pair
```

shows a code, and `redundanet device pair` on your device asks for the code and for your phrase. The pod goes on by itself.

By the phrase, typed into the pod: the same with `redundanet identity init --from-phrase`.

By the phrase, from a Secret, for a pod nobody attends and for the way back:

```bash
kubectl -n web create secret generic rn-phrase --from-file=phrase=FILE
helm install backup ... --set identity.phraseSecret=rn-phrase
kubectl -n web delete secret rn-phrase        # once the pod runs
```

The Secret is read once, by a device that has no identity. Whoever can read it while it is there can read everything the member has stored. A Secret of that name is left out of the backup.

## A seat in the phrase's place

Each of the three ways above makes the pod a device of your member: its volume holds the member's keys, and whoever controls the cluster reads everything the member stored ([The member, and what the cluster can read](#the-member-and-what-the-cluster-can-read)). A seat gives the cluster less ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)). A device of yours that is not in the cluster keeps the bucket: a storage node, or any machine with the agent that stays on. It makes seats, with your phrase typed on it once, and lends one with the bucket. The pod takes that seat and stores through that device. The seat holds no key of yours: it reads and writes that bucket and nothing else, not your other buckets and not your backups.

On the device that keeps the bucket:

```bash
redundanet s3 make web
redundanet seats make 4                                  # asks for the phrase
redundanet seats lend web --bucket web --out web.seat
```

On the cluster:

```bash
kubectl -n web create secret generic rn-seat --from-file=seat=web.seat
rm web.seat
helm install backup redundanet/agent/deploy/chart/redundanet-backup -n web \
  --set identity.seatSecret=rn-seat --set backup.bucket=web \
  --set 'backup.volumes={web-data,web-uploads}'
```

The file is the seat: whoever reads it, or the Secret, reads, writes and deletes in that bucket until the seat is ended. What is different from a pod that is a device of its own:

- **The Secret stays.** The pod takes its seat from it at every start and has no volume of its own: its folder ends with the pod, and the chart makes no claim. A Secret of that name is left out of the backup, as the phrase's is.
- **The bucket is the one the seat was lent with**, and `backup.bucket` names it. The pod makes no bucket; restic makes its repository in the one that is there.
- **The keeping device has to be on.** Every request of the pod goes through it. restic starts when the bucket has answered once: until then the pod is not ready, and `kubectl describe pod` says what the agent waits for. While the keeping device is away restic is answered `503` and tries again for a quarter of an hour, which is its own rule; then the backup fails, and is tried again ten minutes later.
- **A lock is taken off only when restic itself counts it as stale.** A pod that keeps its own bucket takes off every lock before a backup, since no other restic runs there; a bucket on a seat may be lent to more than this pod. A restic that was killed in the pod left a lock, and the next backup took it off. A lock that restic cannot tell is stale stays for half an hour, by restic's rule: `restic unlock --remove-all` in the pod takes it off by hand, when you know that no other restic runs in the bucket.
- **The namespace comes back without the phrase**, and nothing is taken over: [The namespace is gone](#the-namespace-is-gone), with a seat in a Secret at step 1 (the one it had, or another lent with the same bucket), `identity.seatSecret` in the phrase's place at step 2, and no step 3. The snapshots are there when the pod runs.
- **Another seat** is a new Secret and a restart of the pod: [Changing what a cluster holds](#changing-what-a-cluster-holds).

## An issuer in the cluster

A seat in a Secret is one seat, lent ahead, and it lasts until you end it. A cluster whose pods come and go needs one for every pod that may run at once, and something that hands them over. An **issuer** takes both away ([s3.md](s3.md#seats-that-end)). The device that keeps the bucket appoints it, with your phrase typed once, and from then on the issuer signs a seat for each pod that asks: a seat of a day unless you say otherwise, which the pod renews by asking again and which ends by itself when it does not. The cluster holds one file, the issuer's.

On the device that keeps the bucket:

```bash
redundanet s3 make web
redundanet seats appoint web --bucket web --out issuer.txt        # asks for the phrase
```

The command's last line names the issuer's public key, after `--issuer`, and `redundanet seats` shows it again. On the cluster:

```bash
kubectl create namespace web
kubectl -n web create secret generic rn-issuer --from-file=issuer=issuer.txt
rm issuer.txt
helm install backup redundanet/agent/deploy/chart/redundanet-backup -n web \
  --set identity.issuer.secret=rn-issuer --set identity.issuer.key=KEY \
  --set backup.bucket=web --set 'backup.volumes={web-data,web-uploads}'
```

The pod is as [on a seat](#a-seat-in-the-phrases-place): it has no volume of its own, the bucket is the keeping device's, and that device has to be on. What is different:

- **The release runs the issuer**: two copies of one small program that holds the file and nothing else of the network. It joins nothing and stores nothing. It is the one RedundaNet program that listens beyond its own machine, on a port inside the cluster, and nobody is given a seat for reaching that port.
- **A pod proves which pod it is.** The cluster gives the agent's container a token that names the pod and is made for this issuer alone, good for ten minutes at a time. The issuer checks it against the cluster's public keys, reads the pod it names, and signs a seat only for a pod of its own namespace that carries the label `redundanet.com/seat` and has neither ended nor is being deleted. A pod is one device: the key a pod first asked with is the only one that copy of the issuer signs for it.
- **The pod that backs up mounts no Secret of yours.** The issuer's file is mounted by the issuer's two pods and by no other. A Secret of that name is left out of the backup, and so are the issuer's objects, which are the release's own.
- **What the issuer may do in the cluster** is read a pod of its namespace. It reads no Secret but its own file, runs nothing in a pod and deletes none. A network policy lets the pods that carry the label reach its port, and nothing else, on a cluster whose network enforces such policies. To tell whether yours does, ask the port from a pod without the label: `kubectl -n web run probe --rm -i --restart=Never --image=busybox -- nc -w 3 backup-issuer 4474` ends with an error where the policy holds, and without one where every pod reaches the port. A pod that reaches the port and has no token of a labelled pod is given nothing either way.
- **A seat ends by itself.** The pod asks for another at half of its seat's life, and goes on asking while the issuer does not answer. So an issuer that is away stops no pod that has its seat until what is left of the seat is over, which is half of its life or more. A pod that starts while both copies are away waits, with restic not started, and goes on by itself when one is back.
- **The file signs for as long as you let it.** Whoever reads the Secret signs seats for that bucket until `redundanet seats end web` on the keeping device, which ends every seat the issuer signed as well. `--hours` at the appointment gives the seats another life, from an hour to a week, and `--days` gives the issuer itself an end.
- **The namespace comes back without the phrase**: [The namespace is gone](#the-namespace-is-gone), with the issuer's Secret at step 1 (the file you kept, or one appointed that day under another name), the two `identity.issuer` settings in the phrase's place at step 2, and no step 3.
- **Another issuer** is the Secret made again from the new file, the new key in the settings and `helm upgrade`: [Changing what a cluster holds](#changing-what-a-cluster-holds).
- **A second device that keeps the bucket.** Another device of yours can stand by for the one that keeps the bucket, and take it when that one is lost ([s3.md](s3.md#a-device-that-stands-by)). Name it to the issuer with `--set 'identity.issuer.standbys={KEY}'`, where KEY is that device's whole key as `redundanet identity show` prints it there. It is a key and no secret. The issuer tells each pod, with its seat, which devices may keep the bucket, and the pod follows the bucket to the one that took it, with nobody touching the cluster: restic is told to ask again until then, and goes on. `helm upgrade` with the setting starts the issuer's pods again and not the pod that backs up, and a pod that runs already learns of the device only with its next seat, which it asks for at half of the life of the one it has, up to twelve hours later for a seat of a day: start it again to have it follow from now on (`kubectl -n web rollout restart deploy/backup`). A pod that starts while the first device is away finds the second. When the first is back it is attached to the second and stands by for the bucket in its turn, by itself and with the second's wait: when the second is lost, the first takes the bucket back and the pod follows it there. The issuer's lending comes with the bucket, so `redundanet seats` on the device that took it lists the issuer, and `seats end` there ends it. A pod follows to a device named so and to no other.

## What the pod does

When the agent has its identity it turns its S3 interface on, on the pod's loopback, and writes the key pair to a file only this pod has. The first backup follows by itself: it makes the bucket and restic's repository in it, reads the objects, and stores them with the volumes. Its log, without restic's own lines:

```
backup: made the repository in the bucket
objects: 38 kinds read, 12 objects to give back
snapshot 167e9ac1 saved
backup: done in 32 s
```

After that a backup runs `backup.every` after the last one ended. One that failed is tried again after ten minutes, and the log says why it failed. restic stores only what changed since the backup before. With `backup.keep`, each backup is followed by `restic forget` with those flags and a prune. What the backups hold counts against the member's allocation, and what a prune removed goes on counting until the network's own cleanup has let it go ([s3.md](s3.md#allocation-restore-tests-cleanup)).

restic is told OK for an object only when the network holds it ([s3.md](s3.md#when-a-tool-is-told-ok)), so a backup that is in the list of snapshots is on the storage servers, not on the cluster.

The repository has no password of its own: the bucket is encrypted by the device, and a second secret to keep would be one more thing to lose. In the pod, `restic` is already told so. Anywhere else, restic takes `--insecure-no-password` for this repository.

What stops a pod stops a backup with it. restic is told to stop first and the agent after it, so the repository is left without a lock; a lock that a pod left behind all the same is taken off by the next backup, the bucket being this pod's alone. A backup that was cut off left no snapshot, and the next one is made whole.

The pod is one device: the chart runs one replica and replaces the pod instead of running two side by side ([agent/deploy/image](../agent/deploy/image/README.md#one-pod-for-a-device)). `helm uninstall` leaves the claim of the device's volume, so that a release installed again under the same name is the same device with the same bucket. Deleting that claim makes the next install a new device.

## Looking at it

```bash
kubectl -n web logs deploy/backup -c restic                          # what the backups did
kubectl -n web exec deploy/backup -c restic -- restic snapshots      # the backups there are
kubectl -n web exec deploy/backup -c restic -- backup                # one now
kubectl -n web exec deploy/backup -c restic -- restic check          # the repository, read back
kubectl -n web exec deploy/backup -c agent -- redundanet status      # the device and the network
kubectl -n web exec deploy/backup -c agent -- redundanet s3 status   # the bucket
```

`restic` in that container is restic itself with the repository and the key pair set, so its other commands are there too, such as `restic ls latest` and `restic find NAME`. The agent's weekly restore test reads the bucket back too ([s3.md](s3.md#allocation-restore-tests-cleanup)).

The agent's log names no bucket and no key, as on every device. The restic container's log is restic's own: it names a file it could not read, and the bucket when a request fails.

## The namespace is gone

What you need: the twelve words, a cluster, this chart, the settings you installed with, and the name of the bucket. Nothing of the old cluster is needed. The example brings back the namespace `web`, whose bucket was `web`.

**1. The namespace, and the phrase as a Secret.**

```bash
kubectl create namespace web
kubectl -n web create secret generic rn-phrase --from-file=phrase=FILE
```

**2. The release, in restore mode and without the volumes.** It makes a new device of your member. In restore mode it makes no backup, so nothing is written to a new, empty bucket before the old one is there.

```bash
helm install backup redundanet/agent/deploy/chart/redundanet-backup -n web \
  --set restore=true --set identity.phraseSecret=rn-phrase --set backup.bucket=web
kubectl -n web rollout status deploy/backup
```

**3. The lost device's bucket, taken over.** `restore list` names every device of your member with what it stored; the lost pod is the device with the set `s3:web`, and after more than one loss the one whose set is the latest.

```bash
kubectl -n web exec deploy/backup -c agent -- redundanet restore list
kubectl -n web exec deploy/backup -c agent -- redundanet s3 copy web web --device DEVICE
kubectl -n web exec deploy/backup -c restic -- restic snapshots
```

`s3 copy` with `--device` makes the bucket this device's own ([s3.md](s3.md#a-bucket-of-another-device)). No bytes move, and the snapshots are there at once. If restic says the repository is locked, the lost pod was cut off in the middle of a run: `restic unlock --remove-all` takes the lock off.

**4. The objects, all but the workloads.**

```bash
kubectl -n web exec deploy/backup -c restic -- restic dump latest /backup/objects/apply/1-first.json > 1-first.json
kubectl -n web exec deploy/backup -c restic -- restic dump latest /backup/objects/apply/2-workloads.json > 2-workloads.json
kubectl apply -f 1-first.json
```

The two files hold the namespace's Secrets in the clear, on your machine: delete them when you are done. `kubectl` warns that the namespace was not made by `apply`, which is so. The claims are made here, empty, each asking for the storage class it had.

**5. The volumes.** The release is told about them, mounts them writable, and restic puts the files back.

```bash
helm upgrade backup redundanet/agent/deploy/chart/redundanet-backup -n web --reuse-values \
  --set 'backup.volumes={web-data,web-uploads}'
kubectl -n web rollout status deploy/backup
kubectl -n web exec deploy/backup -c restic -- restic restore latest:/backup/volumes --target /backup/volumes
```

**6. The workloads.**

```bash
kubectl apply -f 2-workloads.json
```

**7. Back to backups.** The Secret is no longer needed.

```bash
helm upgrade backup redundanet/agent/deploy/chart/redundanet-backup -n web --reuse-values --set restore=false
kubectl -n web delete secret rn-phrase
```

Add here the settings you had and did not give again, such as `backup.every` and `backup.keep`. The first backup of the new pod follows by itself, on top of the old ones.

`latest` is the last backup. For an earlier one, `restic snapshots` gives its name, which takes the place of `latest` in steps 4 and 5.

The lost pod is still a device of your member. If the cluster was taken and not just lost, revoke that device ([security.md](security.md#device-revocation)).

## One thing back

A file, or a folder as a tar file, out of a backup to your machine:

```bash
kubectl -n web exec deploy/backup -c restic -- restic dump latest /backup/volumes/web-data/private/key > key
kubectl -n web exec deploy/backup -c restic -- restic dump latest /backup/volumes/web-uploads/a > a.tar
```

A file back into its volume, with its owner and mode. The volumes are read-only for the backup pod, so the release goes into restore mode for it, and back:

```bash
helm upgrade backup redundanet/agent/deploy/chart/redundanet-backup -n web --reuse-values --set restore=true
kubectl -n web exec deploy/backup -c restic -- restic restore latest:/backup/volumes/web-data \
  --target /backup/volumes/web-data --include /private/key
helm upgrade backup redundanet/agent/deploy/chart/redundanet-backup -n web --reuse-values --set restore=false
```

An object, out of the list the backup keeps:

```bash
kubectl -n web exec deploy/backup -c restic -- restic dump latest /backup/objects/apply/1-first.json > 1-first.json
jq '.items[] | select(.kind == "ConfigMap" and .metadata.name == "web-config")' 1-first.json | kubectl apply -f -
```

## With Velero

[Velero](https://velero.io) backs up a cluster to an S3 bucket and restores it: the objects, and with its node agent the files of volumes. With the agent beside Velero's server, in the same pod, that bucket is a bucket of the network: Velero is told an S3 address on the pod's loopback, and is otherwise the Velero you know. The files of volumes are moved by pods that Velero makes as it goes: the cluster adds the agent to each of them, and each is handed a seat. All of it is as it was tried with Velero 1.19.0 and its AWS plugin 1.15.0 ([What was tried](#what-was-tried)).

There are two ways, by where the device that keeps Velero's bucket is.

- **Outside the cluster** ([Velero with seats](#velero-with-seats)). A device of yours that stays on keeps the bucket, and the cluster holds seats and nothing else: no word of the phrase and no key of yours. Whoever takes the cluster reads Velero's bucket and nothing else you stored, the seats are changed and ended from outside, and a lost cluster comes back without the phrase. What the cluster stores waits while that device is away.
- **In Velero's pod** ([Velero with the phrase](#velero-with-the-phrase)). The pod is a whole device of the member, from the twelve words, and keeps the bucket itself. Nothing outside the cluster has to be on, which suits a cluster at home. Its volume holds the member's keys, so the cluster reads everything its member stored ([The member, and what the cluster can read](#the-member-and-what-the-cluster-can-read)).

In both, the pods can ask an issuer for their seats, in place of a pool and of the one that hands seats over ([Velero with an issuer](#velero-with-an-issuer)). With the keeping device outside, the cluster then holds one Secret, the issuer's file.

Both need the `velero` program and the files of the repository in [agent/deploy/velero](../agent/deploy/velero/README.md). The files of volumes need Kubernetes 1.36 or later as well, for the policy by which a cluster changes a pod as it is made and for volumes that are an image.

### Velero with seats

On the device that keeps the bucket, a device of yours with the agent and its S3 interface on:

```bash
redundanet s3 make velero
redundanet seats make 16                                             # asks for the phrase
redundanet seats lend velero-server --bucket velero --out server.seat
redundanet seats lend velero-pods --bucket velero --count 8 --out pool.seats
```

One seat is for Velero's server. The others are the pool, for the pods Velero makes: [how many](#the-files-of-volumes) is below. Each line of the two files is a seat, and whoever reads one reads, writes and deletes in the bucket until the seat is ended.

On the cluster, with the two files:

```bash
velero install --provider aws --plugins velero/velero-plugin-for-aws:v1.15.0 \
  --bucket velero --no-secret --use-volume-snapshots=false --use-node-agent \
  --backup-location-config region=redundanet,s3ForcePathStyle=true,s3Url=http://127.0.0.1:4471

kubectl -n velero create secret generic redundanet-seat --from-file=seat=server.seat
kubectl -n velero create secret generic redundanet-seat-pool --from-file=seats=pool.seats
kubectl -n velero label secret redundanet-seat redundanet-seat-pool velero.io/exclude-from-backup=true
rm server.seat pool.seats

cd redundanet/agent/deploy/velero
kubectl -n velero patch deployment velero --patch-file seat.yaml
kubectl -n velero patch daemonset node-agent --patch-file node-agent.yaml
kubectl -n velero create configmap redundanet-seats --from-file=seats.sh
kubectl apply -f seats.yaml -f policy.yaml
kubectl -n velero rollout status deployment/velero
```

- **`--no-secret`.** Velero is given no key pair. Each agent writes its own to a file in its pod's memory, and the patches point Velero at it. `region` is a word Velero asks for; any word does.
- **The two Secrets** hold seats and stay: Velero's server takes its seat from `redundanet-seat` at every start, and the pool is read again whenever a pod waits. The label keeps both out of every backup. No pod mounts the pool.
- **`seat.yaml`** adds the agent to Velero's pod as a sidecar that takes the seat, attaches to the bucket by itself and has Velero start when the bucket answered. Its folder ends with the pod: there is no claim, and `velero uninstall` loses nothing.
- **`node-agent.yaml`** gives Velero's node agent the place of the key file, which Velero copies into every pod it makes for a volume.
- **`policy.yaml`** has the cluster add the agent to each of those pods, and to the pods of Velero's upkeep, with a folder that ends with the pod and a label that says the pod waits for a seat.
- **`seats.yaml` and `seats.sh`** are the one that hands seats over: one small pod that gives each waiting pod a seat of the pool that no other pod runs on ([agent/deploy/velero](../agent/deploy/velero/README.md#the-one-that-hands-seats-over)). It may read the pool's Secret, read the pods of Velero's namespace, run a command in them and delete one, and nothing else.
- **What is yours to change** is said at the head of each file: the bucket's name, the user and group of Velero's image (the files have those of Velero 1.19), the namespace when Velero's is not `velero`, and for a network that is not the one built into the agent `"--join", "DESCRIPTOR"` at the head of the agent's arguments in `seat.yaml` and `policy.yaml`.

Velero calls its backup location `Available` within a minute.

### The files of volumes

```bash
velero backup create NAME --default-volumes-to-fs-backup
velero restore create --from-backup NAME
```

Velero makes a pod for every volume it backs up or restores, and one for the upkeep of every repository. Each is made with the agent in it and no identity. The one that hands seats over gives it a seat, the agent attaches to the bucket, and Velero's program starts when the bucket answered: three to five seconds after the pod was made on the test cluster. When the pod is gone its seat is free again. Nothing is typed and nothing waits for a person.

- **How many seats.** Velero makes the pods of one of your pods' volumes together, and for a restore those of the whole restore, and it moves one volume at a time on a node unless it is told otherwise. A pod that finds no seat free waits, with its program not started, and is given the first seat that comes free; the log of the one that hands seats over says how many wait. Velero's node agent has a time of its own after which it gives up on a pod that is not ready (`--data-mover-prepare-timeout`, 30 minutes as installed): the volume is then `Failed` and the backup `PartiallyFailed`, which was tried with the time set to three minutes. A pool as large as the most volumes one pod of yours mounts makes no pod wait in a backup, and for a restore a larger one is quicker.
- **The device that keeps the bucket has to be on** when Velero stores or reads. It was killed for 45 seconds in the middle of a volume, and the backup completed.
- **A pod that is cut off.** When Velero's program in a pod is killed, Velero calls that volume `Failed` and the backup `PartiallyFailed`, and the next backup is whole. When the agent in a pod is killed it starts again in the pod, on its seat, and the backup goes on. A pod deleted by force is another matter, and Velero's own: Velero went on waiting for it, and gave the backup up only when its server and node agent were started again. Its seat went to the next pod.
- **The one that hands seats over** can be stopped and started in the middle. It first asks each pod that is there which seat it runs on, and hands out none until all have answered. Only one of it runs.
- **A pod that never started, after its node did.** A node that is stopped and started does not start a job's pod again (`restartPolicy: Never`). Where the pod was still before its own program, the cluster goes on calling it `Pending`: it never ends, it cannot be asked, and the seat it took is in its volume. Left there, such a pod would keep every other pod from a seat. So the one that hands seats over deletes it, after a minute as one: its restart policy is `Never`, the agent's container has ended and the pod has no sandbox. It deletes that pod and no other, its log says `the pod NAME will not start again`, and what made the pod makes another. For that it has the right to delete a pod of its namespace. Tried on the test cluster: the pods of two jobs had their seats and were before their programs when the node was stopped, and both stayed `Pending` after it started. Both were deleted a minute after the one that hands seats over had seen them, their jobs made new pods two seconds later, and both jobs ended, one after the other on the seat that came free. Where its account has no right to delete a pod, the deletion is refused: the log names the pod and the command to delete it by hand, and it is asked again a minute later. A cluster set up with earlier files applies both files again: `kubectl -n velero create configmap redundanet-seats --from-file=seats.sh -o yaml --dry-run=client | kubectl apply -f -`, `kubectl apply -f seats.yaml`, and `kubectl -n velero rollout restart deployment/redundanet-seats`. A log line that begins `N pods from before this start cannot be asked` names the pods it waits for.
- **A pod that was stopped with its node.** Between a node's start and the moment it starts a pod again, the cluster shows the pod's agent as ended, with no restart counted. A pod whose agent ran and is not running is one that cannot be asked: no seat is handed out until it answers, ends or is gone. Tried: a deployment's pod on a seat was kept from starting for a minute after the node's start, while another pod asked for a seat. Nothing was handed out, the log named the pod that was waited for, and when the node started it the pod was on its seat and the other went on waiting.
- **No folder of a device is in a backup.** Velero's own pods, the pods it makes and the one that hands seats over carry Velero's label `velero.io/exclude-from-backup`, and so does the chart's pod. Without it, a backup of Velero's namespace with the files of volumes took the S3 key file of Velero's own pod.

### Velero with the phrase

The pod of Velero's server is a whole device of the member.

```bash
velero install --provider aws --plugins velero/velero-plugin-for-aws:v1.15.0 \
  --bucket velero --no-secret --use-volume-snapshots=false --use-node-agent \
  --backup-location-config region=redundanet,s3ForcePathStyle=true,s3Url=http://127.0.0.1:4471

kubectl -n velero create secret generic redundanet-phrase --from-file=phrase=FILE
kubectl -n velero label secret redundanet-phrase velero.io/exclude-from-backup=true
cd redundanet/agent/deploy/velero
kubectl apply -f device.yaml
kubectl -n velero patch deployment velero --patch-file sidecar.yaml
kubectl -n velero rollout status deployment/velero

kubectl -n velero exec deploy/velero -c redundanet -- redundanet s3 make velero
kubectl -n velero delete secret redundanet-phrase
```

- **The patch** adds the agent to Velero's pod as a sidecar, with a volume of its own for the device ([One pod for a device](../agent/deploy/image/README.md#one-pod-for-a-device)), and has the pod replaced instead of run twice. The agent runs as the user of Velero's image, because the key file is for its owner alone: the numbers in the patch are those of Velero 1.19.
- **The identity** is the member's twelve words in a Secret, read once, as [above](#the-identity). Velero backs up Secrets, and whoever reads this one reads everything the member stored: the label keeps it out of every backup, and it is deleted once the pod runs. With `--phrase-file` in the patch and no Secret, a pod that has no identity waits and says so in its log. It goes on by itself when the Secret is made, 75 seconds after on the test cluster, which is how long the cluster took to put the file into the pod, or when the device is given its identity from a terminal in the container. To pair instead, take `--phrase-file` and its value out of the patch's arguments.
- **The bucket.** Velero does not make its bucket, so `redundanet s3 make` does. Until it is there Velero calls its backup location `Unavailable`, and `Available` within a minute after.
- **Another network** than the one built into the agent: `"--join", "DESCRIPTOR"` at the head of the patch's arguments.

That much is Velero for objects, and `--use-node-agent` can be left out of the install. For the files of volumes, the pods Velero makes take seats that this device lends. `--seats 16` in the patch has it make sixteen while the phrase is there, since nobody types it later. The pool goes from the pod into a Secret without touching a file:

```bash
kubectl -n velero exec deploy/velero -c redundanet -- redundanet seats lend velero-pods --bucket velero --count 8 |
  kubectl -n velero create secret generic redundanet-seat-pool --from-file=seats=/dev/stdin
kubectl -n velero label secret redundanet-seat-pool velero.io/exclude-from-backup=true

kubectl -n velero patch daemonset node-agent --patch-file node-agent.yaml
kubectl -n velero create configmap redundanet-seats --from-file=seats.sh
kubectl apply -f seats.yaml -f policy.yaml
```

From there it is [The files of volumes](#the-files-of-volumes), above. One thing differs: Velero gives the pods of its upkeep the volumes of its own pod, so each names the claim of the device's volume, which no container of it mounts. On one node that changes nothing. On a cluster of several nodes such a pod has to run where Velero's server runs, which was not tried.

### Velero with an issuer

The pods of Velero ask an issuer for their seats ([An issuer in the cluster](#an-issuer-in-the-cluster)). No pool is lent, no pod waits for a seat to come free, and nothing runs a command in a pod. The files are in [agent/deploy/issuer](../agent/deploy/issuer/README.md), with `node-agent.yaml` of [agent/deploy/velero](../agent/deploy/velero/README.md).

**With the keeping device outside the cluster**, Velero's server asks as the other pods do, and the cluster holds one Secret. On the device that keeps the bucket:

```bash
redundanet s3 make velero
redundanet seats appoint velero --bucket velero --out issuer.txt      # asks for the phrase
```

On the cluster, with the file, and with the key that the command named after `--issuer`:

```bash
velero install --provider aws --plugins velero/velero-plugin-for-aws:v1.15.0 \
  --bucket velero --no-secret --use-volume-snapshots=false --use-node-agent \
  --backup-location-config region=redundanet,s3ForcePathStyle=true,s3Url=http://127.0.0.1:4471

kubectl -n velero create secret generic redundanet-issuer --from-file=issuer=issuer.txt
kubectl -n velero label secret redundanet-issuer velero.io/exclude-from-backup=true
kubectl -n velero create configmap redundanet-issuer --from-literal=key=KEY
rm issuer.txt

cd redundanet/agent/deploy
kubectl apply -f issuer/issuer.yaml -f issuer/velero.yaml
kubectl -n velero patch deployment velero --patch-file issuer/velero-server.yaml
kubectl -n velero patch daemonset node-agent --patch-file velero/node-agent.yaml
kubectl -n velero rollout status deployment/velero
```

- **The Secret** is the issuer's file, and the one thing of yours the cluster holds. The issuer's two pods mount it and no other pod does. The label keeps it out of every backup.
- **The ConfigMap** holds the issuer's public key, which is no secret: it tells a pod which issuer to ask, and the cluster which issuer the pod's token is for. While it is not there the policy changes no pod, and a pod of Velero's that should have been given the agent is refused with a reason that names the ConfigMap.
- **`issuer.yaml`** is the issuer: its two copies, its account, which may read a pod of the namespace and nothing else, its address in the cluster, and the network policy of its port.
- **`velero.yaml`** is in the place of `policy.yaml`: the cluster adds the agent to Velero's server, to the pods Velero makes for the files of volumes and to those of its upkeep, each started with the issuer's address and key and a token of its own. A cluster has one of the two files, not both.
- **`velero-server.yaml`** is in the place of `seat.yaml`. It gives Velero's server the place of the key file and the label that asks for a seat. It adds no agent, which the policy does, and mounts no seat.
- **`node-agent.yaml`** is as in [Velero with seats](#velero-with-seats).
- **What is yours to change** is said at the head of each file, as with seats. For a network that is not the one built into the agent, `"--join", "DESCRIPTOR"` goes at the head of the agent's arguments in `velero.yaml`. Where a second device of yours stands by for the one that keeps the bucket ([s3.md](s3.md#a-device-that-stands-by)), `"--standby", "KEY"` goes after `"--kubernetes"` in the issuer's arguments in `issuer.yaml`, once for each such device, and Velero's pods follow the bucket to it. A pod that runs already, Velero's server among them, learns of the device with its next seat or when it is started again.

From there it is [The files of volumes](#the-files-of-volumes), without a pool: every pod Velero makes is given a seat, however many it makes at once, and what is said there of the one that hands seats over does not apply, since there is none. A pod of a node that was stopped starts again on the seat it had, or asks for another.

**With the keeping device in Velero's pod**, that pod appoints the issuer and the issuer runs beside it. Install as in [Velero with the phrase](#velero-with-the-phrase) up to `s3 make`, with `"--seats", "16",` taken out of `sidecar.yaml`: no seat is made ahead. Then, with the file of the twelve words still on your machine:

```bash
kubectl -n velero exec -i deploy/velero -c redundanet -- redundanet seats appoint velero-pods --bucket velero --yes < FILE |
  kubectl -n velero create secret generic redundanet-issuer --from-file=issuer=/dev/stdin
kubectl -n velero label secret redundanet-issuer velero.io/exclude-from-backup=true
kubectl -n velero exec deploy/velero -c redundanet -- redundanet seats         # the key, after --issuer
kubectl -n velero create configmap redundanet-issuer --from-literal=key=KEY

cd redundanet/agent/deploy
kubectl apply -f issuer/issuer.yaml -f issuer/velero.yaml
kubectl -n velero patch daemonset node-agent --patch-file velero/node-agent.yaml
```

The phrase goes from your file to the command's input and is in no Secret for it, and the issuer's file goes from the pod into the Secret without touching a file. `--yes` is there because the command's input is the phrase, so it cannot ask: where storage devices run a version that refuses a seat that ends, it says which and goes on. Velero's server is the keeping device and asks nobody: the policy leaves a pod alone that has its agent. The pods Velero makes ask the issuer.

### Using it

Velero's commands are unchanged: `velero backup create`, `velero schedule create`, `velero restore create`, `velero backup delete`. A backup that Velero calls `Completed` is on the storage servers, not on the cluster ([s3.md](s3.md#when-a-tool-is-told-ok)).

What Velero's own client cannot do here is read a file out of the bucket. It asks for an address signed in advance, which the interface does not answer ([s3.md](s3.md#where-it-listens)), and fetches it from your machine, where the pod's loopback is not. So `velero backup logs`, `velero backup download`, `velero restore logs`, the list of `velero backup describe --details` and the warnings and errors of `velero restore describe` end in an error that names the address. `velero backup get` and `describe` still give the phase and the counts. The files are objects of the bucket, and an S3 tool reads them with the device's key pair through a forwarded port:

```bash
kubectl -n velero port-forward deploy/velero 4471:4471 &
kubectl -n velero exec deploy/velero -c redundanet -- redundanet s3 key
rclone config create velero s3 provider=Other endpoint=http://127.0.0.1:4471 access_key_id=RN... secret_access_key=... force_path_style=true
rclone cat velero:velero/backups/NAME/NAME-logs.gz | gunzip
rclone cat velero:velero/restores/NAME/restore-NAME-results.gz | gunzip
```

With the keeping device outside the cluster the same files are read on that device, through its own interface, with no port forwarded.

A backup that was cut off with Velero's server pod is `Failed` in Velero's list and the next one is whole. Its upload, when it was sent in parts, stays open in the bucket for six days ([s3.md](s3.md#what-is-answered)).

### Changing what a cluster holds

The seats in a cluster's Secrets are changed from the device that keeps the bucket, as often as you like and without the phrase. New seats, under new names:

```bash
redundanet seats lend velero-server-2 --bucket velero --out server.seat
redundanet seats lend velero-pods-2 --bucket velero --count 8 --out pool.seats
```

On the cluster, between two backups:

```bash
kubectl -n velero create secret generic redundanet-seat --from-file=seat=server.seat --dry-run=client -o yaml | kubectl apply -f -
kubectl -n velero create secret generic redundanet-seat-pool --from-file=seats=pool.seats --dry-run=client -o yaml | kubectl apply -f -
kubectl -n velero label secret redundanet-seat redundanet-seat-pool velero.io/exclude-from-backup=true --overwrite
kubectl -n velero rollout restart deployment/velero
rm server.seat pool.seats
```

Velero's server starts again on the new seat, and the next pod Velero makes is handed a seat of the new pool: the pool is read again by itself. Then the old ones are ended:

```bash
redundanet seats end velero-server
redundanet seats end velero-pods
```

From that moment the old seats are answered nothing, whoever holds them: an agent started with one never says that it is ready. A pod of Velero's that still runs on one is refused there (`403`), which is why the change is made between two backups, and Velero's upkeep jobs count: `kubectl -n velero get jobs` shows one that runs. Once the old seats are revoked as well, such a pod's agent reaches nobody and its program is told `503`, which Velero's programs try again for a long time: an upkeep job on a revoked seat ran on for 45 minutes in a trial, and while Velero's server waited for it, it set up no repository for a namespace that was new, whose backup then failed in part. Deleting the job is not enough, since the server waits for it still: delete the job and restart Velero's server. The chart's pod is the same with its one Secret and `kubectl rollout restart` of its Deployment.

**With an issuer** there is one thing to change, and it is changed the same way: a new issuer under another name, its file and its key in the cluster, and the old one ended.

```bash
redundanet seats appoint velero-2 --bucket velero --out issuer.txt        # asks for the phrase
```

```bash
kubectl -n velero create secret generic redundanet-issuer --from-file=issuer=issuer.txt --dry-run=client -o yaml | kubectl apply -f -
kubectl -n velero label secret redundanet-issuer velero.io/exclude-from-backup=true --overwrite
kubectl -n velero create configmap redundanet-issuer --from-literal=key=KEY --dry-run=client -o yaml | kubectl apply -f -
kubectl -n velero rollout restart deployment/redundanet-issuer deployment/velero
rm issuer.txt
```

```bash
redundanet seats end velero
```

A pod made from then on asks the new issuer. A pod that was made before asks the old key and has the seat the old issuer signed, so it is made again: Velero's server by the restart, and the pods Velero makes are new for each piece of work. `seats end` has every seat the old issuer signed answered nothing from that moment, the ones it would sign later included. With the chart, the Secret is made again from the new file and `helm upgrade --reuse-values --set identity.issuer.key=KEY` makes the issuer's pods and the backup pod again: an issuer reads its file once, when it starts. An appointment takes the phrase, where lending a seat that was made ahead does not.

Ending takes nothing back that was read, and an ended seat's certificate is still good ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)). `redundanet seats revoke` on the keeping device asks for the phrase and has the storage servers and the hubs refuse the ended seats for good; `redundanet seats revoke --seat-file FILE` does it for the seats of a file, such as a copy of a Secret that got out. A revocation is for good and a device keeps at most 256 of one member: a server's seat and a pool of eight are nine. So change a cluster's seats when there is a reason to, end the old ones each time, and revoke the ones that someone else may have read. An issuer is one revocation, however many seats it signed, and a seat it signed that nobody revoked ends by itself.

### The cluster is gone

**With the keeping device outside the cluster**, what you need is that device, a cluster, the `velero` program and the files. The phrase is not typed, nothing is taken over, and nothing of the old cluster is needed.

**1. Velero, the seats and the files**, as in [Velero with seats](#velero-with-seats), with seats lent now under new names, or the two files the cluster had if you kept them. Not `s3 make`: the bucket is there.

**2. Velero finds its backups** in the bucket by itself, within a few minutes: `velero backup get`.

**3. The restore**, with the location read-only for its time, as Velero's own guide advises:

```bash
kubectl -n velero patch backupstoragelocation default --type merge -p '{"spec":{"accessMode":"ReadOnly"}}'
velero restore create --from-backup NAME --exclude-namespaces velero --include-cluster-resources=true --wait
kubectl -n velero patch backupstoragelocation default --type merge -p '{"spec":{"accessMode":"ReadWrite"}}'
```

Velero's own namespace is left out: the new cluster has a Velero of its own, and what a backup holds of the old one is its records of work that is done. With a namespace left out, Velero puts back what belongs to no namespace, such as the definition of a custom resource or a cluster role, only when it is asked to, which is what `--include-cluster-resources=true` is for.

**4. The lost cluster's seats** are ended on the keeping device, and revoked if the cluster was taken and not just lost ([Changing what a cluster holds](#changing-what-a-cluster-holds)).

With an issuer it is the same four steps: at step 1 [Velero with an issuer](#velero-with-an-issuer), with an issuer appointed now under another name, or the file and the key the cluster had if you kept them, and at step 4 the lost cluster's issuer is ended. Appointing takes the phrase, on the keeping device; nothing is typed on the cluster.

**With the keeping device in Velero's pod**, the device is lost with the cluster, and what you need is the twelve words, a cluster, the `velero` program and the files.

**1. Velero and the agent**, as in [Velero with the phrase](#velero-with-the-phrase) up to the rollout. Not `s3 make`: the bucket is the lost one.

**2. The lost device's bucket, taken over.** The lost pod is the device with the set `s3:velero`, and after more than one loss the one whose set is the latest.

```bash
kubectl -n velero exec deploy/velero -c redundanet -- redundanet restore list
kubectl -n velero exec deploy/velero -c redundanet -- redundanet s3 copy velero velero --device DEVICE
```

No bytes move, and what the lost pod had stored last is there too ([s3.md](s3.md#a-bucket-of-another-device)).

**3. A new pool**, lent by the new device, and the rest of [Velero with the phrase](#velero-with-the-phrase), when the backup holds the files of volumes. The seats of the lost device are gone with its volume. With an issuer in the pool's place, the new device appoints one ([Velero with an issuer](#velero-with-an-issuer)): the lost device's issuer signed for the lost device, and a file of it that was kept is of no use.

**4. Velero finds its backups, and the restore**, as in steps 2 and 3 above. Then `kubectl -n velero delete secret redundanet-phrase`.

What comes back is what Velero restores: the objects, and the files of the volumes that were backed up with them. A volume that was not comes back empty, and a Job that had run does not come back. On a cluster that has things already, such as its own system objects, Velero leaves them as they are, and counts a warning for each that differs from the backup. In each volume it restored it leaves a folder `.velero`.

Both parts of that command were found on the test cluster. A restore that took Velero's own namespace too put back Velero's record of an earlier restore of a volume, a `PodVolumeRestore` with no state, which did nothing and later kept `velero uninstall` from finishing, until its finalizer was taken off by hand: `kubectl -n velero patch podvolumerestore NAME --type merge -p '{"metadata":{"finalizers":null}}'`. And a restore that left the namespace out without asking for the cluster's own objects ended `PartiallyFailed`: every volume and namespace was back, and two custom resources were not, because their definition was not there.

A namespace that the chart backs up is better left out of Velero's restore (`--exclude-namespaces`) and brought back the chart's way ([The namespace is gone](#the-namespace-is-gone)). Restored by Velero, its backup pod waits for the claim of its device's volume, which is in no backup of Velero's.

With the keeping device in Velero's pod, `velero uninstall` deletes Velero's namespace and the device's volume with it: Velero installed again is a new device, which takes the bucket over as in step 2.

## Any pod with a label

The chart and Velero are two programs that store to S3. Any other pod that does gets the agent the way the pods Velero makes do: the cluster adds it to the pod as the pod is made, and the pod is handed a seat. The pod asks for it with a label. This needs Kubernetes 1.36 or later, a device of yours outside the cluster that keeps the bucket, and the files of [agent/deploy/pods](../agent/deploy/pods/README.md) and [agent/deploy/velero](../agent/deploy/velero/README.md). Velero itself is not needed.

On the device that keeps the bucket:

```bash
redundanet s3 make app1
redundanet seats lend app1-pods --bucket app1 --count 4 --out pool.seats
```

On the cluster, once:

```bash
kubectl apply -f redundanet/agent/deploy/pods/policy.yaml
```

In each namespace whose pods may ask, the pool of seats and the one that hands them over, which are Velero's files with the namespace changed:

```bash
kubectl label namespace app1 redundanet.com/seats=on
kubectl -n app1 create secret generic redundanet-seat-pool --from-file=seats=pool.seats
kubectl -n app1 label secret redundanet-seat-pool velero.io/exclude-from-backup=true
kubectl -n app1 create configmap redundanet-seats --from-file=redundanet/agent/deploy/velero/seats.sh
sed 's/namespace: velero/namespace: app1/' redundanet/agent/deploy/velero/seats.yaml | kubectl apply -f -
rm pool.seats
```

And in the pod's own definition, three things in the template and two in the program's container:

```yaml
metadata:
  labels:
    redundanet.com/bucket: app1           # the bucket the pool was lent with
spec:
  securityContext:
    runAsUser: 1000                       # any user but root
  volumes:
  - name: redundanet-s3                   # the place of the S3 key file
    emptyDir: {medium: Memory}
  containers:
  - name: program
    env:
    - {name: AWS_SHARED_CREDENTIALS_FILE, value: /rn/credentials}
    volumeMounts:
    - {name: redundanet-s3, mountPath: /rn, readOnly: true}
```

The program is told the S3 address `http://127.0.0.1:4471` and the bucket, in whatever way it takes them. What the cluster then does:

- **The agent is the pod's first container.** It starts before every container the pod has, the ones that run before the program included, and is stopped after the last. Each starts when the agent has its seat and the bucket, so a container that runs before the program can read from S3: that is how a pod restores before it starts.
- **The agent runs as the pod's user.** It writes the S3 key file for its owner alone, so the pod says which user it runs as, and not root. A container that sets another user for itself does not read the file.
- **The pod is handed a seat of its namespace's pool**, by the same small pod that hands them to Velero's pods, with the same care: a seat goes to one living pod, and a pod that finds none free waits with its program not started.
- **A pod that asks and cannot be given the agent is refused.** Without the volume, without a user, in a namespace that was not named, or with a label that names no bucket, the pod is not made, and the reason says what is missing: `kubectl describe` of its ReplicaSet, Job or StatefulSet shows it. It would otherwise start with no S3 address to store to.
- **Every pod of the namespace that carries the label gets a seat of that pool**, and so reads and writes the buckets the pool was lent with, whatever bucket its label names. Programs that should not read each other's bucket go in namespaces of their own, each with its pool.

With Velero on the same cluster, the pod's own volumes are in Velero's backups and the device's are not: the policy names the folder of the device and the place of the key file to Velero on the pod (`backup.velero.io/backup-volumes-excludes`), and keeps a note of that kind the pod already had. The pool's Secret is left out by its label, so after a namespace is restored the Secret is made again, from seats lent that day, and the pods that came back are handed their seats.

For a network that is not the one built into the agent, `policy.yaml` says at its head where the descriptor goes.

**With an issuer** the namespace needs no pool and nothing that hands seats over ([An issuer in the cluster](#an-issuer-in-the-cluster)); the files are in [agent/deploy/issuer](../agent/deploy/issuer/README.md). On the device that keeps the bucket:

```bash
redundanet s3 make app1
redundanet seats appoint app1-pods --bucket app1 --out issuer.txt       # asks for the phrase
```

On the cluster, once:

```bash
kubectl apply -f redundanet/agent/deploy/issuer/pods.yaml
```

In each namespace whose pods may ask, the issuer's file, its public key, which the command named after `--issuer`, and the issuer:

```bash
kubectl label namespace app1 redundanet.com/seats=issuer
kubectl -n app1 create secret generic redundanet-issuer --from-file=issuer=issuer.txt
kubectl -n app1 label secret redundanet-issuer velero.io/exclude-from-backup=true
kubectl -n app1 create configmap redundanet-issuer --from-literal=key=KEY
sed 's/namespace: velero/namespace: app1/' redundanet/agent/deploy/issuer/issuer.yaml | kubectl apply -f -
rm issuer.txt
```

The pod's own definition is the same, and so is what the cluster does, but for the seat: the pod asks the issuer of its namespace and is given one, however many pods ask at once. A namespace is labelled for one way or the other, `on` for a pool and `issuer` for an issuer, and a cluster can have namespaces of both kinds. In a namespace labelled for an issuer that has no ConfigMap `redundanet-issuer`, a pod that asks is refused, and the reason names the ConfigMap.

### A pod that only restores

A pool can be of seats that read the bucket and change nothing in it:

```bash
redundanet seats lend app1-restore --bucket app1 --count 2 --read-only --out pool.seats
```

A pod on such a seat lists and reads as on any seat, and every write, delete and upload in parts is refused with `403 AccessDenied` by the device that keeps the bucket ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)). It is for a namespace, or a whole cluster, that only brings things back: whoever takes it reads the backups and can neither delete one nor write over one.

Many tools write when they only read. restic takes a lock in the repository first, and is refused there; told `--no-lock` it reads without one:

```bash
restic --no-lock snapshots
restic --no-lock restore latest --target /restored
restic --no-lock check
```

`restic backup`, `forget` and `prune` are refused, as they should be.

Velero on seats that only read, its server's and its pool's, brings a namespace back and does not call the restore complete. In the trial the objects and the files of the volumes were restored, by pods on such seats. Then Velero's server wanted to store four files of its own in the bucket, the lists of what it had restored and its results, and was refused each. The restore stayed `FinalizingPartiallyFailed` while Velero tried again, and ended `PartiallyFailed` once the server was given a seat that writes. What it restored was whole. Tell Velero that the location is read-only as well (`accessMode: ReadOnly` on its BackupStorageLocation), and it refuses to start a backup there by itself.

### A database

A database's files cannot be copied while it writes them, so a database is backed up by its own dump, and the dump goes to a bucket. This was tried with PostgreSQL 18 and restic, in a namespace set up as above with a pool of three seats, lent with the bucket `db1`. Two kinds of pod carry the label: a job that dumps, and the database's own pod, which fills an empty volume from the newest dump before the database starts.

Both use the database's image, with restic's program copied in by a container that runs first, and a ConfigMap with the two scripts below:

```yaml
metadata:
  labels:
    redundanet.com/bucket: db1
  annotations:
    backup.velero.io/backup-volumes-excludes: pgdata,tools,work   # of the job's pods: tools,work
spec:
  securityContext: {runAsUser: 70, runAsGroup: 70, fsGroup: 70}    # the image's own user
  initContainers:
  - name: tools
    image: restic/restic:0.20.0
    command: ["cp", "/usr/bin/restic", "/tools/restic"]
    volumeMounts: [{name: tools, mountPath: /tools}]
```

Each container that runs a script is `postgres:18-alpine` with `/tools`, `/scripts`, a `work` folder for restic's cache and the key file's place mounted, and is told `RESTIC_REPOSITORY=s3:http://127.0.0.1:4471/db1`, `AWS_SHARED_CREDENTIALS_FILE=/rn/credentials` and the database's password from a Secret.

**The job that dumps** is a CronJob whose container runs this, with `PGHOST`, `PGUSER`, `PGPASSWORD` and `PGDATABASE` set:

```bash
#!/bin/bash
# One dump of the database into the bucket. restic keeps it only if pg_dump ended well.
set -euo pipefail
r() { /tools/restic --insecure-no-password "$@"; }
rc=0; r cat config >/dev/null 2>&1 || rc=$?
if [ "$rc" = 10 ]; then r init >/dev/null; rc=0; echo "dump: the repository was made"; fi
if [ "$rc" != 0 ]; then echo "dump: the bucket was not read (restic exit $rc)"; exit 1; fi
r backup --host "$PGHOST" --stdin-filename app.dump --stdin-from-command -- pg_dump -Fc -Z0 "$PGDATABASE" | tail -4
r forget --host "$PGHOST" --keep-last 24 --keep-daily 7 --prune | tail -1
```

`pg_dump` reads the database as it was at one moment, however much is written meanwhile, and restic stores only what changed since the dump before.

**The database's pod** is its StatefulSet with one more container before the database, which mounts the database's volume and runs this:

```bash
#!/bin/bash
# Before the database starts. A data directory that holds a database is left as it is. An empty one is
# filled from the newest dump in the bucket, in a directory beside it that takes its name only when whole.
set -euo pipefail
if [ -s "$PGDATA/PG_VERSION" ]; then echo "first start: the data directory holds a database, left as it is"; exit 0; fi
r() { /tools/restic --insecure-no-password "$@"; }
rc=0; r cat config >/dev/null 2>&1 || rc=$?
if [ "$rc" = 10 ]; then echo "first start: no repository in the bucket, the database starts empty"; exit 0; fi
if [ "$rc" != 0 ]; then echo "first start: the bucket was not read (restic exit $rc), nothing is started"; exit 1; fi
when=$(r snapshots --latest 1 --json | sed -n 's/.*"time":"\([^"]*\)".*/\1/p')
if [ -z "$when" ]; then echo "first start: the repository holds no dump, the database starts empty"; exit 0; fi
new=$PGDATA.new; rm -rf "$new"; mkdir -p "$(dirname "$PGDATA")"
initdb -D "$new" --username=postgres --pwfile=<(printf '%s\n' "$POSTGRES_PASSWORD") --auth-local=trust --auth-host=scram-sha-256 >/dev/null
echo "host all all all scram-sha-256" >> "$new/pg_hba.conf"
pg_ctl -D "$new" -w -o "-c listen_addresses=''" start >/dev/null
r dump latest /app.dump | pg_restore -U postgres -d postgres --create --exit-on-error
pg_ctl -D "$new" -w -m fast stop >/dev/null
mv "$new" "$PGDATA"
echo "first start: the database was filled from the dump of $when"
```

The database's own container then finds a database and starts it. Nothing in the pod runs until the agent has its seat and the bucket, so a database whose bucket cannot be read waits, and does not start empty.

What the trial showed, with a database of 200,000 accounts and 38 MB:

- **A dump under load was one moment.** Four clients wrote 324,311 transactions in 75 seconds. A dump that began at the 60,813th and ended after the 144,167th was restored into a database of another name: it held 91,191 of them, and its four tables added up to the same sum, as they do only at one moment.
- **A job comes and goes on one seat.** Five jobs ran one after another on the same seat of the pool, each done 18 to 25 seconds after it was made, and the agent beside a job stopped with it. The bucket held 8 MB after five dumps of 19 to 35 MB.
- **The namespace was deleted with the database's volume, and came back.** Velero's backup took the objects and none of the volumes. Its restore brought back the StatefulSet, the jobs, the scripts and the Secret with the database's password, with a new, empty volume. The pod waited for a seat. 26 seconds after the pool's Secret was made again the database was up, filled from the newest dump, and every row of its four tables was the same as recorded before, by count, sum and checksum. The password of before opened it.
- **With the keeping device away, the database waited.** Its pod and volume were deleted and the pod made again while the device that keeps the bucket was off: the pod stayed before its first container for as long as it was looked at, the volume empty. 21 seconds after the device was on again the database was up, the same.
- **Velero warns of a finished job's volumes** unless the job's pods carry the note too: with it, the backup had no warning.

Know this of it. A dump is a moment: what the database wrote after the newest dump is lost with its volume. The dump is of one database and holds no role. The database's pod holds a seat for as long as it lives, and that seat can delete the dumps, as every seat of the namespace's pool can.

## A cluster that was taken

Somebody who takes a cluster holds what the cluster holds: with seats, the seats in its Secrets. This was tried as a drill on the test cluster, with Velero on seats, a keeping device outside the cluster, and a bucket of 1,027 keys and 1.3 GB that held the backups of the trials before, more than forty ([What was tried](#what-was-tried)). The numbers here are those of the first run; a second run, with released binaries, went the same way.

**What the attacker did.** One seat of the pool was copied out of the Secret to another machine, which ran the released agent on it and was ready ten seconds later. From there:

- It listed the whole bucket, and a seat reads what it lists: everything Velero backed up, the cluster's own Secrets as Velero stored them included.
- It wrote other bytes over five keys, deleted all 1,027 keys with two requests in one second, and stored three keys of its own.
- It was refused everything else. Another bucket of the same keeping device was answered as one that is not there, to list, to read and to write. Making a bucket and deleting the bucket were refused, and there is no setting of a bucket that a tool can change through S3, its history days included.

Velero in the cluster called its location `Unavailable` a minute later.

**What the owner did**, on the keeping device:

```bash
redundanet s3 status                      # which lending made how many changes
redundanet seats end velero-pods          # every seat the cluster held: which one was copied is not known
redundanet seats end velero-server
redundanet seats revoke                   # asks for the phrase
redundanet s3 history velero              # the states the bucket kept
redundanet s3 set-back velero --at 2026-12-24T11:57:30.943Z
```

- `s3 status` named the lending whose seats had made 1,035 changes.
- Two seconds after `seats end` the copied seat was refused its listing and a write (`403`). After `seats revoke` both hubs closed its channel in the same second, the storage servers refused its certificate, and its agent reached nobody.
- `set-back` took one second: the bucket had its 1,012 keys and 1.3 GB again, as at its last kept state before the attack.
- New seats were lent and put in the cluster's Secrets ([Changing what a cluster holds](#changing-what-a-cluster-holds)), Velero's location was `Available` again and listed its backups, and a namespace of three volumes that was then deleted came back from a backup made before the attack: the restore was `Completed`, and all 150 entries of the three volumes, 132 files of 28 MB together, were the same as recorded before the attack in content, owners and modes.

**What was lost, and what this does not cover.**

- **In that first run, what was stored after the last kept state.** The bucket came back with 1,012 of its 1,027 keys. The keeping device then kept the last state of each hour and of each day, and made none before a removal: the attack came 16 minutes into an hour, and a backup stored earlier in that same hour was not in the state the bucket went back to.
- **Now, nothing that was stored, when the attack is seen within a day.** The keeping device makes the bucket a state before a key is deleted or given other content, and `s3 history` says which states those are ([s3.md](s3.md#history)). In a third run of the drill, with a keeping device that does so, the attacker's seat began two seconds after Velero called a backup complete. Its first change made the bucket a state as Velero had left it, with all 1,148 keys, and there was another from two and a half seconds earlier, before the last file Velero wrote. The bucket was set back to the earlier of the two, and Velero listed that backup and restored it. Every such state is there for at least a day after the removal, and after that the first of each day for the history days: seen within a day an attack costs nothing that was stored, and seen later at most the day it began in. The day was not waited for on a cluster: the tests hold it. What these states cost is in [s3.md](s3.md#history): little on a schedule of once a day, and gigabytes of the allocation on one of once an hour.
- **Which state is the one before the attack is for the owner to say.** `s3 history` gives each state its time and its number of keys, and not who changed the bucket. In that run seven such states were made within ten seconds: one by Velero's last write, one by the attacker's first change, which is the bucket as it was, and five by what the attacker did next, four of them with all 1,148 keys and the attacker's bytes in some. The time of the first change that is not yours is what to go by: the state made at that time, or one before it.
- **After the history days there is nothing to go back to.** They are 7 unless you set more (`redundanet s3 history BUCKET --days N`, up to 3650), and only the keeping device sets them. An attack that nobody notices for longer than that has deleted the backups.
- **What was read, was read.** Ending a seat takes nothing back, and Velero's backups hold the cluster's Secrets.
- **A seat can fill the member's allocation**, and nothing stores then until a cleanup has run. That was not done in the drill.
- **Seats that write can delete.** A cluster that only restores can hold seats that only read ([A pod that only restores](#a-pod-that-only-restores)), which were refused every one of these changes.
- **With the keeping device in the cluster**, or with the twelve words in it, the attacker holds the member's keys, and none of the above stops them: that cluster is a member of its own ([below](#the-member-and-what-the-cluster-can-read)).

**With an issuer**, what the cluster holds is the issuer's file in one Secret and, in each pod, a seat that ends. Somebody who copies a seat out of a pod holds it until it ends, a day or less after it was signed, or until the issuer is ended. Somebody who reads the Secret signs seats of their own for that bucket, as many as they like, until the issuer is ended. What such a seat can do to the bucket is what is said above, and so is the way back, with the issuer's name in the place of the two lendings: `redundanet seats end NAME` has every seat the issuer signed answered nothing from that moment, and `redundanet seats revoke` has the storage servers and the hubs refuse them, with one revocation however many there were. The drill itself was not run again with an issuer; ending one and revoking it were tried ([What was tried](#what-was-tried)).

## The member, and what the cluster can read

The pod is a device of the member whose phrase or pairing it got, and a device reads everything its member stored ([security.md](security.md#what-a-lost-device-can-do)). Whoever controls the cluster controls the pod. So a cluster that should not be able to read your laptop's backups gets a member of its own, whose twelve words are then the cluster's own way back and are kept where the cluster's other recovery secrets are.

A pod on a seat is not such a device ([A seat in the phrase's place](#a-seat-in-the-phrases-place), [Velero with seats](#velero-with-seats)), whether the seat was lent ahead or signed by an issuer the pod asked ([An issuer in the cluster](#an-issuer-in-the-cluster)). A seat holds no key of the member, and neither does an issuer's file: it signs seats for the buckets it was appointed with, and for nothing else. Whoever controls the cluster then reads, writes and deletes in the bucket the seat was lent with, through the device that keeps it, and reads nothing else the member stored. The member's keys stay on the keeping device, outside the cluster, and a cluster that was taken is cut off from there: `redundanet seats end`, and `redundanet seats revoke` with the phrase ([Changing what a cluster holds](#changing-what-a-cluster-holds)). What was read while a seat was lent, was read.

In the pod, each container has only what it needs: the device's key is on a volume only the agent's container mounts, a seat's Secret is mounted in that container alone, as is the token a pod shows an issuer, the service account's token is in the `kubectl` container alone and can change nothing, and the restic container reads files as root with one capability and writes to none of your volumes unless the release is in restore mode ([the chart's README](../agent/deploy/chart/redundanet-backup/README.md#the-pod)). The S3 interface is on the pod's loopback and nothing outside the pod reaches it by the network. `kubectl exec` and `kubectl port-forward` do reach a pod's containers and its loopback, in the backup pod as in Velero's: the right to use them in that namespace is the right to read the cluster's backups, and through the device everything its member stored.

What the pod deletes, through restic's forget and prune or otherwise, is deleted as everything on the network is: the bucket keeps its earlier states for its history days ([s3.md](s3.md#history)), and after that the 7 days and the 30-day window apply ([backups.md](backups.md)). What someone who has taken a cluster on seats can do to its backups, and how they came back, was tried as a drill: [A cluster that was taken](#a-cluster-that-was-taken).

## Updates

The agent in the pod updates itself from the signed release index as on a laptop, on its own volume, and its container restarts with the new version ([agent/deploy/image](../agent/deploy/image/README.md#updates)): the image tag says where a device starts, not what it runs a month later. A backup that runs across that restart goes on: restic tries a request again. With `selfUpdate: false` the image decides, and a new version is a new `image.tag`.

restic and `kubectl` are the images the values name, and change when you change them.

An issuer does not update itself. It runs the image its file names, or with the chart the image the values name, and a new version is a new image there. The agents that a policy adds to a pod are started with `--no-update` and are the image the policy names, as with a pool.

## The image by its digest

The release key signs the release index, and the index names the archives of a release. It names no image. The image is built from those archives by the workflow `agent image`, and the files here and the chart name it by a tag, such as `ghcr.io/adefilippo83/redundanet:3.0.96`. A tag is a name in a registry: whoever can push there can point it at another image, and a pod that pulls by tag runs what it is given, with the phrase, the seat or the issuer's file it holds. Nothing in the pod checks an image against the signed index.

A digest names the image's bytes, and no registry can make it name others. The workflow says the digest of each image it pushed in the summary of its run, and the registry gives it for a tag:

```bash
docker buildx imagetools inspect ghcr.io/adefilippo83/redundanet:3.0.96 --format '{{.Manifest.Digest}}'
```

Before you trust a digest, hold the binary in that image to the signed index: take it out of the image by its digest and compare it with the one in the release's archive, whose hash the index gives ([agent/deploy/image](../agent/deploy/image/README.md#by-hand)). Then name the image by the digest. With the chart:

```bash
helm upgrade backup ./agent/deploy/chart/redundanet-backup -n web --reuse-values \
  --set image.digest=sha256:THE-64-HEX-DIGITS
```

`image.tag` is then not used. In a file of your own, and in a copy of the files of `agent/deploy`, it is the image's line: `image: ghcr.io/adefilippo83/redundanet@sha256:THE-64-HEX-DIGITS`. A digest is one release's image: with `selfUpdate: false`, and for an issuer and the agents a policy adds, a new version is a new digest.

A pod with a volume of its own runs the image's binary until the agent on that volume has updated itself, and from then on what the signed index names. A pod on a seat, the agents a policy adds and an issuer have no such volume and run the image, every time they start.

## What was tried

On one cluster (k3s 1.37 on one arm64 node, volumes of the local-path driver), with the released image 3.0.80, restic 0.20.0 and a test network of four storage servers:

- A namespace with a ConfigMap, a Secret, a service account, a role and its binding, a Service, an Ingress, two claims, a Deployment, a CronJob and a Job that had run; on the volumes, 150 MiB in 81 files and folders with owners 0, 33, 1000 and 4242, a file of mode 0600 in a folder of mode 0700, a link, an empty folder and a name with spaces.
- Install, pairing, the first backup by itself, backups by hand and on the schedule, `backup.keep`, a second backup asked for while one ran.
- The pod deleted in the middle of a backup: no lock left, and the next backup stored what was missing; `restic check --read-data` found no error. A lock left on purpose was taken off by the next backup.
- The agent's container restarted in the middle of a backup: the backup went on and was stored.
- The release uninstalled and installed again: the same device, on top of the same backups.
- The namespace deleted, with every volume and the device's own, and brought back as above from the twelve words: every one of the 81 files and folders the same in content, owner and mode, the 11 objects of the program there with the changes made by hand before the loss, the Job not run again, the CronJob running, the Service answering, and the first backup of the new pod stored 99 seconds after the namespace was made again.
- One file put back into its volume, and one object put back.
- An agent in a pod that updated itself to a later release.

Not tried: a cluster of several nodes, an amd64 node, another volume driver, a custom resource, a program installed with Helm, a namespace brought back on a cluster of another version, and volumes larger than these.

With Velero 1.19.0 and its AWS plugin 1.15.0, on the same kind of cluster and network, with the image 3.0.80 and, for `s3 make`, a build of the change that brought it:

- A program without volumes in two namespaces, with a custom resource and its definition, a cluster role and its binding and a priority class; a namespace of 24 ConfigMaps of random bytes, whose archive of 31 MB went to the bucket in parts; and the namespaces of the trial above, with their claims.
- Backups of two namespaces and of the whole cluster, two backups of a schedule, a backup deleted (its objects left the bucket), a namespace deleted and restored.
- The agent's container killed in the middle of a backup: the backup completed. Velero's pod killed in the middle of one: that backup is `Failed`, and the next one was whole.
- The phrase's Secret was in a backup of the whole cluster while it was there without the label, and in none with it.
- The whole state of the cluster removed, with every volume, and a new, empty cluster started on the same machine. Velero and the agent installed as above from the twelve words, the bucket taken over with the last backup still among the changes that waited in the lost device's root, and the last backup of the whole cluster restored: every namespace there again, the 20 objects of the trial's program the same with the changes made by hand before the loss, the 24 ConfigMaps the same byte for byte, the Service answering and the CronJob running, 99 seconds after Velero was installed on the new cluster. Velero counted 149 warnings, each for an object the new cluster had already.
- On that cluster, the namespace the chart backs up brought back the chart's way: 710 files and folders, which restic verified against the backup.
- Velero uninstalled and installed again from the two files: a third device, the bucket taken over again.
- A backup's log, its list of objects and a restore's results read with rclone through a forwarded port.

Not tried with Velero: its Helm chart, a pairing in Velero's pod, a backup that expires by its own time, a cluster on another machine or of another version, and another version of Velero.

With seats, on the same kind of cluster and network, with Velero 1.19.0 and a build of the change that brought `redundanet seats show` and these files. The device that kept the buckets was the released 3.0.84 on a laptop outside the cluster, which the pods reached through a hub's relay and directly.

- Velero's server on a seat, its node agent, the policy and the one that hands seats over, with pools of two, three and four seats. A namespace with one volume (35 MB to 320 MB in 205 files, with owners, modes and a link), one with three volumes, and the chart's namespace with two (229 MB, of which 3,100 files of a few bytes each).
- Backups with the files of volumes, and a namespace deleted with its volume and restored: the files the same in content, owners, modes and the link. Three volumes at once, and three pods on a pool of two: the third waited and was handed the first seat that came free. Velero's upkeep of two repositories. In every pod the agent started within a second of the pod and Velero's program three to four seconds after it, and nothing was typed in any pod.
- In the middle of a volume: a pod deleted by force, Velero's program in a pod killed, the agent in a pod killed, the keeping device killed for 45 seconds, and the one that hands seats over deleted while two pods held seats and a third waited. What each did is in [The files of volumes](#the-files-of-volumes). The pods were asked every two seconds which device they were, and at no moment were two living pods the same one.
- A backup of Velero's own namespace with the files of volumes: without the label it took five volumes of Velero's pods, the S3 key file among them, and with the label none.
- The seats changed between two backups, without the phrase, and the backup after it stored through the new ones. An agent started with the old Secret never said that it was ready. After `seats revoke --seat-file` the hubs refused its certificate.
- The whole state of the cluster removed, with every volume, and a new, empty cluster started on the same machine. Velero installed as above, with seats lent that minute: it listed its backups 73 seconds after. The last backup of the whole cluster restored, six volumes through a pool of three seats, in 19 minutes: the six volumes the same as recorded before the loss in content, owners and modes (303 MB in 4,200 files and folders), every namespace there again and their objects the same, and a backup stored after. The phrase was not typed and nothing was taken over. Velero counted 185 warnings, and left a folder `.velero` in each volume it had restored. The backup pod of the chart's release waited there for its device's claim, as [The cluster is gone](#the-cluster-is-gone) says.
- The chart's pod on a seat: the first backup by itself, stored 70 seconds after the install; the pod deleted, and the next one on the same seat and the same snapshots, which `restic check` read without an error; the namespace deleted with its volume and brought back with a seat and no phrase, the 206 files the same in content, owners and modes, 39 seconds after the namespace was made again.
- The chart's pod with the keeping device killed: a backup asked for by hand was answered `503`, waited a quarter of an hour and failed. A pod made meanwhile was not ready, and its events said what the agent waited for; when the keeping device was back it went on by itself and made its backup. restic killed in the middle of a backup, which left a lock, and the pod deleted by force in the middle of one with `backup.keep` set: each time the next backup stored what was missing and kept what the rule says, and `restic check` found no error.
- The other way, with the keeping device in Velero's pod: the pod made a device from the twelve words with `--seats 16`, the bucket was made, the phrase's Secret deleted, and a pool of four seats lent from the pod into a Secret. A backup of two namespaces with four volumes, on up to three pods at once; a namespace deleted with its three volumes and restored, the files the same in content, owners, modes and links; Velero's upkeep of the repositories, whose pod names the claim of the device's volume and mounts it in no container.
- A backup while the member's allocation was used up: Velero called it `Failed`, and the reason it gave was the agent's own words, with the numbers.
- A pod given no seat for longer than Velero waits, with a pool that held no seat and Velero's time set to three minutes for the trial: the pod waited with its program not started, Velero called the volume `Failed` and the backup `PartiallyFailed` after the three minutes, and removed the pod. With the pool back, the next backup completed.

With seats again, with released binaries: the image 3.0.85 in every pod, the released 3.0.85 on the keeping device and the files of that release's tag, on the same cluster and network. The volumes were smaller: twelve, of 2 MB to 229 MB, 397 MB together in 4,777 files and folders.

- Velero's server on a seat, with pools of two, three and six seats: backups, a namespace deleted with its volume and restored the same, three volumes on a pool of two, six pods at once on a pool of six, and Velero's upkeep of two repositories. Nothing was typed in any pod.
- In the middle of a volume: the pod deleted by force, Velero's program killed, the agent killed, the keeping device killed for 45 seconds, and the one that hands seats over deleted while two pods held seats and a third waited. Each did what [The files of volumes](#the-files-of-volumes) says.
- A pod given no seat for the three minutes the trial set: the volume `Failed` and the backup `PartiallyFailed`. And a pod that waited 23 minutes with Velero's own time, and stored its volume when the pool held seats again.
- The seats changed between two backups, without the phrase. An agent started with the old Secret never said that it was ready, and after `seats revoke --seat-file` one started with it was refused by the hubs too.
- The whole state of the cluster removed with every volume, and a new, empty cluster started on the same machine, twice. Velero listed its backups 75 seconds after it was installed with new seats. With the command of [The cluster is gone](#the-cluster-is-gone) the restore was `Completed` in 28 minutes, twelve volumes through a pool of three seats: every entry of every volume the same as recorded before the loss in content, owner, group, mode and link, every namespace and its objects, the cluster's own objects and two custom resources. Velero counted 149 warnings, each for an object the new cluster had already. The first time, without `--include-cluster-resources=true`, the restore was `PartiallyFailed`: the volumes and the namespaces were whole, and two custom resources with their definition, a cluster role and its binding were missing.
- The chart's pod on a seat, as the chart ships, which is from the image 3.0.84, and then with the image 3.0.85: the first backup by itself; the pod deleted, and the next one on the same seat and the same snapshots; the namespace deleted with its volume and brought back with a seat and no phrase, the 203 files the same in content, owners and modes, 27 seconds after the namespace was made again; restic killed in the middle of a backup, and the pod deleted by force in the middle of one with `backup.keep` set.

With a build of 3.0.86, on the same cluster and network, for [Any pod with a label](#any-pod-with-a-label), [A pod that only restores](#a-pod-that-only-restores) and [A cluster that was taken](#a-cluster-that-was-taken). The volumes were small, a few files to 28 MB.

- A pod with the label, a user, the key file's place, a container of its own before its program and a volume of its own: the cluster put the agent first, the pod was handed a seat seven seconds after it was made, the container before the program saw the key file, and the program, restic, made its repository and a snapshot. The key file belonged to the pod's user and to nobody else.
- Asked of the cluster without making anything: a labelled pod without the volume, without a user, as root, with a label that names no bucket, and in a namespace that was not named, each refused with its reason; a pod without the label left as it was; a pod with a note of its own for Velero, which kept it.
- Velero's backup of that namespace with the files of volumes: the program's two volumes and none of the device's three, with no warning. Then the namespace deleted with its volume and restored: everything came back but the pool's Secret, the pod waited for a seat, and three seconds after the Secret was made again it ran, with one agent in it and its volume as recorded.
- A pod on a seat that only reads: restic restored before the program started, and listed and checked the repository with `--no-lock`; with its lock, and to back up and to forget, it was refused, and the bucket had as many snapshots after as before.
- Velero on seats that only read, as [above](#a-pod-that-only-restores).
- An agent of 3.0.85 put back on the keeping device while seats were lent to read only: it said that it does not read the book of seats, answered no pod, the one on a seat that writes included, and left the file as it was. With the build back, both pods were answered again.
- The drill of [A cluster that was taken](#a-cluster-that-was-taken), with the released 3.0.85 as the attacker's agent.
- PostgreSQL 18.7 in a labelled pod with a job that dumps it, as [A database](#a-database) says.

With released binaries of 3.0.86, the same again: the image 3.0.86 in every pod, the released 3.0.86 on the keeping device and the files of that release's tag, on the same cluster and network. The files name the image of 3.0.85, and the labelled pod ran with that one too.

- The pod with the label was handed a seat six seconds after it was made, and restic saved its snapshot. The same pods as before were refused, each with its reason.
- Velero's backup of that namespace took the program's two volumes and none of the device's three, with no warning. The namespace was deleted with its volume and restored: the pod ran five seconds after the pool's Secret was made again, its volume as recorded.
- On a seat that only reads, restic restored, listed and checked with `--no-lock`, and was refused its lock, a backup and a forget. Velero on such seats refused a backup itself, restored a deleted namespace with its volumes, and its server was refused the files it stores about a restore, as [above](#a-pod-that-only-restores).
- `seats lend --read-only` was refused while the released 3.0.85 was kept beside the keeping device's agent, and named the file to remove. The released 3.0.85 put back on the keeping device while seats were lent to read only answered no pod and left the book as it was.
- PostgreSQL 18.7 in a labelled pod, as [A database](#a-database) says: a dump taken under load was one moment, the namespace came back from Velero's restore and the newest dump with every row as recorded, and with the keeping device away the pod waited and started nothing.
- The drill of [A cluster that was taken](#a-cluster-that-was-taken) a second time, with the released 3.0.86 as the attacker's agent and a bucket of 1,135 keys. The copied seat deleted every key within fifteen seconds of its start. It was refused two seconds after `seats end`, both hubs closed its channel in the second of `seats revoke`, `set-back` took one second, and Velero's location was `Available` seven seconds after the cluster had its new seats. A namespace of three volumes came back from a backup made before the attack, all 150 entries the same. A backup stored thirteen seconds before the attack, in the same hour, was lost, as the first time.

With a build of 3.0.88 on the keeping device, the released 3.0.86 as the attacker's agent and the image 3.0.86 in the pods, for what [History](s3.md#history) says of a state before a removal:

- The drill of [A cluster that was taken](#a-cluster-that-was-taken) a third time, on a bucket of 1,126 keys. The attacker's seat was lent for the drill under a lending of its own and run outside the cluster; it was not copied out of the cluster's Secret this time. Velero backed a namespace of two volumes up in half a minute and deleted or wrote over keys of its own six times as it went: six states, each a wait of about 1.2 seconds for one request. Two seconds after Velero called the backup complete, the attacker's agent wrote over five keys, which took six seconds since each waited for a state, deleted all 1,148 keys with two requests in four seconds and stored three of its own. The seat was ended 36 seconds after it began and was refused with `403`. `set-back` took two seconds. It was to the state from before Velero's last write, two and a half seconds older than the one the attacker's first change made: copies of the bucket at the two had 1,148 keys each and differed in one key of Velero's. Velero listed the backup, the namespace was deleted and restored from it, `Completed`, and the 13 entries of its volume were the same as recorded before the backup in content, owners and modes, a file written just before the backup among them.
- Two earlier builds failed that run, and are not what is released. One made such a state once a minute at most, the other five at once and then one a minute. Both times Velero's own removals during its backup had used that up, and what it stored in its last seconds was in no state when the bucket was emptied.

With an issuer, with a build of 3.0.96 in every pod and on the keeping device, on the same kind of cluster, which enforces network policies by itself, and a test network of three storage servers. The keeping device was outside the cluster unless a line says otherwise, and the volumes were small, a few files each.

- The issuer's two copies in a namespace, and a labelled pod: the cluster put the agent first, the pod had its seat a second after it first asked and was ready seven seconds after it was made, and restic stored a snapshot. Ten pods made at once were ten devices, each ready within 7 to 15 seconds, three given their seats by one copy and seven by the other.
- Refused by the issuer, asked from the node, which reaches a pod's address whatever a policy says: a question with no token, a token made for the cluster's own server, the token of a pod without the label, of a pod of another namespace, of a pod that was gone, of a pod that was gone with another of its name in its place, and a second key with the token of a pod that had asked that copy. The other copy gave that second key a seat ([Limits](#limits)). No token was in the issuer's log.
- The port: a labelled pod of the namespace reached it. A pod of the namespace without the label did not, nor did a labelled pod of another namespace.
- One copy of the issuer killed: three pods made after it were given their seats within seven seconds. Both copies taken away for an hour: the pods that had their seats went on, and one stored a snapshot at the end of the hour; a pod made meanwhile waited with its program not started, and was ready twelve seconds after the issuer was asked for again.
- A seat of one hour in a pod: signed again thirty minutes after it was made, for the same pod and the same key, with a token the cluster had made since. The agent was not started again, and the pod stored after it.
- A namespace named for an issuer with no ConfigMap: a labelled pod was refused with a reason that names the ConfigMap, and a pod without the label was made as ever. The same in Velero's namespace, for a pod of Velero's.
- The chart with `identity.issuer`: the first backup by itself, stored 14 seconds after the install, with no Secret of the member's mounted in the pod that backs up and none of the issuer's objects in the backup. The namespace deleted with its volume and brought back with the issuer's Secret and no phrase: the files the same in content, owners and modes, and the first backup of the new pod stored 47 seconds after the namespace was made again.
- [Velero with an issuer](#velero-with-an-issuer): Velero's server given the agent by the policy and its seat by the issuer; a backup of a namespace with a volume, completed in 16 seconds, for which the pod Velero made asked and was given a seat; the namespace deleted and restored, the files the same.
- Velero taken away with everything of its namespace, a new issuer appointed on the keeping device and the old one ended, and Velero installed again as above: it listed its backup about a minute later, and the restore with the location read-only was `Completed`, the files the same, 113 seconds after the first command.
- With the keeping device in Velero's pod: the device made from the twelve words, the bucket made, the issuer appointed in the pod with the phrase on the command's input and put into the Secret by the same line. A backup with a volume, the namespace deleted and restored the same, and the two pods Velero made for it given their seats by the issuer. Velero's upkeep of its two repositories ran by itself in the two hours after: each of its three pods asked the issuer, was given a seat and ended well.
- A labelled pod's namespace in Velero's backup with the files of volumes: the program's two volumes and none of the four the policy adds. The namespace deleted and restored: the ConfigMap and the namespace's label came back and the issuer's Secret did not, the issuer's pods and the program's waited, and 22 seconds after the Secret was made again the pod was ready, with one agent in it and its volume as recorded.
- An issuer ended and revoked on the keeping device: two seconds after `seats end` a pod's program was answered `403`, and a pod made after that was given a seat by the issuer and was never ready, since the keeping device answered it nothing. In the second of `seats revoke` the hub and the storage servers closed the connections of the sixteen seats of that issuer that were connected, with one revocation.
- The issuer changed for another, as [Changing what a cluster holds](#changing-what-a-cluster-holds) says. In a namespace set up from the files: the new Secret and ConfigMap, the issuer and the program started again, and the program's new pod asked the new key and was ready 35 seconds after the restart. With the chart: `helm upgrade` with the new key made the issuer's pods and the backup pod again, and the new pod stored a backup 8 seconds later. Each time the old issuer was ended after it, and the pod listed its snapshots.
- The pool and the one that hands seats over, as the sections above have them, with the same build: a labelled pod in a namespace named for a pool was handed its seat and stored.

With a second device that keeps the bucket, with a build of 3.0.96 in every pod and on both devices, which were outside the cluster, on the same cluster and network. The second device stood by with `--after 20s`.

- The chart with `identity.issuer.standbys`: the issuer's two copies were started with the second device's key, and the pod's agent said that it follows a bucket to one device.
- The device that kept the bucket killed, four times in three runs: the other kept it 25 to 30 seconds later, with its lending to the issuer, which `redundanet seats` listed there. restic in the pod read its repository again 27, 40, 69 and 77 seconds after the kill, with nothing done in the cluster, and a backup was stored through the device that had taken the bucket. The pod asked nothing at the moment of a kill: it found out at its next question to the device, which comes once a minute, and waited twenty seconds for an answer.
- The pod started again while the first device was away: the new pod asked the issuer, attached to the second device by itself and made its first backup 17 seconds after the restart.
- The first device back, and nothing run on it: it was attached to the second ten seconds after its start and stood by for the bucket by itself, with the second's twenty seconds, and the pod stayed where the bucket was. Then the second device was killed: the first took the bucket back by itself 30 seconds later, the pod followed it there, and a backup was stored through it. The second, started again, stood by in its turn eleven seconds after its start.
- `redundanet s3 take` on the first device while the second kept the bucket, twice: the pod followed 34 and 68 seconds later, and restic read on. The second device let the bucket go 27 seconds after the take and stood by for it by itself.
- A file stored through the second device was read back through the first with the bytes it had, and `restic check --read-data` at the end found no error in 25 snapshots, seven of them made through the second device.

With released binaries of 3.0.96, for an issuer and for a second device: the released binary on the devices outside the cluster and in every pod, and the files of that release's tag, on the same cluster and a test network made new. The issuer's pods that `issuer.yaml` makes ran the released image as pulled. Every other pod ran an image made by the release's Dockerfile from the released binary, with one certificate more: the test network serves its manifest under an authority of its own, which the released image does not know. The volumes were small, a few files each.

- A labelled pod had its seat a second after it first asked and was ready seven seconds after it was made, and restic stored a snapshot. Ten pods made at once were ten devices, all ready three seconds later, four given their seats by one copy of the issuer and six by the other.
- The issuer refused what it refused before, each with its reason, and the copy a pod had not asked gave a second key a seat ([Limits](#limits)). A labelled pod of the namespace reached the port and no other pod did. No token was in the issuer's log.
- One copy of the issuer killed: three pods made after it were ready within three seconds. Both copies taken away for an hour: the pods that had their seats went on, and one stored a snapshot at the end of the hour; a pod made meanwhile waited with its program not started, its agent's container started again by the cluster three times and asking with the one key each time, and was ready seven seconds after the issuer was asked for again.
- A seat of one hour in a pod: signed again thirty minutes after it was made, to the second, for the same pod and the same key, with a token the cluster had made since. The agent was not started again, and the pod stored after it.
- A namespace named for an issuer with no ConfigMap: a labelled pod was refused with a reason that names the ConfigMap, and a pod without the label was made as ever.
- The chart with `identity.issuer`: the first backup by itself, stored 21 seconds after the install, with no Secret of the member's mounted in the pod that backs up and none of the issuer's objects in the backup. The namespace deleted with its volume and brought back with the issuer's Secret and no phrase: the files the same in content, and the first backup of the new pod stored 45 seconds after the namespace was made again.
- [Velero with an issuer](#velero-with-an-issuer): a backup of a namespace with a volume, completed in 12 seconds, for which the pod Velero made asked and was given a seat; the namespace deleted and restored, the files the same. Then Velero taken away with everything of its namespace, a new issuer appointed on the keeping device and the old one ended, and Velero installed again: it listed its backup about a minute later, and the restore with the location read-only was `Completed`, the files the same, 110 seconds after the first command.
- A labelled pod's namespace in Velero's backup with the files of volumes: the program's two volumes and none of the four the policy adds. The namespace deleted and restored: the ConfigMap and the namespace's label came back and the issuer's Secret did not, and 15 seconds after the Secret was made again the pod was ready, with one agent in it and its volume as recorded. That backup took nearly three minutes, on a machine that was busy with the trial's other pods.
- The issuer changed for another, as [Changing what a cluster holds](#changing-what-a-cluster-holds) says. In a namespace set up from the files the program's new pod asked the new key and was ready 33 seconds after the restart. With the chart, `helm upgrade` with the same key left the issuer's pods as they were, and with the new key made them and the backup pod again: the new pod stored a backup 8 seconds later. Each time the old issuer was ended after it, and the pod listed its snapshots.
- An issuer ended and then revoked while its pods ran: restic in a pod of that issuer was refused two seconds after `seats end`, and a pod made then was given a seat by the issuer, which still had its file, and was answered nothing, so its program did not start. `seats revoke` with the phrase: within a twentieth of a second the keeping device, the storage devices and the hub closed the connections of the issuer's seats, and the pods of the other issuers went on.
- The pool and the one that hands seats over, with the released binary: a labelled pod in a namespace named for a pool was handed its seat, was ready eight seconds after it was made and stored.
- With a second device that stood by with `--after 20s`, and the chart with `identity.issuer.standbys`. The device that kept the bucket killed: the other kept it 21 seconds later, with its lending to the issuer; the pod's agent was attached to it 29 seconds after the kill and restic read its repository again a second after that, with nothing done in the cluster; a backup was stored through it. The pod started again while the first device was away: its first backup 17 seconds after the restart, through the second device. The first device back, and nothing run on it: attached to the second eleven seconds after its start, standing by for the bucket by itself. Then the second device killed: the first took the bucket back by itself 30 seconds later, the pod's agent was attached to it 66 seconds after the kill, and a backup was stored through it. `redundanet s3 take` on the first device while the second kept the bucket: the pod followed 33 seconds later. A file stored through the second device was read back through the first with the bytes it had, and `restic check --read-data` found no error.
- The chart with `image.digest`, with the digest of the released image 3.0.96 and a tag that names no image: the pod's agent ran that image, which the node had and did not pull again, and its first line said version 3.0.96.
- A pod that ran before the second device was named to the issuer did not follow: `helm upgrade` with the setting made the issuer's pods again and not the pod that backs up, which had its seat from before. With the first device killed it went on asking that one, and restic read nothing until the pod was started again, seventeen minutes later; then it asked the issuer, was told of the second device and attached to it. A pod on a seat of one hour whose issuer was started again with `--standby` while it ran was told of the device at its next signing, five minutes later, and said in its status that it follows a bucket to one device, with no restart. [An issuer in the cluster](#an-issuer-in-the-cluster) says both.

Not tried with a second device: the two minutes a device waits unless told otherwise, with a pod (outside a cluster a device took a bucket after them, RFC 0007); two devices that cannot reach each other, with a pod (tried outside a cluster, RFC 0007); a device that keeps the bucket inside the cluster; Velero; a pod of the pool, which follows nowhere.

Not tried with an issuer: a cluster of several nodes, and with it a node lost with one copy of the issuer and the network policy between nodes; a cluster whose network enforces no policy; an amd64 node; a seat of a day signed again in a pod; the drill of [A cluster that was taken](#a-cluster-that-was-taken); a database; with released binaries, the keeping device in Velero's pod, which was tried with a build.

No log of an agent in a pod, nor the keeping device's, has a bucket's name, a key or the text of a seat.

Not tried of a state before a removal: the day after which such states are thinned, and the first of a day that is kept from then on, which the tests hold and no cluster ran; a bucket of many more keys; restic, which makes one such state in a run by its lock; released binaries.

Not tried with seats: a cluster of several nodes; a volume of many gigabytes; of a database, a dump of more than tens of megabytes, its roles, a point in time between two dumps, a database other than PostgreSQL and one that an operator runs; an attacker who fills the allocation, or who waits longer than the history days; with released binaries, the keeping device in Velero's pod and the chart's pod while the keeping device is away for a quarter of an hour, which were tried with a build; Velero's other way of moving a volume's data, from snapshots; its Helm chart; and another version of Velero.

## Limits

- One namespace for each release, and nothing that belongs to the cluster as a whole. A custom resource is read and listed like any object, but its definition is the cluster's: put the definitions back first.
- Files are read while the program writes them. A database needs its own dump ([A database](#a-database)): one moment of one database, and what was written after the newest dump is lost with the volume.
- A claim that only one pod may mount (`ReadWriteOncePod`) cannot be mounted by the backup pod as well. A claim that one node may mount (`ReadWriteOnce`) is mounted on that node: on a cluster of several nodes the backup pod has to run where the program runs, which `affinity` in the values is for.
- The chart is in the repository and not in a chart registry.
- One pod keeps the bucket. Several pods that write to one bucket attach to it by a command a person runs ([s3.md](s3.md#a-bucket-shared-by-your-devices)); the chart does not do that.
- The pod's identity is given by a person or by a Secret a person makes. A cluster cannot make its own member.
- The S3 interface is for the pod's own containers. Another pod cannot reach it, here as everywhere ([s3.md](s3.md#limits)).
- On a seat: what the pod stores and reads waits while the device that keeps the bucket is away, and so does whatever of Velero's needs the bucket, such as deleting a backup or `velero uninstall`. With an issuer that names a device that stands by, the wait ends when that device has taken the bucket and the pod has found it there: about two and a half minutes after the first fell silent, or half a minute to a minute and a half with the twenty seconds `s3 standby --after 20s` sets, the longer for a pod that asked nothing meanwhile. A device that comes back stands by for the bucket by itself, and takes it back only once the device that took it has answered it. A seat from a Secret or a pool follows nowhere.
- On a seat: whoever reads the Secret holds the seat until it is ended. Ending takes the phrase to be for good, and a device keeps at most 256 revocations of one member ([Changing what a cluster holds](#changing-what-a-cluster-holds)).
- With an issuer: whoever reads its Secret signs seats until the issuer is ended, and appointing another takes the phrase. An issuer is one revocation of the 256, however many seats it signed.
- With an issuer: each copy remembers by itself which key it gave a pod. A token copied out of a living pod within its ten minutes is given a second key by the other copy, and by a copy that started again since. What that key opens is what the pod's own opens, for as long as a seat lasts.
- With an issuer: whoever may make a pod with the label in the issuer's namespace is given a seat. With `backup.objects` the chart's pod reads every Secret of its namespace to back it up, and the issuer's file is one of them, though it is left out of the backup. The namespace is the line, as it is for a Secret.
- With an issuer: the policy of its port needs a cluster network that enforces network policies. Where none does, every pod of the cluster reaches the port, and one without a token of a labelled pod of the namespace is still given nothing.
- With an issuer: one issuer answers the pods of one namespace.
- With Velero: the files of volumes need Kubernetes 1.36 or later.
- With Velero: the seats of a pool are a number, and a pod that finds none free waits ([The files of volumes](#the-files-of-volumes)). Whoever may make a pod with the label in Velero's namespace is handed a seat: the namespace is the line, as it is for a Secret.
- With Velero: many small files are slow to bring back. Velero asks for each by itself, and each is a request through the keeping device: about four files a second on the test cluster, where 3,100 files of a few bytes took most of a restore's 19 minutes.
- With Velero: a pod of Velero's that is deleted by force leaves its backup waiting until Velero's server and node agent are started again. That is Velero's own.
- With Velero: its client's commands that read a file out of the bucket do not work ([Using it](#using-it)).
- With Velero: the patches run the agent as the user of Velero's image, by numbers that are those of Velero 1.19.
- With a label: the pod says which user it runs as, and not root; a container that sets another user does not read the key file. Every labelled pod of a namespace is handed a seat of that namespace's pool.
- A seat that only reads still reads everything in its bucket. Tools that write when they read are refused there: restic wants `--no-lock`, and Velero does not call a restore complete ([A pod that only restores](#a-pod-that-only-restores)).
- A bucket that was emptied goes back to what it held the moment before, for at least a day after. Past that it goes back to a state it kept of that day, and what was stored after that state is lost; after the history days so is the rest ([A cluster that was taken](#a-cluster-that-was-taken)).
- Windows nodes are not built for.
