# redundanet-backup

A Helm chart that backs up one namespace of a Kubernetes cluster to a
RedundaNet network: the namespace's objects and the volumes you name. One
release is one pod, in the namespace it backs up. The page that goes with
it, with the way to bring a lost namespace back from the twelve words, is
[docs/kubernetes.md](../../../../docs/kubernetes.md).

```bash
helm install backup agent/deploy/chart/redundanet-backup -n web \
  --set 'backup.volumes={web-data,web-uploads}'
```

The chart is used from a checkout of this repository. It needs Kubernetes
1.29 or later, for sidecar containers.

## The pod

| Container | Image | What it does | Runs as |
| --- | --- | --- | --- |
| `device` (once, at the start) | restic's | gives the device's volume to the agent's user | root, with `CHOWN` and `FOWNER` |
| `agent` (sidecar) | [the agent's](../../image/README.md) | the device: its S3 interface on the pod's loopback, port 4471 | 65532, no capability |
| `kubectl` (sidecar) | the Kubernetes project's | `kubectl proxy` on the pod's loopback, port 8001, for reading only | 65532, no capability |
| `restic` | restic's | reads the objects and the volumes, and runs restic on a schedule | root, with `DAC_READ_SEARCH` |

Who holds what:

- The device's volume, with the device's key, is mounted in the agent's
  container alone.
- The service account's token is mounted in the `kubectl` container alone.
  The account reads the objects of its namespace, Secrets included, and
  can change none.
- The S3 key pair is a file the agent writes on a volume kept in memory,
  which the restic container reads.
- The restic container is root so that it reads files of every owner. It
  keeps one capability, the one that reads past a file's permissions, has
  a read-only root, and mounts the volumes it backs up read-only. With
  `restore: true` the volumes are writable and it also sets owners and
  modes.

The pod that backs up sets no `fsGroup`: where a volume driver applies
one, it would change the group of every file on the volumes the pod backs
up. The `device` container gives the agent its volume instead.

The agent and `kubectl` are sidecar containers, so they start before
restic and are stopped after it: a restic that is told to stop still
reaches its bucket and takes its lock off the repository.

## Values

| Key | Default | |
| --- | --- | --- |
| `image.repository`, `image.tag` | the agent's image, the chart's `appVersion` | where the device starts; the agent then updates itself on its volume |
| `image.digest` | empty | the image by its digest, `sha256:` and 64 hex digits, in the tag's place: a tag is a name a registry can point at another image ([The image by its digest](../../../../docs/kubernetes.md#the-image-by-its-digest)) |
| `selfUpdate` | `true` | `false`: the image decides the version (`--no-update`) |
| `network.descriptor` | empty | another network than the one built into the agent |
| `identity.phraseSecret` | empty | a Secret with the twelve words under the key `phrase`, read once |
| `identity.seatSecret` | empty | in the phrase's place: a Secret with one seat under the key `seat`, read at every start ([On a seat](#on-a-seat)) |
| `identity.issuer.secret`, `identity.issuer.key` | empty | in the phrase's place too: a Secret with an issuer's file under the key `issuer`, and the issuer's public key. The chart runs the issuer, and the pod asks it for its seat ([With an issuer](#with-an-issuer)) |
| `device.size`, `device.storageClass` | `1Gi`, the cluster's default | the device's volume |
| `device.existingClaim` | empty | a claim made by hand, in place of the chart's |
| `backup.bucket` | `cluster` | the bucket restic keeps its repository in |
| `backup.every` | `6h` | a backup at the start, then this long after the last one ended |
| `backup.objects` | `true` | the namespace's objects |
| `backup.volumes` | none | claims of the namespace to back up, by name |
| `backup.keep` | empty | flags of `restic forget`; empty keeps every backup |
| `restore` | `false` | `true`: no backup, and the volumes writable |
| `restic.image`, `kubectl.image` | `restic/restic:0.20.0`, `registry.k8s.io/kubectl:v1.37.4` | the tools beside the agent |
| `agent.resources`, `restic.resources`, `kubectl.resources` | none | |
| `imagePullSecrets`, `nodeSelector`, `tolerations`, `affinity` | none | |

The claim of the device's volume is kept when the release is uninstalled
(`helm.sh/resource-policy: keep`): a release installed again under the
same name is the same device.

## On a seat

With `identity.seatSecret` the pod is no device of its own. It runs on a
seat that a device of yours outside the cluster lent
([docs/kubernetes.md](../../../../docs/kubernetes.md#a-seat-in-the-phrases-place)):
it holds no key of the member, keeps no bucket, and stores to the bucket
the seat was lent with, which is `backup.bucket`. What changes in the pod:

- the agent is started with `--seat-file` and `--s3-attach`, and restic
  starts when `redundanet s3 ready` says that the bucket answers;
- the device's folder is an empty volume that ends with the pod, and the
  chart makes no claim: `device.size` and `device.storageClass` are not
  used, and `device.existingClaim` is refused;
- the Secret is mounted in the agent's container alone, stays, and is
  left out of the backup;
- restic takes off only the locks it counts as stale itself, since the
  bucket may be lent to more than this pod.

## With an issuer

With `identity.issuer.secret` and `identity.issuer.key` the pod runs on a
seat that nobody lent it ahead: it asks an issuer for one at every start,
and the seat ends by itself
([docs/kubernetes.md](../../../../docs/kubernetes.md#an-issuer-in-the-cluster)).
The pod is as [on a seat](#on-a-seat), with these differences:

- the release has six more objects, the issuer's: two copies of
  `redundanet issuer` with the Secret mounted, an account that may read a
  pod of the namespace and nothing else, an address in the cluster
  (`RELEASE-issuer`, port 4474), and a network policy that lets in the
  pods of the namespace that carry the label `redundanet.com/seat`;
- the agent is started with `--seat-from`, `--issuer` and `--seat-token`,
  and the pod carries that label and a token of its own, which the cluster
  makes for the issuer and for ten minutes at a time, in the agent's
  container alone;
- the pod that backs up mounts no Secret of yours: the issuer's is mounted
  by the issuer's pods alone, stays, and is left out of the backup. With
  `backup.objects` the `kubectl` container reads every Secret of the
  namespace, as before, and that one is among them;
- the issuer's objects carry the release's labels and are left out of the
  backup with the rest of the release. Its pods are the one place a
  `fsGroup` is set, for the issuer's file: they back up nothing.

The issuer runs the image the values name and does not update itself: a
new version is a new `image.tag`, or a later chart. It reads its file
once, when it starts: for another issuer, make the Secret again from the
new file and give the release the new key (`helm upgrade --reuse-values
--set identity.issuer.key=KEY`), which makes the issuer's pods and the
backup pod again.

The pod, the issuer's pods and the claim of a device's volume carry the
label `velero.io/exclude-from-backup`: a Velero on the same cluster takes
no folder of a device into its backups. Your own volumes are not touched
by it: Velero backs them up from your own pods.

## The files

`files/run.sh` is the schedule, `files/backup.sh` one backup,
`files/objects.sh` reads the namespace's objects through the proxy,
`files/own.jq` leaves out the Secret the pod's identity came from (the
phrase's, the seat's or the issuer's), and
`files/objects.jq` turns the rest into what `kubectl apply` takes back.
`files/restic` and `files/backup` are the two commands the container has
on its path. They are plain `sh` for the tools restic's image has
(busybox, jq).

## Checking it

```bash
bash agent/deploy/chart/check.sh
```

needs helm and jq, and no cluster: helm reads the chart and renders it in
each of its settings, and the jq program is run on lists as a cluster
gives them, against known answers. The workflow `chart` runs it. What was
tried on a cluster is in [docs/kubernetes.md](../../../../docs/kubernetes.md).
