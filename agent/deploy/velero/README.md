# The agent beside Velero

The files that put the agent beside [Velero](https://velero.io), so that
Velero's backups go to the network: the objects of a cluster, and the
files of its volumes.
[kubernetes.md](../../../docs/kubernetes.md#with-velero) has the install,
the way back when the cluster is lost, what was tried and the limits.

There are two ways, by where the device that keeps Velero's bucket is.

| | The keeping device is outside the cluster | The keeping device is Velero's pod |
| --- | --- | --- |
| Velero's server | `seat.yaml`: the agent on a seat, from the Secret `redundanet-seat` | `device.yaml` and `sidecar.yaml`: the agent as a whole device, from the twelve words |
| What the cluster holds | seats, which open one bucket | the member's keys, on the device's volume |
| The pods Velero makes | `node-agent.yaml`, `policy.yaml`, `seats.yaml` and `seats.sh`, with the pool in the Secret `redundanet-seat-pool` | the same four |

Velero is installed with `--no-secret` and
`s3Url=http://127.0.0.1:4471`, and makes no bucket: `redundanet s3 make`
does, on the device that keeps it.

In both ways the pods Velero makes can ask an issuer for their seats
instead ([deploy/issuer](../issuer/README.md)): the cluster then holds the
issuer's file in one Secret, and there is no pool and nothing that hands
seats over. With the keeping device outside, Velero's server asks too,
and mounts no seat: `velero-server.yaml` there is in `seat.yaml`'s place,
and `velero.yaml` in `policy.yaml`'s, with `node-agent.yaml` of this
folder as it is. With the keeping device in Velero's pod, `device.yaml`
and `sidecar.yaml` stay, without `--seats`, and that pod appoints the
issuer, by one command a person runs
([kubernetes.md](../../../docs/kubernetes.md#velero-with-an-issuer)). A
cluster has `policy.yaml` or `velero.yaml`, not both.

## The files

- `seat.yaml`: a patch for Velero's Deployment. The agent
  ([deploy/image](../image/README.md)) is a sidecar that takes the seat
  in the Secret `redundanet-seat` at every start (`--seat-file`) and
  attaches to the bucket by itself (`--s3-attach`). Its folder ends with
  the pod: there is no claim.
- `device.yaml` and `sidecar.yaml`: the claim for a device's volume, and
  the patch that makes Velero's pod a whole device, from a Secret with the
  twelve words that is read once and then deleted. `--seats 16` has it
  make seats while the phrase is there, for the pods Velero makes.
- `node-agent.yaml`: a patch for Velero's node agent, with the place of
  the S3 key file. Velero copies it into every pod it makes for a
  volume's files.
- `policy.yaml`: a MutatingAdmissionPolicy and its binding. The cluster
  adds the agent to every pod Velero makes as it goes, with a folder that
  ends with the pod and a label that says the pod waits for a seat.
- `seats.yaml` and `seats.sh`: the one that hands seats over. One pod
  that reads the pool and gives each labelled pod a seat no other pod
  runs on.
- `check.sh`: what is checked of these files without a cluster, which is
  `seats.sh` against a made-up `kubectl` and agent. The workflow `chart`
  runs it.

Each file says at its head what is yours to change in it: the bucket's
name, the user and group of Velero's image, the namespace, and the
descriptor of a network that is not the one built into the agent.

## What a pod of Velero's is given

| | |
| --- | --- |
| `redundanet` | a container that starts before Velero's program and is stopped after it: the agent, with the S3 interface on the pod's loopback at `127.0.0.1:4471` |
| Velero's program | reads its S3 key pair from the file the agent writes (`AWS_SHARED_CREDENTIALS_FILE`), on a volume in memory that it mounts read-only |
| Velero's server pod | is replaced, never run twice (`Recreate`): it is one device, or one seat |

The agent writes the key file for its owner alone, so it runs as the user
Velero runs as. Velero 1.19's image runs as user 1002 and group 1001, and
the files have those numbers. For an image that runs as another user,
change them.

A pod the policy adds the agent to starts its program when `redundanet s3
ready` says that the bucket answers, which is after the pod was handed
its seat. The agent there has a read-only root and no capability, the
service account's token is not in its container, and it runs the agent of
its image (`--no-update`).

## The one that hands seats over

It needs Kubernetes 1.36: it is a shell from one image with `kubectl` and
the agent taken out of their own images, mounted as volumes. Its rights
are its namespace's: to read the pool's Secret, to list and read pods and
to delete one, and to run a command in them.

- It looks every two seconds at the pods that carry the label, and gives
  the first that waits the first seat no pod runs on, by piping the
  seat's line into `redundanet identity take` in that pod's agent
  container. A seat's text is in no argument and in no line of its log,
  which names pods and the first eight characters of a seat's device.
- A seat is free again when the pod that ran on it has ended or is gone,
  by the cluster's word. With more pods than seats the others wait, and
  the log says how many.
- It keeps which pod runs on which seat in its own memory. A new pod of
  it asks each pod that was there before it which device it is
  (`redundanet identity show`), and hands out nothing until each has
  answered, has ended or is gone.
- One pod it deletes: a pod that will not start again and that the
  cluster does not call ended. Its restart policy is `Never`, the agent's
  container has ended and the pod has no sandbox, which is what a node
  that was stopped and started leaves of a job's pod that was still
  before its own program. The cluster calls it `Pending` for good. It
  cannot be asked, and the seat it took is in its volume: left there, it
  keeps that seat, and after a new start of the one that hands seats over
  it stops every seat. After a minute as such (`DEAD`, in seconds) it is
  deleted, that pod and no other of its name, and what made it makes
  another. A pod that the cluster starts again, one that has a sandbox
  and one that is being deleted already are left alone. When the deletion
  is refused, the log names the pod and the command to delete it.
- A pod whose agent ran and is not running cannot be asked, and no seat
  is handed out until it answers, ends or is gone. That is so whatever
  the cluster counts of its restarts: a pod that was stopped with its
  node shows an agent that ended and no restart, until the node starts
  it again. Only a pod whose agent never started took no seat.
- It reads the pool again when the Secret changes: a pool replaced is
  followed without a restart. A line that is no seat is passed by and
  named by its number.
- One of it runs, and no more (`replicas: 1`, `Recreate`): two would give
  one seat to two pods.

`redundanet seats show` is how it knows which device a line
of the pool is, without taking it.
