#!/usr/bin/env bash
# check.sh: what can be checked of these files without a cluster: the
# lines that must stay. The workflow `chart` runs it; docs/kubernetes.md
# says what was tried on a cluster.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "check.sh: $*" >&2; exit 1; }
i=$here/issuer.yaml
p=$here/pods.yaml
v=$here/velero.yaml
s=$here/velero-server.yaml
old=$here/../pods/policy.yaml
go=$here/../../internal/issuer/kube.go
# code FILE: the file without its comments.
code() { grep -v '^ *#' "$1"; }
# The policy that changes a pod, without the one that refuses.
mut() { sed -n '/^kind: MutatingAdmissionPolicy$/,/^---$/p' "$1" | grep -v '^ *#'; }

# The issuer: one program with one file, and one right in the cluster.
grep -q 'command: \["/usr/local/bin/redundanet", "issuer"\]' "$i" || fail "issuer.yaml: the container is the issuer and not the agent"
grep -q 'args: \["--file", "/issuer/issuer", "--listen", ":4474", "--kubernetes"\]' "$i" || fail "issuer.yaml: the issuer answers the pods of its cluster, by their tokens (--kubernetes)"
if code "$i" | grep -q -- '--local'; then fail "issuer.yaml: an issuer that listens beyond its own machine asks for a token"; fi
grep -q 'replicas: 2' "$i" || fail "issuer.yaml: two copies"
[ "$(code "$i" | grep -c '^kind:')" = 6 ] || fail "issuer.yaml: an account, a role, its binding, the two copies, their address and the policy of its port"
if code "$i" | grep -q 'ClusterRole'; then fail "issuer.yaml: the issuer has no right in the cluster as a whole"; fi
[ "$(code "$i" | grep -c '^ *verbs:')" = 1 ] && grep -q '  verbs: \["get"\]' "$i" || fail "issuer.yaml: the issuer's account has one right, to read"
[ "$(code "$i" | grep -c '^ *resources: \[')" = 1 ] && grep -q '  resources: \["pods"\]' "$i" || fail "issuer.yaml: the issuer's account reads pods and nothing else"
[ "$(code "$i" | grep -c 'automountServiceAccountToken: false')" = 2 ] || fail "issuer.yaml: the account's token is mounted where the file says and nowhere else"
[ "$(code "$i" | grep -c 'secretName: redundanet-issuer')" = 1 ] || fail "issuer.yaml: one Secret, mounted by the issuer's pods"
grep -q 'velero.io/exclude-from-backup: "true"' "$i" || fail "issuer.yaml: the issuer's pods are in no backup"
grep -q 'runAsNonRoot: true' "$i" && grep -q 'readOnlyRootFilesystem: true' "$i" || fail "issuer.yaml: the issuer does not run as root, and writes nothing"

# Its port: the pods of its own namespace that carry the label.
grep -q 'policyTypes: \[Ingress\]' "$i" || fail "issuer.yaml: a network policy says what reaches the port"
grep -q -- '- {key: redundanet.com/seat, operator: Exists}' "$i" || fail "issuer.yaml: the port is reached by the pods that carry the label"
grep -q -- '- {protocol: TCP, port: 4474}' "$i" || fail "issuer.yaml: the policy names the issuer's port"
if code "$i" | grep -q 'namespaceSelector\|ipBlock'; then fail "issuer.yaml: the port is reached from the issuer's own namespace alone"; fi

# For another namespace, every place that names Velero's is changed by
# the one command the head of the file gives.
[ "$(sed 's/namespace: velero/namespace: app/' "$i" | code /dev/stdin | grep -v 'velero.io/' | grep -c 'velero' || true)" = 0 ] || fail "issuer.yaml names Velero's namespace in a way the file's sed does not change"
[ "$(code "$i" | grep -c 'namespace: velero')" = 7 ] || fail "issuer.yaml names its namespace in more or fewer places than seven: read the file's sed again"

# What the binary reads is what the files write: the label, and the
# audience of a pod's token.
grep -q 'const SeatLabel = "redundanet.com/seat"' "$go" || fail "the issuer reads another label than these files give"
grep -q 'return "redundanet-issuer:" + issuer.String()' "$go" || fail "the issuer takes a token made for another audience than these files ask for"

# The two policies that add the agent: what the agent is started with.
for f in "$p" "$v"; do
  n=$(basename "$f")
  grep -q '"--no-update", "--seat-from", "redundanet-issuer:4474", "--issuer", string(params.data.key), "--seat-token", "/token/token",' "$f" || fail "$n: the agent asks the issuer of its namespace, by the key the ConfigMap holds, with the pod's token"
  grep -q 'audience: "redundanet-issuer:" + string(params.data.key), expirationSeconds: 600, path: "token"' "$f" || fail "$n: the pod's token is made for the issuer and for ten minutes"
  [ "$(mut "$f" | grep -c 'name: "redundanet-pod-token", mountPath')" = 1 ] || fail "$n: the token is mounted in the agent's container alone"
  grep -q '"s3", "ready"' "$f" || fail "$n: what comes after the agent starts when the agent says it is ready"
  grep -q 'path: "/spec/initContainers/0"' "$f" || fail "$n: the agent is the first container of the pod"
  grep -q 'restartPolicy: "Always"' "$f" || fail "$n: the agent stays for as long as the pod"
  grep -q 'mountPath: "/var/run/secrets/kubernetes.io/serviceaccount"' "$f" || fail "$n: an empty volume is over the place of the service account's token"
  grep -q 'runAsNonRoot: true' "$f" || fail "$n: the agent does not run as root"
  if code "$f" | grep -q 'seat-file\|phrase\|secretName\|secret:\|Secret{'; then fail "$n: a pod that asks an issuer mounts no seat, no phrase and no Secret"; fi
  grep -q 'jsonpatch.escapeKey("redundanet.com/seat"), value: "wanted"' "$f" || fail "$n: the pod carries the label the issuer reads"
  grep -q '^  paramKind:$' "$f" && grep -q '^    kind: ConfigMap$' "$f" || fail "$n: the issuer's key comes from a ConfigMap"
  grep -q '^    name: redundanet-issuer$' "$f" || fail "$n: the ConfigMap is redundanet-issuer, of the pod's own namespace"
  # Deny would refuse every pod of the namespace while the ConfigMap is
  # not there, the issuer's own pods among them: the policy stands aside,
  # and the one that refuses names the pods that were not given the agent.
  grep -q 'parameterNotFoundAction: Allow' "$f" || fail "$n: without the ConfigMap the policy changes nothing, and refuses no pod that does not ask"
  if code "$f" | grep -q 'parameterNotFoundAction: Deny'; then fail "$n: without the ConfigMap every pod of the namespace would be refused"; fi
  grep -q '^kind: ValidatingAdmissionPolicy$' "$f" || fail "$n: a pod that should have the agent and was not given it is refused"
  grep -q "object.spec.initContainers.exists(c, c.name == 'redundanet')\"$" "$f" || fail "$n: a pod that has no agent is refused"
  grep -q 'validationActions: \[Deny\]' "$f" || fail "$n: the refusal is a refusal"
  [ "$(code "$f" | grep -c 'failurePolicy: Fail')" = 2 ] || fail "$n: a pod that cannot be looked at is not made"
  for vol in redundanet-pod-device redundanet-pod-none redundanet-pod-token; do
    grep -q "Object.spec.volumes{name: \"$vol\"" "$f" || fail "$n: the volume $vol is added"
  done
  if grep -q 'Object.spec.volumes{name: "redundanet-s3"' "$f"; then fail "$n: the place of the key file is the pod's own volume"; fi
done

# Any pod with a label: the agent runs as the pod's user, the pod is not
# left out of Velero's backups whole, and the device's volumes are.
grep -q '"--s3-attach", string(object.metadata.labels\["redundanet.com/bucket"\])' "$p" || fail "pods.yaml: the pod attaches to the bucket its label names"
if mut "$p" | grep -q 'runAsUser: [0-9]'; then fail "pods.yaml: the agent runs as the pod's user, and is given none of its own"; fi
[ "$(grep -c '"redundanet-pod-device,redundanet-pod-none,redundanet-pod-token,redundanet-s3"' "$p")" = 2 ] || fail "pods.yaml: the volumes of the device are left out of Velero's backups, on a pod with notes and on one without"
grep -q 'object.metadata.annotations\["backup.velero.io/backup-volumes-excludes"\] + ","' "$p" || fail "pods.yaml: a note of the pod's own for Velero is kept"
if code "$p" | grep -q 'exclude-from-backup'; then fail "pods.yaml: the pod of a program is not left out of Velero's backups whole"; fi
grep -q "'redundanet.com/bucket' in object.metadata.labels" "$p" || fail "pods.yaml: a pod asks with the label redundanet.com/bucket"
[ "$(grep -c 'redundanet.com/seats: issuer' "$p")" = 1 ] || fail "pods.yaml: the agent is added in the namespaces that carry redundanet.com/seats=issuer"

# The policy that refuses is one policy, in this folder and in ../pods:
# whichever file is applied last, a namespace of either way is known.
diff <(sed -n '/^kind: ValidatingAdmissionPolicy$/,$p' "$p") <(sed -n '/^kind: ValidatingAdmissionPolicy$/,$p' "$old") >/dev/null || fail "pods.yaml and ../pods/policy.yaml refuse by different policies of one name"
grep -q "in \['on', 'issuer'\]" "$p" || fail "pods.yaml: a namespace is named for an issuer or for a pool"

# Velero's pods: the user of Velero's image, Velero's bucket, in Velero's
# namespace, and in no backup.
grep -q 'runAsUser: 1002, runAsGroup: 1001, runAsNonRoot: true' "$v" || fail "velero.yaml: the agent runs as the user of Velero's image"
grep -q '"--s3-attach", "velero"\]' "$v" || fail "velero.yaml: the pod attaches to Velero's bucket"
grep -q 'jsonpatch.escapeKey("velero.io/exclude-from-backup"), value: "true"' "$v" || fail "velero.yaml: a pod of Velero's is in no backup"
[ "$(code "$v" | grep -c 'kubernetes.io/metadata.name: velero')" = 2 ] || fail "velero.yaml: the two policies are for Velero's namespace"
# The policy that changes a pod and the one that refuses know the same pods.
for l in velero.io/pod-volume-backup velero.io/pod-volume-restore velero.io/data-upload velero.io/data-download velero.io/repo-name redundanet.com/seat; do
  [ "$(code "$v" | grep -c "k == '$l'")" = 2 ] || fail "velero.yaml: a pod with the label $l is one of Velero's, to both policies"
done

# Velero's server: the label and the key file's place, and nothing of the
# member's.
grep -q 'redundanet.com/seat: wanted' "$s" || fail "velero-server.yaml: the server's pod carries the label the policy and the issuer read"
grep -q 'velero.io/exclude-from-backup: "true"' "$s" || fail "velero-server.yaml: the server's pod is in no backup"
grep -q 'type: Recreate' "$s" || fail "velero-server.yaml: one pod is one device"
grep -q 'emptyDir: {medium: Memory}' "$s" || fail "velero-server.yaml: the key file is in the pod's memory"
if code "$s" | grep -q 'initContainers\|secret\|fsGroup\|seat-file\|phrase'; then fail "velero-server.yaml: the patch adds no agent and mounts nothing of the member's"; fi

# The same image in every file of this release.
img=$(cat "$i" "$p" "$v" | grep -o 'ghcr.io/adefilippo83/redundanet:[0-9.]*' | sort -u)
[ "$(echo "$img" | wc -l | tr -d ' ')" = 1 ] || fail "the files name more than one image of the agent"
[ "$(cat "$i" "$p" "$v" | grep -c 'ghcr.io/adefilippo83/redundanet:')" = 3 ] || fail "each of the three files names the agent's image once"
grep -q "$img" "$old" || fail "these files and ../pods/policy.yaml name different images of the agent"
echo "check.sh: the issuer's files hold their lines"
