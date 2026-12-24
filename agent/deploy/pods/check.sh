#!/usr/bin/env bash
# check.sh: what can be checked of policy.yaml without a cluster: the
# lines that must stay. The workflow `chart` runs it; docs/kubernetes.md
# says what was tried on a cluster.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "check.sh: $*" >&2; exit 1; }
f=$here/policy.yaml
v=$here/../velero

# What the agent is started with, as for Velero's pods.
grep -q '"--no-update"' "$f" || fail "policy.yaml: a device that lives as long as its pod runs the agent of its image"
grep -q '"--s3-attach", string(object.metadata.labels\["redundanet.com/bucket"\])' "$f" || fail "policy.yaml: the pod attaches by itself, to the bucket its label names"
grep -q '"s3", "ready"' "$f" || fail "policy.yaml: what comes after the agent starts when the agent says it is ready"
grep -q 'path: "/spec/initContainers/0"' "$f" || fail "policy.yaml: the agent is the first container of the pod, before the ones the pod had"
grep -q 'restartPolicy: "Always"' "$f" || fail "policy.yaml: the agent stays for as long as the pod"
grep -q 'mountPath: "/var/run/secrets/kubernetes.io/serviceaccount"' "$f" || fail "policy.yaml: an empty volume is over the place of the service account's token"
grep -q 'runAsNonRoot: true' "$f" || fail "policy.yaml: the agent does not run as root"
if grep -q 'runAsUser: [0-9]' <(sed -n '/^kind: MutatingAdmissionPolicy$/,/^---$/p' "$f" | grep -v '^#'); then fail "policy.yaml: the agent runs as the pod's user, and is given none of its own"; fi
if grep -v '^#' "$f" | grep -q 'seat-file\|phrase'; then fail "policy.yaml: a pod the cluster adds the agent to is handed its seat, and mounts none"; fi
grep -q 'jsonpatch.escapeKey("redundanet.com/seat"), value: "wanted"' "$f" || fail "policy.yaml: the pod carries the label that says it waits for a seat"

# No folder of a device is in a backup: the device's volumes are left out
# by name, in both ways the note is written, and the pod itself is not
# left out, since its own volumes are its program's.
[ "$(grep -c '"redundanet-pod-device,redundanet-pod-none,redundanet-s3"' "$f")" = 2 ] || fail "policy.yaml: the volumes of the device are left out of Velero's backups, on a pod with notes and on one without"
grep -q 'jsonpatch.escapeKey("backup.velero.io/backup-volumes-excludes")' "$f" || fail "policy.yaml: the note is Velero's backup-volumes-excludes"
grep -q 'object.metadata.annotations\["backup.velero.io/backup-volumes-excludes"\] + ","' "$f" || fail "policy.yaml: a note of the pod's own for Velero is kept"
if grep -v '^#' "$f" | grep -q 'exclude-from-backup'; then fail "policy.yaml: the pod of a program is not left out of Velero's backups whole: its own volumes would be left out with it"; fi

# The names: the volumes the policy adds are the ones the note names, the
# key file's place is the pod's own, and the label the one seats.sh looks for.
for n in redundanet-pod-device redundanet-pod-none; do
  grep -q "Object.spec.volumes{name: \"$n\"" "$f" || fail "policy.yaml: the volume $n is added"
done
if grep -q 'Object.spec.volumes{name: "redundanet-s3"' "$f"; then fail "policy.yaml: the place of the key file is the pod's own volume, which its program mounts"; fi
grep -q 'WANTS=${WANTS:-redundanet.com/seat=wanted}' "$v/seats.sh" || fail "seats.sh looks for another label than the policy gives"
grep -q 'AGENT=${AGENT:-redundanet}' "$v/seats.sh" || fail "seats.sh runs its command in another container than the policy adds"

# Only where it is asked for: by the pod's label, in a namespace that was
# named, and a pod that asked and was not given the agent is refused.
grep -q "'redundanet.com/bucket' in object.metadata.labels" "$f" || fail "policy.yaml: a pod asks with the label redundanet.com/bucket"
[ "$(grep -c 'redundanet.com/seats: "on"' "$f")" = 1 ] || fail "policy.yaml: the agent is added in the namespaces that carry redundanet.com/seats=on"
grep -q '^kind: ValidatingAdmissionPolicy$' "$f" || fail "policy.yaml: a pod that asks and cannot be given the agent is refused"
grep -q 'validationActions: \[Deny\]' "$f" || fail "policy.yaml: the refusal is a refusal"
[ "$(grep -c 'failurePolicy: Fail' "$f")" = 2 ] || fail "policy.yaml: a pod that cannot be looked at is not made"
grep -q "object.spec.initContainers.exists(c, c.name == 'redundanet')\"$" "$f" || fail "policy.yaml: a pod that asked and has no agent is refused"
grep -q 'runAsUser != 0' "$f" || fail "policy.yaml: the pod says which user it runs as, and not root"

# The same image in every file of this release.
img=$(grep -o 'ghcr.io/adefilippo83/redundanet:[0-9.]*' "$f" | sort -u)
[ "$(echo "$img" | wc -l | tr -d ' ')" = 1 ] || fail "policy.yaml names more than one image of the agent"
grep -q "$img" "$v/policy.yaml" || fail "policy.yaml and ../velero/policy.yaml name different images of the agent"

# seats.yaml is Velero's, with the namespace changed: every place that
# names the namespace is changed by the one command the page gives.
# (The label velero.io/exclude-from-backup stays, and is no namespace.)
[ "$(sed 's/namespace: velero/namespace: app/' "$v/seats.yaml" | grep -v '^ *#' | grep -v 'velero.io/' | grep -c 'velero' || true)" = 0 ] || fail "../velero/seats.yaml names Velero's namespace in a way the page's sed does not change"
[ "$(grep -v '^ *#' "$v/seats.yaml" | grep -c 'namespace: velero')" = 5 ] || fail "../velero/seats.yaml names its namespace in more or fewer places than five: read the page's sed again"
echo "check.sh: policy.yaml holds its lines"
