# The agent in any pod that asks for it

One file, `policy.yaml`: the cluster adds the agent to a pod that carries
the label `redundanet.com/bucket`, in the namespaces you name. The pod's
program then stores to S3 at `http://127.0.0.1:4471`, through a seat that
holds no key of yours.
[kubernetes.md](../../../docs/kubernetes.md#any-pod-with-a-label) has the
install, what was tried and the limits.

It is the same design as for the pods Velero makes
([deploy/velero](../velero/README.md)): the agent is a container of the
pod itself, it has no identity when it starts, and one small pod of the
namespace hands it a seat from a pool. Nothing of the cluster is reached
over its network.

The other way needs no pool and nothing that hands seats over: the pod
asks an issuer of its namespace for a seat that ends by itself
([deploy/issuer](../issuer/README.md), `pods.yaml` there). A pod writes
the same three things for both, and a namespace is labelled for one way
or the other: `redundanet.com/seats=on` for the pool of this folder,
`redundanet.com/seats=issuer` for an issuer.

## What a pod writes

Three things in its template, and two in its program's container:

```yaml
metadata:
  labels:
    redundanet.com/bucket: my-bucket      # the bucket its seat was lent with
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

## What the pod is given

| | |
| --- | --- |
| `redundanet` | the first container of the pod, before any the pod had, and stopped after the last: the agent, attached to the bucket the label names |
| what comes after it | starts when the agent has its seat and the bucket, which is when `redundanet s3 ready` says so. A container that runs before the program can read from S3 too, which is how a pod restores before it starts |
| the agent's user | the pod's own (`spec.securityContext.runAsUser`), because the agent writes the S3 key file for its owner alone. A container that sets another user of its own does not read that file |
| the label `redundanet.com/seat: wanted` | by which the one that hands seats over finds the pod |
| a note for Velero | `backup.velero.io/backup-volumes-excludes`, with the volumes of the device: the folder of a device and its key file are in no backup. The pod's own volumes stay in Velero's backups, and a note the pod already had is kept, with these names added |

A pod that carries the label and cannot be given the agent is refused,
and told what is missing: the volume, the user, a namespace that was not
named, or a label that names no bucket. Without that it would start, and
its program would find no S3 address.

## The seats

A pool is a namespace's. In the namespace of the pods, as for Velero's:

```bash
kubectl label namespace NAMESPACE redundanet.com/seats=on
kubectl -n NAMESPACE create secret generic redundanet-seat-pool --from-file=seats=pool.seats
kubectl -n NAMESPACE label secret redundanet-seat-pool velero.io/exclude-from-backup=true
kubectl -n NAMESPACE create configmap redundanet-seats --from-file=../velero/seats.sh
sed 's/namespace: velero/namespace: NAMESPACE/' ../velero/seats.yaml | kubectl apply -f -
```

`pool.seats` is the output of `redundanet seats lend NAME --bucket
BUCKET --count N`, on the device that keeps the bucket. Every pod of the
namespace that carries the label is handed a seat of that pool, so every
such pod reads and writes the buckets the pool was lent with: programs
that should not read each other's bucket go in namespaces of their own.
A pool lent with `--read-only` is for pods that only restore.

The one that hands seats over may delete a pod of that namespace, and
deletes one kind: a labelled pod that will not start again and is not
called ended ([../velero](../velero/README.md#the-one-that-hands-seats-over)),
such as a job's pod whose node was stopped before its program began. The
job makes another.

`check.sh` holds `policy.yaml` to the lines that must stay, without a
cluster. The workflow `chart` runs it.
