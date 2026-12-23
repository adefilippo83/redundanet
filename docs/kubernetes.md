# Back up a Kubernetes cluster

A namespace of a Kubernetes cluster can back itself up to the network: its objects, and the volumes you name. A pod in the namespace does it, with the agent in one container and restic in another, and what it stores leaves the pod encrypted and erasure coded like any other backup of a member. When the namespace is lost, or the whole cluster, it comes back on another cluster from the member's twelve words. This page is the install, what the pod does, and the way back, each as it was tried ([What was tried](#what-was-tried)).

It is built from three things: the agent's container image ([agent/deploy/image](../agent/deploy/image/README.md), from 3.0.80), the S3 interface ([s3.md](s3.md)) and a Helm chart, `redundanet-backup` ([agent/deploy/chart](../agent/deploy/chart/redundanet-backup/README.md)). The chart is used from a checkout of the repository, and needs Kubernetes 1.29 or later.

A cluster that runs Velero can keep Velero's backups on the network instead, with the agent beside Velero's server: [With Velero](#with-velero). That is for the objects of the whole cluster; the chart is for one namespace with the files of its volumes, and the two can run on one cluster.

| | The chart | Velero with the agent |
| --- | --- | --- |
| Backs up | one namespace: its objects and the files of the volumes you name | the objects of the whole cluster, or of the namespaces you choose |
| The files of volumes | yes, with restic | no ([Limits](#limits)) |
| Runs as | a pod of its own in the namespace | a container beside Velero's server |
| After a loss | [The namespace is gone](#the-namespace-is-gone) | [The cluster is gone](#the-cluster-is-gone) |
| What you keep outside the cluster | the member's twelve words | the member's twelve words |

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

[Velero](https://velero.io) backs up the objects of a whole cluster to an S3 bucket and restores them. With the agent beside Velero's server, in the same pod, that bucket is a bucket of the network: Velero is told an S3 address on the pod's loopback, and is otherwise the Velero you know. This is Velero for objects, as it was tried with Velero 1.19.0 and its AWS plugin 1.15.0 ([What was tried](#what-was-tried)). The files of volumes do not go this way yet ([Limits](#limits)): for those there is the chart above.

### Velero with the agent

It needs the `velero` program, the agent's image from 3.0.81, and two files of the repository, [agent/deploy/velero](../agent/deploy/velero/README.md).

```bash
velero install --provider aws --plugins velero/velero-plugin-for-aws:v1.15.0 \
  --bucket velero --no-secret --use-volume-snapshots=false \
  --backup-location-config region=redundanet,s3ForcePathStyle=true,s3Url=http://127.0.0.1:4471

kubectl -n velero create secret generic redundanet-phrase --from-file=phrase=FILE
kubectl -n velero label secret redundanet-phrase velero.io/exclude-from-backup=true
kubectl apply -f redundanet/agent/deploy/velero/device.yaml
kubectl -n velero patch deployment velero --patch-file redundanet/agent/deploy/velero/sidecar.yaml
kubectl -n velero rollout status deployment/velero

kubectl -n velero exec deploy/velero -c redundanet -- redundanet s3 make velero
kubectl -n velero delete secret redundanet-phrase
```

- **`--no-secret`.** Velero is given no key pair. The agent writes its own to a file in the pod's memory and the patch points Velero at it, so no Secret holds it, and a new device needs no new Secret. `region` is a word Velero asks for; any word does.
- **The patch** adds the agent to Velero's pod as a sidecar, with a volume of its own for the device ([One pod for a device](../agent/deploy/image/README.md#one-pod-for-a-device)), and has the pod replaced instead of run twice. The agent runs as the user of Velero's image, because the key file is for its owner alone: the numbers in the patch are those of Velero 1.19.
- **The identity** is the member's twelve words in a Secret, read once, as [above](#the-identity). Velero backs up Secrets, and whoever reads this one reads everything the member stored: the label keeps it out of every backup, and it is deleted once the pod runs. With `--phrase-file` in the patch and no Secret, a pod that has no identity waits and says so in its log (from 3.0.82; an earlier agent stopped, and the cluster started it again and again). It goes on by itself when the Secret is made, 75 seconds after on the test cluster, which is how long the cluster took to put the file into the pod, or when the device is given its identity from a terminal in the container. To pair instead, take `--phrase-file` and its value out of the patch's arguments.
- **The bucket.** Velero does not make its bucket, so `redundanet s3 make` does. Until it is there Velero calls its backup location `Unavailable`, and `Available` within a minute after.
- **Another network** than the one built into the agent: `"--join", "DESCRIPTOR"` at the head of the patch's arguments.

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

A backup that was cut off with its pod is `Failed` in Velero's list and the next one is whole. Its upload, when it was sent in parts, stays open in the bucket for six days ([s3.md](s3.md#what-is-answered)).

### The cluster is gone

What you need: the twelve words, a cluster, the `velero` program and the two files. Nothing of the old cluster is needed.

**1. Velero and the agent**, as [above](#velero-with-the-agent) up to the rollout. Not `s3 make`: the bucket is the lost one.

**2. The lost device's bucket, taken over.** The lost pod is the device with the set `s3:velero`, and after more than one loss the one whose set is the latest.

```bash
kubectl -n velero exec deploy/velero -c redundanet -- redundanet restore list
kubectl -n velero exec deploy/velero -c redundanet -- redundanet s3 copy velero velero --device DEVICE
```

No bytes move, and what the lost pod had stored last is there too ([s3.md](s3.md#a-bucket-of-another-device)).

**3. Velero finds its backups** in the bucket by itself, within a few minutes: `velero backup get`.

**4. The restore**, with the location read-only for its time, as Velero's own guide advises:

```bash
kubectl -n velero patch backupstoragelocation default --type merge -p '{"spec":{"accessMode":"ReadOnly"}}'
velero restore create --from-backup NAME --wait
kubectl -n velero patch backupstoragelocation default --type merge -p '{"spec":{"accessMode":"ReadWrite"}}'
kubectl -n velero delete secret redundanet-phrase
```

What comes back is what Velero restores: objects. A claim comes back empty, and a Job that had run does not come back. On a cluster that has things already, such as its own system objects, Velero leaves them as they are, and counts a warning for each that differs from the backup.

A namespace that the chart backs up is better left out of Velero's restore (`--exclude-namespaces`) and brought back the chart's way ([The namespace is gone](#the-namespace-is-gone)), which puts the files back before the programs start. Restored by Velero, its programs start on empty volumes, and its backup pod is a new device without an identity.

`velero uninstall` deletes Velero's namespace and the device's volume with it: Velero installed again is a new device, which takes the bucket over as in step 2.

## The member, and what the cluster can read

The pod is a device of the member whose phrase or pairing it got, and a device reads everything its member stored ([security.md](security.md#what-a-lost-device-can-do)). Whoever controls the cluster controls the pod. So a cluster that should not be able to read your laptop's backups gets a member of its own, whose twelve words are then the cluster's own way back and are kept where the cluster's other recovery secrets are.

From 3.0.84 an agent can also run on a seat, which holds no key of the member and reads and writes only the buckets it was lent with, on a device of yours that keeps them ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)). This chart and the Velero patch do not use seats yet: they give the pod the phrase, as above.

In the pod, each container has only what it needs: the device's key is on a volume only the agent's container mounts, the service account's token is in the `kubectl` container alone and can change nothing, and the restic container reads files as root with one capability and writes to none of your volumes unless the release is in restore mode ([the chart's README](../agent/deploy/chart/redundanet-backup/README.md#the-pod)). The S3 interface is on the pod's loopback and nothing outside the pod reaches it by the network. `kubectl exec` and `kubectl port-forward` do reach a pod's containers and its loopback, in the backup pod as in Velero's: the right to use them in that namespace is the right to read the cluster's backups, and through the device everything its member stored.

What the pod deletes, through restic's forget and prune or otherwise, is deleted as everything on the network is: the bucket keeps its earlier states for its history days ([s3.md](s3.md#history)), and after that the 7 days and the 30-day window apply ([backups.md](backups.md)). What someone who has taken the cluster can do to its backups has not been tried as a drill.

## Updates

The agent in the pod updates itself from the signed release index as on a laptop, on its own volume, and its container restarts with the new version ([agent/deploy/image](../agent/deploy/image/README.md#updates)): the image tag says where a device starts, not what it runs a month later. A backup that runs across that restart goes on: restic tries a request again. With `selfUpdate: false` the image decides, and a new version is a new `image.tag`.

restic and `kubectl` are the images the values name, and change when you change them.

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

## Limits

- One namespace for each release, and nothing that belongs to the cluster as a whole. A custom resource is read and listed like any object, but its definition is the cluster's: put the definitions back first.
- Files are read while the program writes them. A database needs its own dump.
- A claim that only one pod may mount (`ReadWriteOncePod`) cannot be mounted by the backup pod as well. A claim that one node may mount (`ReadWriteOnce`) is mounted on that node: on a cluster of several nodes the backup pod has to run where the program runs, which `affinity` in the values is for.
- The chart is in the repository and not in a chart registry.
- One pod keeps the bucket. Several pods that write to one bucket attach to it by a command a person runs ([s3.md](s3.md#a-bucket-shared-by-your-devices)); the chart does not do that.
- The pod's identity is given by a person or by a Secret a person makes. A cluster cannot make its own member.
- The S3 interface is for the pod's own containers. Another pod cannot reach it, here as everywhere ([s3.md](s3.md#limits)).
- With Velero: objects only. Velero moves the files of volumes in pods that it makes itself as it goes, and those have no agent beside them; that is not built.
- With Velero: its client's commands that read a file out of the bucket do not work ([Using it](#using-it)).
- With Velero: the patch runs the agent as the user of Velero's image, by numbers that are those of Velero 1.19.
- Windows nodes are not built for.
