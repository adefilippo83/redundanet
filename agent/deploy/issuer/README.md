# An issuer in the cluster

The files that have a cluster's pods ask for their seats. A device of
yours outside the cluster keeps the bucket and appoints an **issuer**; the
cluster holds the issuer's file in one Secret; and each pod that stores
through the agent asks the issuer for a seat when it starts. A seat ends
by itself, a day after it was signed unless you say otherwise, and the pod
asks for another before it does. No pool of seats is lent ahead, nothing
is handed to a pod, and nothing is run in one.
[kubernetes.md](../../../docs/kubernetes.md#an-issuer-in-the-cluster) has
the install, what was tried and the limits;
[rfcs/0007](../../../rfcs/0007-seats-that-end.md) has the design.

| File | What it is |
| --- | --- |
| `issuer.yaml` | the issuer: two copies of `redundanet issuer`, its account with one right, its address in the cluster, and the policy of its port |
| `pods.yaml` | the cluster adds the agent to any pod that carries the label `redundanet.com/bucket`, in the namespaces labelled `redundanet.com/seats=issuer`, and the agent asks the issuer of its namespace |
| `velero.yaml` | the same for Velero's pods: its server, and the pods it makes for the files of volumes and for its upkeep |
| `velero-server.yaml` | a patch for Velero's server: the place of the S3 key file and the label that asks for a seat. It adds no agent and mounts nothing of yours |
| `check.sh` | holds the files to their lines without a cluster (the workflow `chart`) |

They are in the place of the pool and of the one that hands seats over
([deploy/velero](../velero/README.md), [deploy/pods](../pods/README.md)),
which stay as they are: a namespace is set up one way or the other.
`pods.yaml` and `velero.yaml` need Kubernetes 1.36 or later, for the
policy by which a cluster changes a pod as it is made. The chart
`redundanet-backup` runs an issuer of its own with `identity.issuer`
([its README](../chart/redundanet-backup/README.md#with-an-issuer)) and
needs none of these files.

## What goes into the cluster

On the device that keeps the bucket:

```bash
redundanet s3 make BUCKET
redundanet seats appoint NAME --bucket BUCKET --out issuer.txt     # asks for the phrase
```

The command prints the issuer's public key, and `redundanet seats` prints
it again. In the namespace of the pods:

```bash
kubectl -n NAMESPACE create secret generic redundanet-issuer --from-file=issuer=issuer.txt
kubectl -n NAMESPACE label secret redundanet-issuer velero.io/exclude-from-backup=true
kubectl -n NAMESPACE create configmap redundanet-issuer --from-literal=key=KEY
rm issuer.txt
sed 's/namespace: velero/namespace: NAMESPACE/' issuer.yaml | kubectl apply -f -
```

- **The Secret is the one thing of yours the cluster holds.** Whoever
  reads it signs seats for the buckets the issuer was appointed with,
  until `redundanet seats end NAME` on the keeping device. It holds no key
  of your member, and the issuer's pods are the only ones that mount it.
  The label keeps it out of Velero's backups.
- **The ConfigMap is no secret.** It holds the issuer's public key, which
  the policies read to tell a pod which issuer to ask and which the
  cluster writes into the pod's token as the one it was made for. While it
  is not there, the policies change no pod, and refuse the pods they would
  have changed.

## The issuer

Two copies of one small program, which holds the issuer's file and
nothing else of the network: it joins none, stores nothing and updates
nothing. It listens on the pod's address, port 4474, and is the one
RedundaNet program that listens beyond its own machine. `--kubernetes` is
what lets it: nobody is given a seat for reaching the port.

What it asks of a pod, each time:

1. A token the cluster made for that pod and for this issuer. The policy
   has the cluster put one into the agent's container, good for ten
   minutes at a time. The issuer checks its signature against the
   cluster's public keys itself, and takes no token that was made for
   another audience, the cluster's own server included.
2. The pod the token names is read: it is in the issuer's own namespace,
   it is that pod and not a later one of its name, it carries the label
   `redundanet.com/seat`, and it is neither being deleted nor ended.
3. The key the pod asks with is the first one that copy of the issuer saw
   for the pod. A pod is one device: a token copied out of a pod is given
   no second key by the copy that answered the pod.

Its account in the cluster has one right: to read a pod of its own
namespace. It reads no Secret but its own file, runs nothing in a pod and
deletes none. The cluster's public keys are readable by every account.

The policy of its port lets in the pods of its namespace that carry the
label, and nothing else, on a cluster whose network enforces such
policies. The issuer does not go by it: a pod that reaches the port and
is not one of those is given nothing either. To tell whether the
cluster's network holds the policy, ask the port from a pod without the
label:

```bash
kubectl -n NAMESPACE run probe --rm -i --restart=Never --image=busybox -- nc -w 3 redundanet-issuer 4474
```

It ends with an error where the policy holds, and without one where
every pod reaches the port.

What the issuer's log says is which pod was given a seat and why another
was not. It holds no token, no text and no bucket.

## What a pod is given

By `pods.yaml`, in a namespace labelled `redundanet.com/seats=issuer`, a
pod that asks as in [deploy/pods](../pods/README.md#what-a-pod-writes); by
`velero.yaml`, a pod of Velero's:

| | |
| --- | --- |
| `redundanet` | the first container of the pod, started with `--seat-from redundanet-issuer:4474`, the issuer's key from the ConfigMap, and the place of the pod's token |
| a token | of the pod's own account, made by the cluster for the issuer and for ten minutes at a time, in the agent's container alone. It opens nothing in the cluster: the cluster's own server does not take it |
| what comes after it | starts when the agent has its seat and the bucket, which is when `redundanet s3 ready` says so |
| the label `redundanet.com/seat: wanted` | what the issuer reads on the pod, and what lets the pod reach the issuer's port |
| for Velero | a pod of Velero's is left out of backups whole (`velero.io/exclude-from-backup`); a program's own pod has the device's volumes named to Velero instead, and its own volumes stay in Velero's backups |

The agent has no identity when it starts and asks until it is answered:
a second after the first question, then two, four and every five
seconds. A pod that is refused says why in the agent's log, and
`kubectl describe pod` shows that the agent is not ready.

## When something is away

- **One copy of the issuer**: the other answers.
- **Both copies**: the pods that have their seats go on, for as long as
  their seats last. A pod that starts meanwhile waits, with its program
  not started, and goes on by itself when a copy is back.
- **The keeping device**: as with any seat, what a pod stores and reads
  waits.

## Ending it

On the keeping device, `redundanet seats end NAME` has every seat the
issuer signed answered nothing from that moment, and the ones it would
sign later too. `redundanet seats revoke` asks for the phrase and has the
storage servers and the hubs refuse them: one revocation for the issuer,
however many seats it signed. Then a new issuer is appointed under
another name, and its file and key replace the Secret and the ConfigMap
([kubernetes.md](../../../docs/kubernetes.md#changing-what-a-cluster-holds)).

## Limits

- Each copy remembers by itself which key it gave a pod. A token copied
  out of a living pod within its ten minutes is given a second key by the
  other copy, and by a copy that started again since. What that key opens
  is what the pod's own opens, for as long as a seat lasts.
- Whoever may make a pod with the label in the namespace is given a seat:
  the namespace is the line, as it is for a Secret.
- A network that does not enforce network policies lets every pod reach
  the issuer's port. Such a pod is still refused a seat.
- One issuer is for one namespace. Two namespaces are two Secrets, two
  ConfigMaps and `issuer.yaml` twice, with one appointment or with two.
