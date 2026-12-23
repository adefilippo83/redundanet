# The agent beside Velero

Two files that put the agent in the pod of [Velero](https://velero.io)'s
server, so that Velero's backups of a cluster's objects go to the network.
[kubernetes.md](../../../docs/kubernetes.md#with-velero) has the install,
the way back when the cluster is lost, what was tried and what is not
built.

- `device.yaml`: the claim for the device's volume, in the namespace
  `velero`.
- `sidecar.yaml`: a patch for Velero's Deployment
  (`kubectl -n velero patch deployment velero --patch-file sidecar.yaml`).
  It adds the agent's container ([deploy/image](../image/README.md)) as a
  sidecar, the volumes it needs, and the path of the S3 key file for
  Velero.

## What the patch changes in Velero's pod

| | |
| --- | --- |
| `redundanet` | a new container, started before Velero and stopped after it: the agent, with the S3 interface on the pod's loopback at `127.0.0.1:4471` |
| `velero` | reads its S3 key pair from the file the agent writes (`AWS_SHARED_CREDENTIALS_FILE`), on a volume in memory that it mounts read-only |
| the pod | is replaced, never run twice (`Recreate`): it is one device |

The device's volume is mounted by the agent's container alone. Velero
holds the key pair of the pod's port and nothing of the member.

The agent writes the key file for its owner alone, so it runs as the user
Velero runs as. Velero 1.19's image runs as user 1002 and group 1001, and
the patch has those numbers in `runAsUser`, `runAsGroup` and `fsGroup`.
For an image that runs as another user, change the three.

The patch gives the identity by `--phrase-file`, from a Secret named
`redundanet-phrase` that is read once and then deleted
([deploy/image](../image/README.md#the-identity)). For a network that is
not the one built into the agent, `"--join", "DESCRIPTOR"` goes at the
head of the arguments.

Velero is installed with `--no-secret` and
`s3Url=http://127.0.0.1:4471`, and makes no bucket: `redundanet s3 make`
in the agent's container does (from 3.0.81).
