#!/bin/sh
# seats.sh: hands the seats of a pool to the pods that wait for one
# (rfcs/0005-devices-that-come-and-go.md, docs/kubernetes.md).
#
# The pool is a Secret of this namespace: the output of `redundanet seats
# lend NAME --bucket BUCKET --count N`, a seat on a line each. A pod that
# waits for a seat carries a label, and its agent runs with no identity.
# Again and again this script lists those pods, and to each that waits it
# gives a seat no other pod of the namespace runs on, piped into
# `redundanet identity take` in the pod's agent container. A seat is free
# again when the pod that ran on it has ended or is gone, by the cluster's
# word.
#
# It needs kubectl and redundanet on its PATH, and the right to read the
# pool's Secret, to list pods and to run a command in them. A seat's text
# is in no argument and in nothing this script prints: it goes from a file
# in memory to the input of a command.
#
# What it keeps is in WORK, which is in the pod's memory and ends with the
# pod: which pod runs on which seat. After a new pod of its own it asks
# the pods that were there before it which device each is, and hands out
# nothing until each has answered, has ended or is gone.
NAMESPACE=${NAMESPACE:?the namespace is not set}
POOL=${POOL:-redundanet-seat-pool}
WANTS=${WANTS:-redundanet.com/seat=wanted}
AGENT=${AGENT:-redundanet}
EVERY=${EVERY:-2}
WORK=${WORK:-/work}
# LOOKS: how many times it looks before it ends. Empty: it does not end.
LOOKS=${LOOKS:-}

umask 077
mkdir -p "$WORK" || exit 1
for f in held tried asked old; do [ -f "$WORK/$f" ] || : > "$WORK/$f"; done

say() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }
# tell WHAT WORDS: said once, and again when the words change.
tell() {
  what=$1; shift
  [ "$(cat "$WORK/said.$what" 2>/dev/null)" = "$*" ] && return 0
  printf '%s\n' "$*" > "$WORK/said.$what"
  say "$*"
}
quiet() { rm -f "$WORK/said.$1"; }
short() { printf '%.8s' "$1"; }
# bound SECONDS COMMAND: a command that does not end is ended.
bound() {
  if command -v timeout >/dev/null 2>&1; then timeout "$@"; else shift; "$@"; fi
}
# kubectl with no --request-timeout: given one, it does not go by the
# pod's own account and asks a server on localhost.
k() { bound 60 kubectl -n "$NAMESPACE" "$@"; }
# first FILE: the first line of an error, for the log. No error here holds
# a seat's text: the agent repeats nothing of one, and kubectl is given
# none in an argument.
first() { grep -v 'command terminated with exit code' "$1" 2>/dev/null | head -1 | cut -c1-200; }
# has FILE UID: the second word of the line that begins with UID.
has() { awk -v u="$2" '$1 == u { print ($2 == "" ? "-" : $2); exit }' "$WORK/$1"; }
# drop FILE UID
drop() { awk -v u="$2" '$1 != u' "$WORK/$1" > "$WORK/$1.new" && mv "$WORK/$1.new" "$WORK/$1"; }

# The pods that carry the label, the oldest first, a line each:
#   UID|NAME|PHASE|since when the agent's container runs|its restarts
pods="{range .items[*]}{.metadata.uid}{\"|\"}{.metadata.name}{\"|\"}{.status.phase}{\"|\"}{.status.initContainerStatuses[?(@.name==\"$AGENT\")].state.running.startedAt}{.status.containerStatuses[?(@.name==\"$AGENT\")].state.running.startedAt}{\"|\"}{.status.initContainerStatuses[?(@.name==\"$AGENT\")].restartCount}{.status.containerStatuses[?(@.name==\"$AGENT\")].restartCount}{\"\\n\"}{end}"

# ask POD: which device the pod's agent says it is. It prints the device's
# key, or "none" when the agent answered that it has no identity, or
# nothing when the pod could not be asked.
ask() {
  out=$(k exec "$1" -c "$AGENT" -- redundanet identity show 2> "$WORK/err" < /dev/null)
  key=$(printf '%s\n' "$out" | awk '$1 == "device" && $2 == "key:" { print $3; exit }')
  if [ -n "$key" ]; then echo "$key"; return 0; fi
  # kubectl says so when the command ran in the pod and ended with an
  # error, and the agent names the file it did not find.
  if grep -q 'command terminated with exit code' "$WORK/err" && grep -q 'identity: no such file or directory' "$WORK/err"; then
    echo none
  fi
}

# pool: reads the pool's Secret, and says which device each of its lines
# is: WORK/keys has a line number and a device's key for each seat.
pool() {
  if ! k get secret "$POOL" -o 'jsonpath={.data.seats}' > "$WORK/pool.b64" 2> "$WORK/err" < /dev/null; then
    tell pool "the Secret $POOL could not be read: $(first "$WORK/err")"
    return 1
  fi
  if ! base64 -d < "$WORK/pool.b64" > "$WORK/pool.new" 2>/dev/null || [ ! -s "$WORK/pool.new" ]; then
    tell pool "the Secret $POOL has no seats under the key \"seats\""
    return 1
  fi
  rm -f "$WORK/pool.b64"
  if [ -f "$WORK/pool" ] && [ -f "$WORK/keys" ] && cmp -s "$WORK/pool.new" "$WORK/pool"; then
    rm -f "$WORK/pool.new"
    return 0
  fi
  mv "$WORK/pool.new" "$WORK/pool"
  : > "$WORK/keys.new"
  lines=$(awk 'END { print NR }' "$WORK/pool")
  at=0; bad=0
  while [ "$at" -lt "$lines" ]; do
    at=$((at + 1))
    # A line at a time, so that a line's number is the seat's.
    sed -n "${at}p" "$WORK/pool" | grep -q '[^[:space:]]' || continue
    key=$(sed -n "${at}p" "$WORK/pool" | redundanet seats show 2>/dev/null | awk 'NR == 1 { print $1 }')
    if [ -z "$key" ]; then bad=$((bad + 1)); continue; fi
    # A seat that is there twice is one seat.
    grep -q " $key\$" "$WORK/keys.new" || echo "$at $key" >> "$WORK/keys.new"
  done
  mv "$WORK/keys.new" "$WORK/keys"
  seats=$(awk 'END { print NR }' "$WORK/keys")
  if [ "$bad" -gt 0 ]; then
    tell pool "the Secret $POOL holds $seats seats, and $bad lines that are no seat"
  else
    tell pool "the Secret $POOL holds $seats seats"
  fi
  [ "$seats" -gt 0 ]
}

look() {
  if ! k get pods -l "$WANTS" --sort-by=.metadata.creationTimestamp -o "jsonpath=$pods" > "$WORK/pods" 2> "$WORK/err" < /dev/null; then
    tell list "the pods could not be listed: $(first "$WORK/err")"
    return 1
  fi
  quiet list
  # The pods that are there and have not ended.
  awk -F'|' '$1 != "" && $3 != "Succeeded" && $3 != "Failed"' "$WORK/pods" > "$WORK/live"
  # A pod that was there before the first look may run on a seat that a
  # pod of this script's before this one gave it.
  if [ ! -f "$WORK/began" ]; then
    awk -F'|' '{ print $1 }' "$WORK/live" > "$WORK/old"
    : > "$WORK/began"
  fi
  # What is kept of a pod ends with the pod.
  awk -F'|' '{ print $1 }' "$WORK/live" > "$WORK/uids"
  for f in held tried asked old; do
    awk -v uids="$WORK/uids" 'FILENAME == uids { live[$1] = 1; next } $1 in live' "$WORK/uids" "$WORK/$f" > "$WORK/$f.new" && mv "$WORK/$f.new" "$WORK/$f"
  done
  for f in "$WORK"/said.take.*; do
    [ -e "$f" ] || continue
    grep -q "^${f##*.take.}\$" "$WORK/uids" || rm -f "$f"
  done

  unknown=0
  : > "$WORK/waiting"
  while IFS='|' read -r uid name phase running restarts; do
    [ -n "$(has held "$uid")" ] && continue
    tried=$(has tried "$uid")
    before=
    if grep -q "^$uid\$" "$WORK/old" && ! grep -q "^$uid\$" "$WORK/asked"; then before=yes; fi
    if [ -z "$tried" ] && [ -z "$before" ]; then
      # A pod made since: it has no seat but one from here. It waits for
      # one when its agent runs.
      [ -n "$running" ] && echo "$uid $name" >> "$WORK/waiting"
      continue
    fi
    if [ -z "$running" ]; then
      if [ -z "$tried" ] && [ "${restarts:-0}" = 0 ]; then
        # Its agent has not started once: it took no seat.
        echo "$uid" >> "$WORK/asked"
      elif [ -z "$tried" ]; then
        unknown=$((unknown + 1))
      fi
      continue
    fi
    is=$(ask "$name")
    case "$is" in
    "")
      [ -z "$tried" ] && unknown=$((unknown + 1))
      ;;
    none)
      # It took nothing: the seat it was handed is free again, and the
      # pod waits.
      [ -n "$tried" ] && drop tried "$uid"
      [ -n "$before" ] && echo "$uid" >> "$WORK/asked"
      echo "$uid $name" >> "$WORK/waiting"
      ;;
    *)
      [ -n "$tried" ] && drop tried "$uid"
      [ -n "$before" ] && echo "$uid" >> "$WORK/asked"
      echo "$uid $is" >> "$WORK/held"
      say "the pod $name runs on the seat $(short "$is")"
      ;;
    esac
  done < "$WORK/live"

  if [ "$unknown" -gt 0 ]; then
    tell unknown "$unknown pods from before this start cannot be asked which seat they run on: no seat is handed out until they answer, end or are gone"
    return 0
  fi
  quiet unknown
  waiting=$(awk 'END { print NR }' "$WORK/waiting")
  if [ "$waiting" -eq 0 ]; then quiet wait; return 0; fi
  pool || return 1

  while read -r uid name; do
    # The first seat of the pool that no pod runs on and none was handed.
    seat=$(awk -v keys="$WORK/keys" 'FILENAME != keys { used[$2] = 1; next } !($2 in used) { print; exit }' "$WORK/held" "$WORK/tried" "$WORK/keys")
    if [ -z "$seat" ]; then
      tell wait "no seat is free: $(awk -v u="$uid" '$1 == u { f = 1 } f { n++ } END { print n }' "$WORK/waiting") pods wait, and the $(awk 'END { print NR }' "$WORK/keys") seats of the pool are held"
      return 0
    fi
    line=${seat%% *}; key=${seat#* }
    # Written first: if this script is stopped in the middle, the seat is
    # this pod's until the pod has been asked.
    echo "$uid $key" >> "$WORK/tried"
    if sed -n "${line}p" "$WORK/pool" | k exec -i "$name" -c "$AGENT" -- redundanet identity take > /dev/null 2> "$WORK/err"; then
      drop tried "$uid"
      echo "$uid $key" >> "$WORK/held"
      say "the pod $name runs on the seat $(short "$key")"
    else
      tell "take.$uid" "the pod $name was handed the seat $(short "$key") and did not say that it took it; it is asked which device it is: $(first "$WORK/err")"
    fi
  done < "$WORK/waiting"
  quiet wait
  return 0
}

say "handing the seats of the Secret $POOL to the pods of $NAMESPACE that carry $WANTS"
looked=0
trap 'exit 0' TERM INT
while :; do
  look
  looked=$((looked + 1))
  if [ -n "$LOOKS" ] && [ "$looked" -ge "$LOOKS" ]; then exit 0; fi
  sleep "$EVERY" &
  wait $!
done
