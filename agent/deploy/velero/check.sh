#!/usr/bin/env bash
# check.sh: what can be checked of these files without a cluster. seats.sh
# is run against a kubectl and an agent that are made up here and that
# keep a cluster of their own in a folder: which pods are there, what each
# answers, and what the pool holds. The files are read for the lines that
# must stay. The workflow `chart` runs it; docs/kubernetes.md says what
# was tried on a cluster.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "check.sh: $*" >&2; exit 1; }

# The shell seats.sh is run with: sh, or the words of SHELL_UNDER_TEST,
# such as "busybox sh", which is the shell of the pod that runs it.
read -r -a shell <<< "${SHELL_UNDER_TEST:-sh}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin"

# The made-up kubectl. Its cluster is the folder FAKE:
#   pods        the labelled pods, as seats.sh asks for them
#   pool        the seats of the pool's Secret; none when the file is not there
#   id/POD      the key of the device the pod's agent is
#   deaf/POD    the pod cannot be asked
#   lost/POD    the pod takes the next seat and the answer is lost on its way
#   refuses/POD the pod's agent takes no seat and says so
#   kept/POD    the pod may not be deleted
#   deleted     the pods that were deleted, a name on a line each
#   nolist      the pods cannot be listed
#   calls       every call, with its arguments
cat > "$tmp/bin/kubectl" <<'K'
#!/bin/sh
echo "kubectl $*" >> "$FAKE/calls"
[ "$1" = -n ] && shift 2
case "$1" in --*) echo "error: the made-up kubectl takes no flag before the verb, as kubectl in a pod loses its account with --request-timeout: $1" >&2; exit 2 ;; esac
verb=$1; shift
case "$verb" in
get)
  case "$1" in
  pods)
    [ -e "$FAKE/nolist" ] && { echo "Error from server: the list is not given" >&2; exit 1; }
    cat "$FAKE/pods"; exit 0 ;;
  secret)
    [ -f "$FAKE/pool" ] || { echo "Error from server (NotFound): secrets \"$2\" not found" >&2; exit 1; }
    base64 < "$FAKE/pool" | tr -d '\n'; exit 0 ;;
  esac ;;
delete)
  # Only the form seats.sh uses: one pod by its address, and in the input
  # the uid it must have.
  [ "$1" = --raw ] && [ "$3 $4" = "-f -" ] && [ $# = 4 ] || { echo "the made-up kubectl deletes one pod, by --raw ADDRESS -f -: $*" >&2; exit 2; }
  pod=${2#/api/v1/namespaces/velero/pods/}
  case "$pod" in */*|"") echo "the made-up kubectl does not know the address $2" >&2; exit 2 ;; esac
  uid=$(sed -n 's/.*"preconditions":{"uid":"\([^"]*\)"}.*/\1/p')
  [ -n "$uid" ] || { echo "the pod was to be deleted whatever its uid" >&2; exit 2; }
  [ -e "$FAKE/kept/$pod" ] && { echo "Error from server (Forbidden): pods \"$pod\" is forbidden: User \"system:serviceaccount:velero:redundanet-seats\" cannot delete resource \"pods\"" >&2; exit 1; }
  grep -q "^[^|]*|$pod|" "$FAKE/pods" || { echo "Error from server (NotFound): pods \"$pod\" not found" >&2; exit 1; }
  grep -q "^$uid|$pod|" "$FAKE/pods" || { echo "Error from server (Conflict): the UID in the precondition is not the pod's" >&2; exit 1; }
  grep -v "^$uid|$pod|" "$FAKE/pods" > "$FAKE/pods.new" || true
  mv "$FAKE/pods.new" "$FAKE/pods"
  echo "$pod" >> "$FAKE/deleted"; echo '{"kind":"Pod"}'; exit 0 ;;
exec)
  stdin=
  [ "$1" = -i ] && { stdin=yes; shift; }
  pod=$1; shift 4          # POD -c CONTAINER --
  [ -e "$FAKE/deaf/$pod" ] && { echo "error: unable to upgrade connection: container not found" >&2; exit 1; }
  case "$*" in
  "redundanet identity show")
    if [ -f "$FAKE/id/$pod" ]; then
      echo "network:     test"; echo "device key:  $(cat "$FAKE/id/$pod")"; echo "roles:       seat"; exit 0
    fi
    echo "redundanet: open /data/identity: no such file or directory" >&2
    echo "command terminated with exit code 1" >&2; exit 1 ;;
  "redundanet identity take")
    [ -n "$stdin" ] || { echo "the seat was not piped in" >&2; exit 2; }
    text=$(cat)
    if [ -f "$FAKE/id/$pod" ]; then
      echo "redundanet: /data/identity exists: this device already has an identity." >&2
      echo "command terminated with exit code 1" >&2; exit 1
    fi
    if [ -e "$FAKE/refuses/$pod" ]; then
      echo "redundanet: the seat is of network \"other\", and this device is on network \"test\"" >&2
      echo "command terminated with exit code 1" >&2; exit 1
    fi
    key=${text#rn3:seat:}; key=${key%%-*}
    echo "$key" > "$FAKE/id/$pod"
    if [ -e "$FAKE/lost/$pod" ]; then rm -f "$FAKE/lost/$pod"; echo "error: stream closed" >&2; exit 1; fi
    echo "This device runs on a seat."; exit 0 ;;
  esac ;;
esac
echo "the made-up kubectl does not know: $verb $*" >&2; exit 2
K
# The made-up agent: `seats show` for texts that are made up too.
cat > "$tmp/bin/redundanet" <<'R'
#!/bin/sh
[ "$1 $2" = "seats show" ] || { echo "the made-up agent does not know: $*" >&2; exit 2; }
n=0
while IFS= read -r line; do
  [ -n "$line" ] || continue
  case "$line" in
  rn3:seat:*-*) key=${line#rn3:seat:}; echo "${key%%-*}  network test  made by keeperkeeperkeeper"; n=$((n + 1)) ;;
  *) echo "redundanet: line 1: not a seat: the text does not begin as a seat's does" >&2; exit 1 ;;
  esac
done
[ "$n" -gt 0 ] || { echo "redundanet: no seat was given" >&2; exit 1; }
R
chmod +x "$tmp/bin/kubectl" "$tmp/bin/redundanet"

# A cluster and a script's memory, both new.
cluster() { FAKE=$tmp/cluster.$1; WORKDIR=$tmp/work.$1; rm -rf "$FAKE" "$WORKDIR"; mkdir -p "$FAKE/id" "$FAKE/deaf" "$FAKE/lost" "$FAKE/refuses" "$FAKE/kept"; : > "$FAKE/pods"; : > "$FAKE/calls"; : > "$FAKE/deleted"; export FAKE; DEAD=0; }
# A new pod of the script's: its memory is gone.
restart() { rm -rf "$WORKDIR"; }
seat() { echo "rn3:seat:$1-TEXTOFASEAT$1"; }
pool() { : > "$FAKE/pool"; for s in "$@"; do seat "$s" >> "$FAKE/pool"; done; }
# pod NAME [PHASE [RUNNING [RESTARTS]]]: its uid is u-NAME.
pod() { echo "u-$1|$1|${2:-Running}|${3-2026-01-01T00:00:00Z}|${4:-0}" >> "$FAKE/pods"; }
# stopped NAME [POLICY [SANDBOX [ENDED [DELETING [UID [RESTARTS]]]]]]: a pod whose
# agent ran and is not running. With nothing more it is one that will not
# start again: its policy is Never, it has no sandbox and its agent ended.
stopped() { echo "${6:-u-$1}|$1|Pending||${7:-3}|${4-0}|${3-False}|${2-Never}|${5-}" >> "$FAKE/pods"; }
gone() { grep -v "^u-$1|" "$FAKE/pods" > "$FAKE/pods.new" || true; mv "$FAKE/pods.new" "$FAKE/pods"; }
deleted() { [ "$(tr '\n' ' ' < "$FAKE/deleted")" = "$1" ] || fail "$2: the pods deleted are '$(tr '\n' ' ' < "$FAKE/deleted")', and '$1' was expected"; }
ends() { sed "s/^u-$1|$1|Running|/u-$1|$1|Succeeded|/" "$FAKE/pods" > "$FAKE/pods.new"; mv "$FAKE/pods.new" "$FAKE/pods"; }
look() {
  out=$(PATH="$tmp/bin:$PATH" NAMESPACE=velero WORK="$WORKDIR" LOOKS=1 EVERY=0 DEAD="$DEAD" "${shell[@]}" "$here/seats.sh" 2>&1) || fail "$1: seats.sh ended with an error: $out"
  said="$said
$out"
  # Nothing of a seat's text is said, and none is in an argument.
  if printf '%s\n' "$out" | grep -q 'TEXTOFASEAT\|rn3:seat:'; then fail "$1: the script printed a seat's text"; fi
  if grep -q 'TEXTOFASEAT\|rn3:seat:' "$FAKE/calls"; then fail "$1: a seat's text was an argument"; fi
}
is() { [ "$(cat "$FAKE/id/$1" 2>/dev/null || true)" = "$2" ] || fail "$3: the pod $1 is the device '$(cat "$FAKE/id/$1" 2>/dev/null || true)', and '$2' was expected"; }
says() { printf '%s\n' "$out" | grep -qF -- "$1" || fail "$2: it did not say: $1 (it said: $out)"; }
silent() { if printf '%s\n' "$out" | grep -qF -- "$1"; then fail "$2: it said again: $1"; fi; }
count() { grep -c -- "$1" "$FAKE/calls" || true; }

sh -n "$here/seats.sh" || fail "seats.sh does not parse"
said=

# What the script asks the cluster of a pod is made up here, so the
# script is held to the fields it asks for: that an agent ended, now or
# the last time, whether the pod has a sandbox, its restart policy and
# whether it is being deleted.
for field in '.state.running.startedAt' '.restartCount' '.state.terminated.exitCode' '.lastState.terminated.exitCode' 'PodReadyToStartContainers' '.spec.restartPolicy' '.metadata.deletionTimestamp'; do
  grep '^pods=' "$here/seats.sh" | grep -qF -- "$field" || fail "seats.sh does not ask the cluster for $field"
done

# No pod waits: the pool is not read and no pod is asked.
cluster empty; pool k1 k2
look "no pod"
[ "$(count ' get secret ')" = 0 ] || fail "no pod: the pool was read"
[ "$(count ' exec ')" = 0 ] || fail "no pod: a command was run in a pod"

# Two pods wait, a third's agent has not started, a fourth has ended.
cluster first; pool k1 k2 k3
pod a; pod b; pod c Pending ""; pod d Succeeded ""
look "two pods"
is a k1 "two pods"; is b k2 "two pods"; is c "" "two pods"; is d "" "two pods"
says "the pod a runs on the seat k1" "two pods"
# The next look gives nothing twice.
look "two pods, again"
[ "$(count ' identity take')" = 2 ] || fail "two pods, again: a seat was handed twice"
# The third pod's agent runs, and a fifth and a sixth come: more pods than seats.
gone c; pod c; pod e; pod f
look "more pods than seats"
is c k3 "more pods than seats"; is e "" "more pods than seats"; is f "" "more pods than seats"
says "no seat is free: 2 pods wait, and the 3 seats of the pool are held" "more pods than seats"
look "more pods than seats, again"
silent "no seat is free" "more pods than seats, again"
# A pod that ended leaves its seat, and the one that waited longest takes it.
ends a
look "a pod ended"
is e k1 "a pod ended"; is f "" "a pod ended"
says "no seat is free: 1 pods wait" "a pod ended"
# A pod that is gone leaves its seat.
gone b
look "a pod is gone"
is f k2 "a pod is gone"

# A new pod of the script's, with pods on seats and one that waits. Each
# is asked once which device it is.
restart
pod g
look "after a new start"
is g "" "after a new start"
says "the pod c runs on the seat k3" "after a new start"
says "no seat is free: 1 pods wait" "after a new start"
asked=$(count ' identity show')
look "after a new start, again"
[ "$(count ' identity show')" = "$asked" ] || fail "after a new start, again: a pod was asked twice"
gone c
look "after a new start, a pod is gone"
is g k3 "after a new start, a pod is gone"

# After a new start, a pod whose agent was stopped with its node and has
# not been started again yet: the cluster counts no restart of it, and it
# may have a seat. It is not taken for a pod whose agent never started:
# its seat is handed to no other, until it answers.
cluster node; pool k1 k2
pod a; pod b
look "before the node stopped"
is a k1 "before the node stopped"; is b k2 "before the node stopped"
restart
gone a; gone b; stopped a Always True 255 "" "" 0; stopped b Always False 0 "" "" 0; pod c
look "pods stopped with their node"
is c "" "pods stopped with their node"
says "2 pods from before this start cannot be asked" "pods stopped with their node"
says "end or are gone: a b" "pods stopped with their node"
[ "$(count ' identity take')" = 2 ] || fail "pods stopped with their node: a seat was handed to another pod"
deleted "" "pods stopped with their node"
# They are started again, and each still has its seat.
gone a; gone b; pod a Running 2026-01-01T00:00:00Z 1; pod b Running 2026-01-01T00:00:00Z 1
look "they are started again"
is a k1 "they are started again"; is b k2 "they are started again"; is c "" "they are started again"
says "no seat is free: 1 pods wait" "they are started again"
# One whose agent never started took no seat, and is not waited for.
restart
gone c; pod c Pending "" 0; pod d
gone b
look "a pod whose agent never started"
silent "cannot be asked" "a pod whose agent never started"
is d k2 "a pod whose agent never started"

# After a new start, a pod that cannot be asked: nothing is handed out,
# though a seat may be free, until it answers or is gone.
cluster deaf; pool k1 k2
pod a; pod b
look "before"
is a k1 "before"; is b k2 "before"
restart
gone a; : > "$FAKE/deaf/b"; pod c
look "a pod that cannot be asked"
is c "" "a pod that cannot be asked"
says "1 pods from before this start cannot be asked" "a pod that cannot be asked"
says "end or are gone: b" "a pod that cannot be asked"
deleted "" "a pod that cannot be asked"
rm "$FAKE/deaf/b"
look "it answers"
is c k1 "it answers"
# One whose agent never started took no seat, and stops nothing.
restart
pod d Pending ""; pod e
gone b
look "an agent that never started"
is e k2 "an agent that never started"

# A pod that will not start again: after a new start it cannot be asked,
# and it would stop every seat for as long as it is there. It is deleted,
# that pod and no other, and nothing is handed out before it is gone.
cluster dead; pool k1 k2
pod a; pod b
look "before the node stopped"
is a k1 "before the node stopped"; is b k2 "before the node stopped"
restart
gone a; gone b; stopped a; pod c
DEAD=3600
look "a pod that will not start again, just seen"
deleted "" "a pod that will not start again, just seen"
is c "" "a pod that will not start again, just seen"
says "1 pods from before this start cannot be asked" "a pod that will not start again, just seen"
says "end or are gone: a" "a pod that will not start again, just seen"
DEAD=0
look "a pod that will not start again"
deleted "a " "a pod that will not start again"
says "the pod a will not start again" "a pod that will not start again"
says "It is deleted" "a pod that will not start again"
grep -q ' delete --raw /api/v1/namespaces/velero/pods/a -f -$' "$FAKE/calls" || fail "a pod that will not start again: it was not deleted by its address, with what it must be in the input"
look "a pod that will not start again, gone"
is c k1 "a pod that will not start again, gone"
[ "$(count ' delete ')" = 1 ] || fail "a pod that will not start again, gone: a pod was deleted twice"

# The same with the script's memory kept: the pod held a seat, which is
# free when the pod is gone.
cluster dead-held; pool k1
pod a
look "a pod on a seat"
is a k1 "a pod on a seat"
gone a; stopped a; pod b
look "its node stopped it"
deleted "a " "its node stopped it"
look "its node stopped it, gone"
is b k1 "its node stopped it, gone"

# What is not such a pod is not deleted: one the cluster starts again,
# one that has a sandbox, one whose agent has not ended, one that is
# being deleted, one that has ended, and one whose agent runs.
cluster not-dead; pool k1
look "no pod yet"
stopped always Always; stopped onfailure OnFailure; stopped sandbox Never True; stopped unknown Never ""
stopped waiting Never False ""; stopped deleting Never False 0 2026-01-01T00:00:00Z
pod ended Failed ""; pod runs
look "pods that may start again"
look "pods that may start again, again"
deleted "" "pods that may start again"
[ "$(count ' delete ')" = 0 ] || fail "pods that may start again: a deletion was asked"
is runs k1 "pods that may start again"

# A pod that became one that starts again is not held to what it was.
cluster back; pool k1
stopped a
DEAD=3600
look "seen once"
[ -s "$WORKDIR/dead" ] || fail "seen once: the pod was not noted"
gone a; pod a
look "it runs again"
[ ! -s "$WORKDIR/dead" ] || fail "it runs again: the pod is still noted as one that will not start"
DEAD=0
look "it runs again, later"
deleted "" "it runs again"
is a k1 "it runs again"

# A pod of the same name made meanwhile is another pod: it is not deleted.
cluster renamed; pool k1
stopped a Never False 0 "" u-other
sed 's/"uid":"%s"/"uid":"u-a"/' "$here/seats.sh" > "$tmp/seats-other-uid.sh"
grep -q '"uid":"u-a"' "$tmp/seats-other-uid.sh" || fail "a pod of the same name: seats.sh no longer gives the uid as this check expects"
out=$(PATH="$tmp/bin:$PATH" NAMESPACE=velero WORK="$WORKDIR" LOOKS=1 EVERY=0 DEAD=0 "${shell[@]}" "$tmp/seats-other-uid.sh" 2>&1) || fail "a pod of the same name: seats.sh ended with an error: $out"
deleted "" "a pod of the same name"
says "could not be deleted" "a pod of the same name"

# A pod that may not be deleted: it is said, with the pod's name and what
# to do, once, and nothing is handed out.
cluster kept; pool k1 k2
pod a
look "before"
restart
gone a; stopped a; : > "$FAKE/kept/a"; pod b
# The pod was seen long ago: the deletion is asked at this look.
DEAD=3600
mkdir -p "$WORKDIR"; echo "u-a 1000" > "$WORKDIR/dead"
look "a pod that may not be deleted"
deleted "" "a pod that may not be deleted"
says "the pod a will not start again and could not be deleted" "a pod that may not be deleted"
says "kubectl -n velero delete pod a" "a pod that may not be deleted"
is b "" "a pod that may not be deleted"
# It is asked again after as long, and not at every look.
look "a pod that may not be deleted, again"
silent "could not be deleted" "a pod that may not be deleted, again"
[ "$(count ' delete ')" = 1 ] || fail "a pod that may not be deleted, again: the deletion was asked again at the next look"
DEAD=0
rm "$FAKE/kept/a"
look "a pod that may be deleted now"
deleted "a " "a pod that may be deleted now"
look "a pod that may be deleted now, gone"
is b k1 "a pod that may be deleted now, gone"

# A seat that was handed, and the answer lost on its way: the seat is
# that pod's until the pod has been asked, and no other pod gets it.
cluster lost; pool k1 k2
pod a; pod b; : > "$FAKE/lost/a"
look "an answer that was lost"
is a k1 "an answer that was lost"; is b k2 "an answer that was lost"
says "the pod a was handed the seat k1 and did not say that it took it" "an answer that was lost"
look "an answer that was lost, asked"
says "the pod a runs on the seat k1" "an answer that was lost, asked"
[ "$(count ' identity take')" = 2 ] || fail "an answer that was lost: a seat was handed again"

# A pod whose agent takes no seat: the seat is free again for another.
cluster refuses; pool k1
pod a; : > "$FAKE/refuses/a"
look "a pod that takes none"
is a "" "a pod that takes none"
pod b
look "a pod that takes none, and another"
is b "" "a pod that takes none, and another"   # a is asked first and waits first
rm "$FAKE/refuses/a"
look "a pod that takes none, later"
is a k1 "a pod that takes none, later"

# The script stopped in the middle of handing a seat over: what it wrote
# first keeps the seat for that pod, whether the pod took it or not.
cluster cut; pool k1 k2
pod a; pod b
look "before the cut"
gone a; gone b; pod c; pod d
mkdir -p "$WORKDIR"; echo "u-c k1" >> "$WORKDIR/tried"; echo k1 > "$FAKE/id/c"
look "cut, and the pod took it"
is c k1 "cut, and the pod took it"; is d k2 "cut, and the pod took it"
pod e; echo "u-e k1" >> "$WORKDIR/tried"; gone c
look "cut, and the pod did not take it"
is e k1 "cut, and the pod did not take it"

# The pool: a line that is no seat, a seat that is there twice, a pool
# that is not there, and one that was replaced.
cluster pool
{ seat k1; echo; echo "not a seat"; seat k1; seat k2; } > "$FAKE/pool"
pod a; pod b; pod c
look "a pool with other lines"
is a k1 "a pool with other lines"; is b k2 "a pool with other lines"; is c "" "a pool with other lines"
says "holds 2 seats, and 1 lines that are no seat" "a pool with other lines"
pool n1 n2
look "a pool that was replaced"
is c n1 "a pool that was replaced"
says "holds 2 seats" "a pool that was replaced"
rm "$FAKE/pool"; pod d
look "no pool"
is d "" "no pool"
says "could not be read" "no pool"
: > "$FAKE/nolist"
look "no list"
says "the pods could not be listed" "no list"

# The files, for the lines that must stay.
f=$here/policy.yaml
grep -q '"--no-update"' "$f" || fail "policy.yaml: a device that lives for an hour runs the agent of its image"
grep -q '"--s3-attach"' "$f" || fail "policy.yaml: the pod attaches by itself"
grep -q '"s3", "ready"' "$f" || fail "policy.yaml: the program starts when the agent says it is ready"
grep -q 'mountPath: "/var/run/secrets/kubernetes.io/serviceaccount"' "$f" || fail "policy.yaml: an empty volume is over the place of the service account's token"
if grep -q 'seat-file\|phrase' "$f"; then fail "policy.yaml: a pod the cluster adds the agent to is handed its seat, and mounts none"; fi
grep -q 'jsonpatch.escapeKey("redundanet.com/seat")' "$f" || fail "policy.yaml: the pod carries the label that says it waits for a seat"
f=$here/seats.yaml
[ "$(grep -c 'resources: \["secrets"\]' "$f")" = 1 ] || fail "seats.yaml: one rule about Secrets"
grep -A2 'resources: \["secrets"\]' "$f" | grep -q 'resourceNames: \["redundanet-seat-pool"\]' || fail "seats.yaml: the pool's Secret and no other"
grep -A2 'resources: \["secrets"\]' "$f" | grep -q 'verbs: \["get"\]' || fail "seats.yaml: the pool is read and not changed"
if grep -q 'secretName\|ClusterRole' "$f"; then fail "seats.yaml: no pod mounts the pool, and its rights are its namespace's"; fi
# kubectl reads a pod before it runs a command in it.
grep -A1 'resources: \["pods"\]' "$f" | grep -q 'verbs: \["get", "list", "delete"\]' || fail "seats.yaml: pods are listed, read and deleted, and nothing else"
if grep -q 'deletecollection\|"\*"\|patch\|update' "$f"; then fail "seats.yaml: no right over many pods at once, and none to change one"; fi
grep -A1 'resources: \["pods/exec"\]' "$f" | grep -q 'verbs: \["create"\]' || fail "seats.yaml: a command is run in a pod"
[ "$(grep -c 'verbs:' "$f")" = 3 ] || fail "seats.yaml: three rights and no more"
grep -q 'type: Recreate' "$f" || fail "seats.yaml: two that hand seats out would hand one seat twice"
grep -q 'replicas: 1$' "$f" || fail "seats.yaml: one pod hands the seats out"
for f in seat.yaml sidecar.yaml; do
  grep -q 'type: Recreate' "$here/$f" || fail "$f: one pod is one device"
done
grep -q '"s3", "ready"' "$here/seat.yaml" || fail "seat.yaml: Velero starts when the agent has its seat and its bucket"
grep -q '"--seat-file", "/seat/seat"' "$here/seat.yaml" || fail "seat.yaml: the seat comes from a file"
if grep -q 'phrase\|persistentVolumeClaim' "$here/seat.yaml"; then fail "seat.yaml: a pod on a seat has no phrase and no claim"; fi
# No folder of a device is in a backup of Velero's: every pod these files
# make or change carries the label by which Velero leaves a pod out, and
# so does the claim of a device's volume.
for f in seat.yaml sidecar.yaml node-agent.yaml seats.yaml device.yaml; do
  grep -q '^ *velero.io/exclude-from-backup: "true"$' "$here/$f" || fail "$f: Velero would back up the folder of a device"
done
grep -q 'jsonpatch.escapeKey("velero.io/exclude-from-backup"), value: "true"' "$here/policy.yaml" || fail "policy.yaml: Velero would back up the folder of a pod's device"

echo "velero: ok"
