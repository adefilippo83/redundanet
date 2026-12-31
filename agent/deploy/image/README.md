# The RedundaNet 3 agent in a container

The agent needs no container: on a laptop and on a storage node it is one
binary under a service. This image is for the place where a container is
the only way to run a program: a pod, where the agent runs beside a
program that stores to S3, such as restic, and that program's backups
leave the pod encrypted and erasure coded like any other backup of the
member.

The image holds the released binary, at `/usr/local/bin/redundanet`, and
the certificate authorities the agent checks an HTTPS answer against, at
`/etc/ssl/certs/ca-certificates.crt`. There is no shell and no package in
it. It runs as user and group 65532, and what it starts is `redundanet
pod` ([cli.md](../../../docs/cli.md#node-commands)), which makes the
container a device and then runs the agent.

```
ghcr.io/adefilippo83/redundanet:VERSION     # a stable release, amd64 and arm64
ghcr.io/adefilippo83/redundanet:latest      # the newest stable release
```

A tag is a name in the registry, which whoever can push there can point
at another image, and the release key signs no image: it signs the index,
which names the archives the image is built from. To hold a pod to one
image, name it by its digest, `ghcr.io/adefilippo83/redundanet@sha256:...`,
after you have compared the binary in it with the release's
([By hand](#by-hand);
[kubernetes.md](../../../docs/kubernetes.md#the-image-by-its-digest)).
The workflow says each image's digest in the summary of its run.

The workflow `agent image` builds it when a stable release is published,
from that release's own Linux archives, and only when the signed release
index lists them with the hash they have. A release that is withdrawn
later keeps its image under its version, and `latest` moves on with the
next stable release.

## A pod

The agent's container and the program's share the pod's loopback, which
is the only place the S3 interface listens. Nothing outside the pod
reaches it.

For backing up a namespace there is a chart that writes such a pod, with
restic in it and a schedule: [deploy/chart](../chart/redundanet-backup/README.md),
and [kubernetes.md](../../../docs/kubernetes.md) for its use. For Velero
there is a patch that puts the agent beside its server:
[deploy/velero](../velero/README.md). What
follows is the pod by hand, for any other program.

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: redundanet-device}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Gi}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: backup}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector: {matchLabels: {app: backup}}
  template:
    metadata: {labels: {app: backup}}
    spec:
      securityContext: {fsGroup: 65532}
      containers:
      - name: redundanet
        image: ghcr.io/adefilippo83/redundanet:3.0.92
        args: ["--s3", "--s3-credentials", "/rn/credentials"]
        securityContext:
          runAsUser: 65532
          runAsGroup: 65532
          runAsNonRoot: true
          allowPrivilegeEscalation: false
          readOnlyRootFilesystem: true
          capabilities: {drop: [ALL]}
          seccompProfile: {type: RuntimeDefault}
        volumeMounts:
        - {name: device, mountPath: /data}
        - {name: s3, mountPath: /rn}
      - name: tool                      # yours: restic, a database's own backup, anything that stores to S3
        image: YOUR-TOOL
        env:
        - {name: AWS_SHARED_CREDENTIALS_FILE, value: /rn/credentials}
        - {name: RESTIC_REPOSITORY, value: "s3:http://127.0.0.1:4471/my-backups"}
        volumeMounts:
        - {name: s3, mountPath: /rn, readOnly: true}
      volumes:
      - name: device
        persistentVolumeClaim: {claimName: redundanet-device}
      - name: s3
        emptyDir: {medium: Memory}
```

`/data` is the device: its identity, with the member's secret, its
settings, and its own copy of the agent. Only the agent's container
mounts it. It needs a volume that outlives the pod; without one the
device is new at every start.

`--s3` turns the S3 interface on at each start, as `redundanet s3 on`
does, and `--s3-credentials` writes the device's S3 key pair to a file in
the form of an AWS credentials file, for its owner alone. The tool reads
it through `AWS_SHARED_CREDENTIALS_FILE` (restic does, tried with 0.20.0)
and is never given the device's volume: it holds the key pair of the
pod's port and nothing of the member. The file is the agent's user's, so
the tool runs as that user or as root. restic makes its bucket at `init`;
for a tool that expects its bucket to be there, `redundanet s3 make NAME`
in the agent's container makes it.
[s3.md](../../../docs/s3.md) says what the interface answers.

The volume has to be writable by user 65532. `fsGroup` sees to that on
the volumes that take it.

## One pod for a device

A device is one agent: only one process writes a device's root. A
container takes a lock on its volume before it touches it, and a second
container on the same volume waits, and says so in its log, until the
first is gone. So a rolling update, which starts the new pod before it
stops the old one, hands the device over by itself, and a second replica
waits for as long as the first runs. `replicas: 1` and `strategy:
Recreate` say what happens anyway. Two pods that should both run need a
volume each, and are two devices.

The lock is an advisory lock on the file `pod.lock` of the volume. A
volume that takes no such lock is said in the log and is not refused:
there, see that one pod mounts it (`ReadWriteOncePod` does that where the
cluster has it).

A device is started over by deleting its volume: the next pod is a new
device. `redundanet reset` is for a device whose agent a service runs.

## The identity

A device belongs to a member. A new container has no identity, and gets
one in one of three ways. None of them puts the phrase or a pairing code
in the pod's log.

**By pairing, from a device you have.** The agent starts and waits. In
the container, from your terminal:

```bash
kubectl exec -it deploy/backup -c redundanet -- redundanet identity pair
```

shows a code, and `redundanet device pair` on a device of yours that has
its identity asks for the code and for your phrase. The agent that waited
goes on by itself. The phrase never comes near the cluster. The code is
shown on your terminal and not in the log, because whoever reads a code
before you use it can make the pod a device of their own member.

**By the phrase, typed.** The same, with

```bash
kubectl exec -it deploy/backup -c redundanet -- redundanet identity init --from-phrase
```

which asks for the twelve words and keeps none of them.

**By the phrase, from a Secret.** For a pod nobody attends, and for a
cluster that is made again from nothing. The Secret holds the twelve
words under the key `phrase`:

```yaml
        args: ["--phrase-file", "/phrase/phrase", "--s3", "--s3-credentials", "/rn/credentials"]
        volumeMounts:
        - {name: phrase, mountPath: /phrase, readOnly: true}
      volumes:
      - name: phrase
        secret: {secretName: redundanet-phrase, optional: true}
```

The file is read once, by a volume that has no identity, and makes the
pod one more device of the phrase's member. It is not read again, so the
Secret can be deleted once the pod runs (`optional: true` lets the pod
start without it). A pod that has no identity and finds no file there
waits for it and does not end: it goes on when the Secret
is made, or when the device is given its identity from a terminal in the
container. Whoever can read that Secret while it is there can
read everything the member has stored: keep it for as short a time as
the cluster allows.

A new member is not made by `pod`: its phrase would have to be shown
somewhere. Make the member on a machine with a screen (`redundanet
setup`), and use its phrase or a pairing here. `--phrase-file` makes a
device with the client role.

## A pod on a seat

A pod can run on a seat instead of on the member's phrase
([docs/s3.md](../../../docs/s3.md#seats-for-devices-that-hold-no-key-of-yours)).
A seat is made ahead and lent with a bucket by the device that keeps
the bucket, which is a device of yours outside the pod; the pod holds no
key of the member, and reads and writes that bucket and nothing else of
the member's.

```yaml
        args: ["--seat-file", "/seat/seat", "--s3", "--s3-credentials", "/rn/credentials", "--s3-attach", "my-backups"]
```

`/seat/seat` holds one seat: one line of what `redundanet seats lend`
wrote. A file of several is refused, since each pod takes a seat of its
own. A pod that has no identity and finds no file there waits for it. At
a later start the pod goes on with the seat it took, with the file there
or not; where the file then holds another seat, the start stops and says
so, because a device that takes a seat starts with an empty volume.
`--seat-file` is not given with `--phrase-file` or `--seats`. Nothing of
the seat is logged.

The program beside the agent names the bucket the seat was lent with
(`--s3-attach`), and waits with `redundanet s3 ready` as it does beside
any agent that attaches by itself. It makes no bucket: a seat keeps
none.

The chart in `../chart` does this for the pod that backs up a namespace
(`identity.seatSecret`), and `../velero` for Velero's server and for the
pods Velero makes, each of which is handed a seat of a pool
([docs/kubernetes.md](../../../docs/kubernetes.md#a-seat-in-the-phrases-place)).
`redundanet seats show` says which device a seat is
without taking it, which is how a pool is handed out.

A pod can ask for its seat instead, where an issuer answers
([docs/s3.md](../../../docs/s3.md#seats-that-end)):

```yaml
        args: ["--seat-from", "redundanet-issuer:4474", "--issuer", "KEY", "--seat-token", "/token/token",
               "--s3", "--s3-credentials", "/rn/credentials", "--s3-attach", "my-backups"]
```

The pod has no identity when it starts and mounts nothing of the
member's: it makes a key, asks the issuer at that address, which has to
answer with the public key KEY, and is given a seat that ends by itself.
It asks again at half of the seat's life. `/token/token` is a token of
the pod's own that the cluster makes for that issuer (a projected
volume with the audience `redundanet-issuer:KEY`), read at each asking.
`--seat-from` is not given with `--phrase-file`, `--seats` or
`--seat-file`. `../issuer` has the issuer and the policies that add all
of this to a pod, and the chart does it with `identity.issuer`
([docs/kubernetes.md](../../../docs/kubernetes.md#an-issuer-in-the-cluster)).

## Another network

The image belongs to the network built into the binary. For another one,
`--join DESCRIPTOR` is added to the arguments: a volume that has joined
no network takes the descriptor at its first start. It is not taken
again at a later start, when the volume keeps the operator keys it has,
and a volume that has joined another network is refused. An invite is
not taken.

## Updates

An agent updates itself by replacing the file it runs from, and the
image's file is the image's. So the device keeps its own copy at
`/data/bin/redundanet`: the image's the first time, the image's again
whenever the image's is the later one (the copy it replaces stays as
`redundanet.old`), and otherwise the copy as the agent's own updates left
it. That copy is what runs, and it updates itself from the signed
release index as an agent on a laptop does: when it has installed a
release it exits, and the container's restart runs the new one. An image
tag therefore says where a device starts, not what it runs a month
later: `redundanet version` in the container is the image's, and
`redundanet status` says what runs.

To have the image decide, add `--no-update`: the image's own binary runs,
nothing is copied, and the agent looks for no release. A volume whose
copy is later than such an image's is refused, with both versions named:
a device is not put back to an earlier agent without a word.

## What an empty image lacks

The root can be read-only. The agent writes to `/data` alone; its
temporary files, which an empty image has no place for, go to
`/data/tmp`, emptied at each start. A container that has a writable
temporary directory keeps it.

The agent's commands run in the container by their name, with no shell:
`kubectl exec deploy/backup -c redundanet -- redundanet status`, `s3
status`, `restore list`. The page is on the pod's loopback: `kubectl
port-forward` reaches it, and `redundanet open --print` in the container
gives its link.

A pod whose `securityContext` names no group runs the agent with group 0,
since Kubernetes takes the user from the image and not the group;
`runAsGroup: 65532` as above gives it its own.

## By hand

`context.sh` beside this file makes the build context from a release's
two Linux archives, and takes an archive only when its hash is the one
the release index gives for that version and platform. Check the index's
signature first:

```bash
redundanet release verify --index releases/index.yaml
bash agent/deploy/image/context.sh 3.0.92 releases/index.yaml context
docker build --platform linux/amd64 --build-arg VERSION=3.0.92 -t redundanet:3.0.92 -f agent/deploy/image/Dockerfile context
```

It downloads the archives with `gh`, or takes them from the directory
`ARCHIVES` names; the certificate file is this machine's, or the one
`CA_FILE` names. The workflow runs the same script. The binary in a
published image is the release's own, byte for byte:

```bash
docker buildx imagetools inspect ghcr.io/adefilippo83/redundanet:3.0.92 --format '{{.Manifest.Digest}}'
id=$(docker create ghcr.io/adefilippo83/redundanet@sha256:THE-DIGEST-IT-PRINTED)
docker cp "$id":/usr/local/bin/redundanet . && docker rm "$id"
sha256sum redundanet    # and the same of the file in the release's archive
```

The archive is the one the signed index lists, with the hash the index
gives for it. What was compared is the image of that digest, and a pod
runs it when it names the image by that digest.

## Not built

- A new member made by `pod`, and a request to join by invite from a
  container.
- A storage device in a container has not been tried.
- Access to the S3 interface from another pod: it listens on loopback,
  here as everywhere.
- Several pods on one bucket without a person, in general: a bucket is
  kept by one device, and the others attach to it with `redundanet s3
  attach` ([s3.md](../../../docs/s3.md#a-bucket-shared-by-your-devices))
  or run on seats: handed to them from a pool (`../velero`, `../pods`)
  or asked of an issuer (`../issuer`).
- Windows containers.
