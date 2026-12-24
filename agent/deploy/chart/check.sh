#!/usr/bin/env bash
# check.sh: what can be checked of the chart without a cluster. helm reads
# it and renders it in each of its settings, the two refusals are refused,
# the scripts parse, and the jq program that turns a cluster's objects into
# what `kubectl apply` takes back gives known answers. Needs helm and jq.
# The workflow `chart` runs it; docs/kubernetes.md says what was tried on a
# cluster.
set -euo pipefail
cd "$(dirname "$0")/redundanet-backup"
fail() { echo "check.sh: $*" >&2; exit 1; }
t() { helm template backup . --namespace web --kube-version 1.31.0 "$@"; }
count() { grep -c "$1" || true; }

helm lint . >/dev/null || fail "helm lint"

out=$(t)
[ "$(printf '%s\n' "$out" | count '^kind:')" = 6 ] || fail "the defaults make six objects"
printf '%s\n' "$out" | grep -qE '^ +fsGroup:' && fail "a pod with fsGroup would change the group of the files it backs up"
[ "$(printf '%s\n' "$out" | count '^ *restartPolicy: Always$')" = 2 ] || fail "the agent and kubectl are sidecar containers"
printf '%s\n' "$out" | grep -q 'add: \[DAC_READ_SEARCH\]' || fail "restic reads and does nothing else"
printf '%s\n' "$out" | grep -q 'image: "ghcr.io/adefilippo83/redundanet:3\.' || fail "the agent's image is the chart's appVersion"
[ "$(printf '%s\n' "$out" | count 'velero.io/exclude-from-backup: "true"')" = 2 ] || fail "the pod and the device's claim are in no backup of Velero's"

out=$(t --set backup.objects=false --set 'backup.volumes={data}')
[ "$(printf '%s\n' "$out" | count '^kind:')" = 3 ] || fail "without objects there is no account, role or binding"
printf '%s\n' "$out" | grep -qE '^ +- name: kubectl$' && fail "without objects there is no kubectl container"
[ "$(printf '%s\n' "$out" | count 'claimName: "data", readOnly: true')" = 1 ] || fail "a volume is mounted read-only"

out=$(t --set restore=true --set 'backup.volumes={data,uploads}')
[ "$(printf '%s\n' "$out" | count 'readOnly: false}')" = 4 ] || fail "a restore mounts the volumes writable"
printf '%s\n' "$out" | grep -q 'add: \[CHOWN, DAC_OVERRIDE, FOWNER, DAC_READ_SEARCH\]' || fail "a restore sets owners and modes"

out=$(t --set identity.phraseSecret=p --set network.descriptor=rn3:net:x --set selfUpdate=false --set device.existingClaim=mine)
[ "$(printf '%s\n' "$out" | count '^kind: PersistentVolumeClaim')" = 0 ] || fail "a claim made by hand is not made again"
for want in '- --join' '- "rn3:net:x"' '- --phrase-file' '- --no-update' 'claimName: mine' 'optional: true'; do
  printf '%s\n' "$out" | grep -qF -- "$want" || fail "missing from the pod: $want"
done

# A pod on a seat: no phrase, no claim, the bucket named at start, and
# restic held back until the bucket answers.
out=$(t --set identity.seatSecret=s --set backup.bucket=ns-web)
[ "$(printf '%s\n' "$out" | count '^kind:')" = 5 ] || fail "a pod on a seat has no claim: five objects"
[ "$(printf '%s\n' "$out" | count '^kind: PersistentVolumeClaim')" = 0 ] || fail "a pod on a seat has no claim"
for want in '- --seat-file' '- /seat/seat' '- --s3-attach' '- "ns-web"' 'secret: {secretName: "s", optional: true}' \
  'exec: {command: ["/usr/local/bin/redundanet", "s3", "ready"]}' '{name: SEAT_SECRET, value: "s"}' '{name: seat, mountPath: /seat, readOnly: true}'; do
  printf '%s\n' "$out" | grep -qF -- "$want" || fail "missing from a pod on a seat: $want"
done
[ "$(printf '%s\n' "$out" | count '{name: seat, mountPath: /seat')" = 1 ] || fail "the seat is mounted in the agent's container alone"
printf '%s\n' "$out" | grep -qF -- '--phrase-file' && fail "a pod on a seat is given no phrase"
printf '%s\n' "$out" | grep -qE '^ +fsGroup:' && fail "a pod on a seat has no fsGroup either"
printf '%s\n' "$out" | awk '/- name: device$/{getline; getline; getline; print}' | grep -q 'emptyDir' || fail "the folder of a pod on a seat ends with the pod"
out=$(t)
for not in '--seat-file' '--s3-attach' 'startupProbe' '/seat'; do
  printf '%s\n' "$out" | grep -qF -- "$not" && fail "a pod from the phrase or a pairing has no $not"
done
if t --set identity.seatSecret=s --set identity.phraseSecret=p >/dev/null 2>&1; then fail "a seat and the phrase together are refused"; fi
if t --set identity.seatSecret=s --set device.existingClaim=mine >/dev/null 2>&1; then fail "a seat and a claim together are refused"; fi

if t --set backup.objects=false >/dev/null 2>&1; then fail "nothing to back up is refused"; fi
t --set backup.objects=false --set restore=true >/dev/null || fail "a restore begins without the volumes"
if helm template backup . --kube-version 1.28.0 >/dev/null 2>&1; then fail "a cluster without sidecar containers is refused"; fi

# The ConfigMap carries the scripts as the files have them.
for f in run.sh backup.sh objects.sh restic backup; do sh -n "files/$f" || fail "files/$f does not parse"; done
cm=$(t -s templates/configmap.yaml)
for f in files/*; do
  first=$(head -1 "$f")
  printf '%s\n' "$cm" | grep -qF -- "    $first" || fail "the ConfigMap lacks $f"
done

# objects.jq, on lists as a cluster gives them.
jqf() { jq -c --arg gv "$1" --arg kind "$2" --arg release backup --arg chart redundanet-backup -f files/objects.jq; }
is() { [ "$1" = "$2" ] || fail "objects.jq, $3: got $1"; }

got=$(jqf v1 Secret <<'J'
{"kind":"SecretList","apiVersion":"v1","metadata":{"resourceVersion":"9"},"items":[
 {"metadata":{"name":"db","namespace":"web","uid":"u1","resourceVersion":"5","creationTimestamp":"t","generation":2,"managedFields":[{}],
   "annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}","mine":"yes"}},"type":"Opaque","data":{"p":"eA=="}},
 {"metadata":{"name":"sh.helm.release.v1.backup.v1","labels":{"name":"backup","owner":"helm"}},"type":"helm.sh/release.v1"},
 {"metadata":{"name":"sh.helm.release.v1.shop.v3","labels":{"name":"shop","owner":"helm"}},"type":"helm.sh/release.v1"},
 {"metadata":{"name":"tok"},"type":"kubernetes.io/service-account-token"},
 {"metadata":{"name":"going","deletionTimestamp":"t"},"type":"Opaque"}]}
J
)
is "$got" '{"metadata":{"name":"db","namespace":"web","annotations":{"mine":"yes"}},"type":"Opaque","data":{"p":"eA=="},"apiVersion":"v1","kind":"Secret"}
{"metadata":{"name":"sh.helm.release.v1.shop.v3","labels":{"name":"shop","owner":"helm"}},"type":"helm.sh/release.v1","apiVersion":"v1","kind":"Secret"}' "secrets"

got=$(jqf v1 PersistentVolumeClaim <<'J'
{"kind":"PersistentVolumeClaimList","apiVersion":"v1","items":[
 {"metadata":{"name":"data","annotations":{"pv.kubernetes.io/bind-completed":"yes","volume.kubernetes.io/selected-node":"n1"}},
  "spec":{"accessModes":["ReadWriteOnce"],"volumeName":"pvc-1","resources":{"requests":{"storage":"1Gi"}}},"status":{"phase":"Bound"}},
 {"metadata":{"name":"backup-device","labels":{"app.kubernetes.io/name":"redundanet-backup","app.kubernetes.io/instance":"backup"}},"spec":{"volumeName":"pvc-2"}}]}
J
)
is "$got" '{"metadata":{"name":"data"},"spec":{"accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"1Gi"}}},"apiVersion":"v1","kind":"PersistentVolumeClaim"}' "claims"

got=$(jqf v1 Service <<'J'
{"kind":"ServiceList","items":[{"metadata":{"name":"web"},"spec":{"clusterIP":"10.0.0.7","clusterIPs":["10.0.0.7"],"ports":[{"port":80}]},"status":{"loadBalancer":{}}}]}
J
)
is "$got" '{"metadata":{"name":"web"},"spec":{"ports":[{"port":80}]},"apiVersion":"v1","kind":"Service"}' "a service"

got=$(jqf apps/v1 ReplicaSet <<'J'
{"kind":"ReplicaSetList","items":[{"metadata":{"name":"web-1","ownerReferences":[{"kind":"Deployment","name":"web"}]}},{"metadata":{"name":"bare"},"spec":{}}]}
J
)
is "$got" '{"metadata":{"name":"bare"},"spec":{},"apiVersion":"apps/v1","kind":"ReplicaSet"}' "what another object owns"

got=$(jqf batch/v1 Job <<'J'
{"kind":"JobList","items":[{"metadata":{"name":"once"},"spec":{}}]}
J
)
is "$got" "" "a job"

got=$(jqf v1 ConfigMap <<'J'
{"kind":"ConfigMapList","items":[{"metadata":{"name":"kube-root-ca.crt"}},{"metadata":{"name":"backup-scripts","labels":{"app.kubernetes.io/name":"redundanet-backup","app.kubernetes.io/instance":"backup"}}},{"metadata":{"name":"other-scripts","labels":{"app.kubernetes.io/name":"redundanet-backup","app.kubernetes.io/instance":"other"}}}]}
J
)
is "$got" '{"metadata":{"name":"other-scripts","labels":{"app.kubernetes.io/name":"redundanet-backup","app.kubernetes.io/instance":"other"}},"apiVersion":"v1","kind":"ConfigMap"}' "what every namespace is given, and this release's own"

got=$(jqf v1 Namespace <<'J'
{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"web","uid":"x","labels":{"team":"a"}},"spec":{"finalizers":["kubernetes"]},"status":{"phase":"Active"}}
J
)
is "$got" '{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"web","labels":{"team":"a"}},"spec":{}}' "the namespace"

got=$(jqf v1 ConfigMap <<'J'
{"kind":"ConfigMapList","items":null}
J
)
is "$got" "" "a list with no items"

# own.jq: the Secret the pod's identity came from is in no backup.
own() { jq -c --arg phrase "$1" --arg seat "$2" -f files/own.jq; }
secrets='{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"words"}},{"metadata":{"name":"chair"}}]}'
is "$(own words "" <<<"$secrets")" '{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"chair"}}]}' "own.jq, the phrase's Secret"
is "$(own "" chair <<<"$secrets")" '{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"words"}}]}' "own.jq, the seat's Secret"
is "$(own "" "" <<<"$secrets")" "$secrets" "own.jq, neither"
is "$(own db db <<<'{"kind":"ConfigMapList","items":[{"metadata":{"name":"db"}}]}')" '{"kind":"ConfigMapList","items":[{"metadata":{"name":"db"}}]}' "own.jq, another kind"

# The scripts, for the lines that must stay. The objects are read through
# own.jq with both names, and on a seat, whose bucket may be lent to more
# than this pod, restic takes off only the locks it counts as stale.
grep -qF -- '--arg phrase "$PHRASE_SECRET" --arg seat "$SEAT_SECRET" -f /scripts/own.jq' files/objects.sh || fail "objects.sh: the Secret the identity came from would be in the backup"
grep -qF 'if [ -n "$SEAT_SECRET" ]; then restic unlock >/dev/null 2>&1; else restic unlock --remove-all >/dev/null 2>&1; fi' files/backup.sh || fail "backup.sh: on a seat, a lock that is not stale would be taken off"

echo "chart: ok"
