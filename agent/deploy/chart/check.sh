#!/usr/bin/env bash
# check.sh: what can be checked of the chart without a cluster. helm reads
# it and renders it in each of its settings, the refusals are refused,
# the scripts parse, and the jq program that turns a cluster's objects into
# what `kubectl apply` takes back gives known answers. Needs helm and jq.
# The workflow `chart` runs it; docs/kubernetes.md says what was tried on a
# cluster.
set -euo pipefail
cd "$(dirname "$0")/redundanet-backup"
fail() { echo "check.sh: $*" >&2; exit 1; }
t() { helm template backup . --namespace web --kube-version 1.31.0 "$@"; }
count() { grep -c "$1" || true; }
# has TEXT WORDS and hasre TEXT PATTERN read the text from a file of the
# shell's and not through a pipe: with pipefail, a grep that stops at its
# first match can leave the writer of a long text cut off, and the check
# would then read a match as none.
has() { grep -qF -- "$2" <<<"$1"; }
hasre() { grep -qE -- "$2" <<<"$1"; }

helm lint . >/dev/null || fail "helm lint"

out=$(t)
[ "$(printf '%s\n' "$out" | count '^kind:')" = 6 ] || fail "the defaults make six objects"
hasre "$out" '^ +fsGroup:' && fail "a pod with fsGroup would change the group of the files it backs up"
[ "$(printf '%s\n' "$out" | count '^ *restartPolicy: Always$')" = 2 ] || fail "the agent and kubectl are sidecar containers"
hasre "$out" 'add: \[DAC_READ_SEARCH\]' || fail "restic reads and does nothing else"
hasre "$out" 'image: "ghcr.io/adefilippo83/redundanet:3\.' || fail "the agent's image is the chart's appVersion"

# By its digest, the image is named by nothing a registry can point
# elsewhere: the agent's container and the issuer's, and no tag beside it.
digest=sha256:$(printf '%064d' 0 | tr 0 a)
out=$(t --set image.digest="$digest" --set image.tag=9.9.9 --set identity.issuer.secret=iss --set identity.issuer.key="$(printf '%052d' 0 | tr 0 a)" --set backup.bucket=ns-web)
[ "$(printf '%s\n' "$out" | count "image: \"ghcr.io/adefilippo83/redundanet@$digest\"")" = 2 ] || fail "with a digest, the agent's container and the issuer's are that image"
has "$out" 'ghcr.io/adefilippo83/redundanet:' && fail "with a digest, the agent's image is named by no tag"
for bad in latest sha256:abc "sha256:$(printf '%064d' 0 | tr 0 A)" "sha512:$(printf '%064d' 0)"; do
  if t --set image.digest="$bad" >/dev/null 2>&1; then fail "the digest $bad is taken"; fi
done
[ "$(printf '%s\n' "$out" | count 'velero.io/exclude-from-backup: "true"')" = 2 ] || fail "the pod and the device's claim are in no backup of Velero's"

out=$(t --set backup.objects=false --set 'backup.volumes={data}')
[ "$(printf '%s\n' "$out" | count '^kind:')" = 3 ] || fail "without objects there is no account, role or binding"
hasre "$out" '^ +- name: kubectl$' && fail "without objects there is no kubectl container"
[ "$(printf '%s\n' "$out" | count 'claimName: "data", readOnly: true')" = 1 ] || fail "a volume is mounted read-only"

out=$(t --set restore=true --set 'backup.volumes={data,uploads}')
[ "$(printf '%s\n' "$out" | count 'readOnly: false}')" = 4 ] || fail "a restore mounts the volumes writable"
hasre "$out" 'add: \[CHOWN, DAC_OVERRIDE, FOWNER, DAC_READ_SEARCH\]' || fail "a restore sets owners and modes"

out=$(t --set identity.phraseSecret=p --set network.descriptor=rn3:net:x --set selfUpdate=false --set device.existingClaim=mine)
[ "$(printf '%s\n' "$out" | count '^kind: PersistentVolumeClaim')" = 0 ] || fail "a claim made by hand is not made again"
for want in '- --join' '- "rn3:net:x"' '- --phrase-file' '- --no-update' 'claimName: mine' 'optional: true'; do
  has "$out" "$want" || fail "missing from the pod: $want"
done

# A pod on a seat: no phrase, no claim, the bucket named at start, and
# restic held back until the bucket answers.
out=$(t --set identity.seatSecret=s --set backup.bucket=ns-web)
[ "$(printf '%s\n' "$out" | count '^kind:')" = 5 ] || fail "a pod on a seat has no claim: five objects"
[ "$(printf '%s\n' "$out" | count '^kind: PersistentVolumeClaim')" = 0 ] || fail "a pod on a seat has no claim"
for want in '- --seat-file' '- /seat/seat' '- --s3-attach' '- "ns-web"' 'secret: {secretName: "s", optional: true}' \
  'exec: {command: ["/usr/local/bin/redundanet", "s3", "ready"]}' '{name: SEAT_SECRET, value: "s"}' '{name: seat, mountPath: /seat, readOnly: true}'; do
  has "$out" "$want" || fail "missing from a pod on a seat: $want"
done
[ "$(printf '%s\n' "$out" | count '{name: seat, mountPath: /seat')" = 1 ] || fail "the seat is mounted in the agent's container alone"
has "$out" '--phrase-file' && fail "a pod on a seat is given no phrase"
hasre "$out" '^ +fsGroup:' && fail "a pod on a seat has no fsGroup either"
printf '%s\n' "$out" | awk '/- name: device$/{getline; getline; getline; print}' | grep -q 'emptyDir' || fail "the folder of a pod on a seat ends with the pod"
out=$(t)
for not in '--seat-file' '--s3-attach' 'startupProbe' '/seat' '--seat-from' '/token' 'redundanet.com/seat' 'redundanet-issuer'; do
  has "$out" "$not" && fail "a pod from the phrase or a pairing has no $not"
done
if t --set identity.seatSecret=s --set identity.phraseSecret=p >/dev/null 2>&1; then fail "a seat and the phrase together are refused"; fi
if t --set identity.seatSecret=s --set device.existingClaim=mine >/dev/null 2>&1; then fail "a seat and a claim together are refused"; fi

# A pod that asks an issuer for its seat: the issuer's six objects beside
# the pod's five, no phrase, no seat and no claim, the pod's own token in
# the agent's container alone, and the issuer's Secret in the issuer's
# pods alone.
key=abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst
iss() { t --set identity.issuer.secret=iss --set identity.issuer.key=$key --set backup.bucket=ns-web "$@"; }
out=$(iss)
[ "$(printf '%s\n' "$out" | count '^kind:')" = 11 ] || fail "a pod that asks an issuer: the pod's five objects and the issuer's six"
[ "$(printf '%s\n' "$out" | count '^kind: PersistentVolumeClaim')" = 0 ] || fail "a pod that asks an issuer has no claim"
for want in '- --seat-from' '- backup-issuer:4474' '- --issuer' "- \"$key\"" '- --seat-token' '- /token/token' '- --s3-attach' '- "ns-web"' \
  "serviceAccountToken: {audience: \"redundanet-issuer:$key\", expirationSeconds: 600, path: token}" 'redundanet.com/seat: wanted' \
  'exec: {command: ["/usr/local/bin/redundanet", "s3", "ready"]}' '{name: ISSUER_SECRET, value: "iss"}' \
  'command: ["/usr/local/bin/redundanet", "issuer"]' 'args: ["--file", "/issuer/issuer", "--listen", ":4474", "--kubernetes"]' \
  'secret: {secretName: "iss", defaultMode: 0440}' 'verbs: ["get"]' '- {key: redundanet.com/seat, operator: Exists}' 'replicas: 2'; do
  has "$out" "$want" || fail "missing from a release with an issuer: $want"
done
[ "$(printf '%s\n' "$out" | count '{name: token, mountPath: /token')" = 1 ] || fail "the pod's token for the issuer is mounted in the agent's container alone"
[ "$(printf '%s\n' "$out" | count 'secretName: "iss"')" = 1 ] || fail "the issuer's Secret is mounted by the issuer's pods alone"
# An issuer reads its file once: another key in the settings makes its pods again.
has "$out" "redundanet.com/issuer: \"$key\"" || fail "the issuer's pods do not change with the issuer's key, and would go on with the file they read"
for not in '--seat-file' '--phrase-file' '/seat/seat'; do
  has "$out" "$not" && fail "a pod that asks an issuer is given no $not"
done
[ "$(printf '%s\n' "$out" | count 'velero.io/exclude-from-backup: "true"')" = 2 ] || fail "the pod and the issuer's pods are in no backup of Velero's"
pod=$(iss -s templates/deployment.yaml)
hasre "$pod" '^ +fsGroup:' && fail "the pod that backs up has no fsGroup with an issuer either"
has "$pod" '/issuer' && fail "the pod that backs up does not mount the issuer's file"
printf '%s\n' "$pod" | awk '/- name: device$/{getline; getline; getline; print}' | grep -q 'emptyDir' || fail "the folder of a pod that asks an issuer ends with the pod"
# The issuer's objects are the release's, which the backup leaves out;
# its pods are not found by the Deployment of the pod that backs up.
own=$(iss -s templates/issuer.yaml)
[ "$(printf '%s\n' "$own" | count '^kind:')" = 6 ] || fail "the issuer is six objects"
[ "$(printf '%s\n' "$own" | count '^    app.kubernetes.io/name: redundanet-backup$')" = 6 ] || fail "each of the issuer's objects carries the release's labels"
[ "$(printf '%s\n' "$own" | count 'app.kubernetes.io/name: redundanet-backup$')" = 6 ] || fail "the issuer's pods do not carry the labels of the pod that backs up"
# One rule with one resource and one verb: the issuer's account reads a
# pod, and has no other right.
[ "$(printf '%s\n' "$own" | count '^ *verbs:')" = 1 ] && has "$own" '    verbs: ["get"]' || fail "the issuer's account has one right, to read"
[ "$(printf '%s\n' "$own" | count '^ *resources: \[')" = 1 ] && has "$own" '    resources: ["pods"]' || fail "the issuer's account reads pods and nothing else"
[ "$(printf '%s\n' "$own" | count '^ *- apiGroups:')" = 1 ] && has "$own" '  - apiGroups: [""]' || fail "the issuer's account has one rule"
if iss --set identity.seatSecret=s >/dev/null 2>&1; then fail "an issuer and a seat together are refused"; fi
# The devices that stand by for the one that keeps the bucket are the
# issuer's to name, each by its key, and nothing of the pod that backs up.
two=$(iss --set 'identity.issuer.standbys={aaaa,bbbb}')
has "$two" 'args: ["--file", "/issuer/issuer", "--listen", ":4474", "--kubernetes", "--standby", "aaaa", "--standby", "bbbb"]' || fail "the issuer is not told the devices that stand by"
[ "$(printf '%s\n' "$two" | count '"--standby"')" = 1 ] || fail "the devices that stand by are named to the issuer alone"
if iss --set identity.phraseSecret=p >/dev/null 2>&1; then fail "an issuer and the phrase together are refused"; fi
if iss --set device.existingClaim=mine >/dev/null 2>&1; then fail "an issuer and a claim together are refused"; fi
if t --set identity.issuer.secret=iss >/dev/null 2>&1; then fail "an issuer without its key is refused"; fi
if t --set identity.issuer.secret=iss --set identity.issuer.key=short >/dev/null 2>&1; then fail "a key that is none is refused"; fi
if t --set identity.issuer.key=$key >/dev/null 2>&1; then fail "a key without the issuer's Secret is refused"; fi

if t --set backup.objects=false >/dev/null 2>&1; then fail "nothing to back up is refused"; fi
t --set backup.objects=false --set restore=true >/dev/null || fail "a restore begins without the volumes"
if helm template backup . --kube-version 1.28.0 >/dev/null 2>&1; then fail "a cluster without sidecar containers is refused"; fi

# The ConfigMap carries the scripts as the files have them.
for f in run.sh backup.sh objects.sh restic backup; do sh -n "files/$f" || fail "files/$f does not parse"; done
cm=$(t -s templates/configmap.yaml)
for f in files/*; do
  first=$(head -1 "$f")
  has "$cm" "    $first" || fail "the ConfigMap lacks $f"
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
own() { jq -c --arg phrase "$1" --arg seat "$2" --arg issuer "${3:-}" -f files/own.jq; }
secrets='{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"words"}},{"metadata":{"name":"chair"}}]}'
is "$(own words "" <<<"$secrets")" '{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"chair"}}]}' "own.jq, the phrase's Secret"
is "$(own "" chair <<<"$secrets")" '{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"words"}}]}' "own.jq, the seat's Secret"
is "$(own "" "" chair <<<"$secrets")" '{"kind":"SecretList","items":[{"metadata":{"name":"db"}},{"metadata":{"name":"words"}}]}' "own.jq, the issuer's Secret"
is "$(own "" "" <<<"$secrets")" "$secrets" "own.jq, none of the three"
is "$(own db db db <<<'{"kind":"ConfigMapList","items":[{"metadata":{"name":"db"}}]}')" '{"kind":"ConfigMapList","items":[{"metadata":{"name":"db"}}]}' "own.jq, another kind"

# The scripts, for the lines that must stay. The objects are read through
# own.jq with both names, and on a seat, whose bucket may be lent to more
# than this pod, restic takes off only the locks it counts as stale.
grep -qF -- '--arg phrase "$PHRASE_SECRET" --arg seat "$SEAT_SECRET" --arg issuer "$ISSUER_SECRET" -f /scripts/own.jq' files/objects.sh || fail "objects.sh: the Secret the identity came from would be in the backup"
grep -qF 'if [ -n "$SEAT_SECRET$ISSUER_SECRET" ]; then restic unlock >/dev/null 2>&1; else restic unlock --remove-all >/dev/null 2>&1; fi' files/backup.sh || fail "backup.sh: on a seat, a lock that is not stale would be taken off"

echo "chart: ok"
