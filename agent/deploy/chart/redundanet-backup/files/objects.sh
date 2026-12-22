#!/bin/sh
# objects.sh DIR: the objects of this namespace, read through the kubectl
# container, which answers the pod's loopback (kubectl proxy) with the
# rights of the pod's service account: reading, in this namespace alone.
#
#   DIR/raw/KIND.json            each kind as the cluster gives it
#   DIR/apply/1-first.json       the same objects as `kubectl apply` takes
#                                them back, without what a cluster sets by
#                                itself: everything but the workloads
#   DIR/apply/2-workloads.json   the deployments and their like
#
# In neither: what a cluster makes again by itself (pods, events,
# endpoints, leases), and the Secret the phrase came from. Not in apply/:
# what another object owns, jobs, and this release's own objects
# (objects.jq).
out=$1
api=http://127.0.0.1:8001
ns=$NAMESPACE
new=$out/.new
tmp=/work/tmp
get() { wget -q -T 60 -O "$2" "$api$1" 2>/dev/null; }

# The kubectl container may start after this one.
n=0
until get /version "$tmp/version.json"; do
  n=$((n + 1))
  if [ "$n" -ge 30 ]; then echo "objects: the kubectl container does not answer"; exit 1; fi
  sleep 2
done

rm -rf "$new"; mkdir -p "$new/raw" "$new/apply"
items=$tmp/items.ndjson; : > "$items"
kinds=0; unread=

# clean FILE APIVERSION KIND: the file's objects, one a line, as apply takes them.
clean() {
  jq -c --arg gv "$2" --arg kind "$3" --arg release "$RELEASE" --arg chart "$CHART" \
    -f /scripts/objects.jq "$1" >> "$items"
}

if get "/api/v1/namespaces/$ns" "$new/raw/namespace.json"; then
  clean "$new/raw/namespace.json" v1 Namespace
else
  rm -f "$new/raw/namespace.json"; unread="$unread namespace"
fi

groups=$tmp/groups
echo api/v1 > "$groups"
if ! get /apis "$tmp/apis.json"; then echo "objects: the list of API groups could not be read"; exit 1; fi
jq -r '.groups[].preferredVersion.groupVersion | "apis/" + .' "$tmp/apis.json" >> "$groups"

while read -r gv; do
  # A group whose own server is away is passed by: the others are read.
  if ! get "/$gv" "$tmp/resources.json"; then unread="$unread $gv"; continue; fi
  ver=${gv#api/}; ver=${ver#apis/}                  # v1, or GROUP/VERSION
  group=${ver%/*}; [ "$group" = "$ver" ] && group=  # the core group has no name
  jq -r '.resources[] | select(.namespaced and (.name | contains("/") | not) and ((.verbs // []) | index("list") != null)) | .name + " " + .kind' \
    "$tmp/resources.json" > "$tmp/names"
  while read -r name kind; do
    case "$name" in events|endpoints|endpointslices|leases|pods|podmetrics) continue ;; esac
    file=$name${group:+.$group}.json
    if get "/$gv/namespaces/$ns/$name" "$tmp/list.json" &&
      jq -c --arg phrase "$PHRASE_SECRET" 'if $phrase != "" and .kind == "SecretList" then .items |= map(select(.metadata.name != $phrase)) else . end' \
        "$tmp/list.json" > "$new/raw/$file"; then
      :
    elif [ -f "$out/raw/$file" ]; then
      # Not read this time: the copy of the backup before stands in.
      cp "$out/raw/$file" "$new/raw/$file"; unread="$unread $name(kept-from-the-backup-before)"
    else
      rm -f "$new/raw/$file"; unread="$unread $name"; continue
    fi
    clean "$new/raw/$file" "$ver" "$kind"
    kinds=$((kinds + 1))
  done < "$tmp/names"
done < "$groups"

work='["Deployment","StatefulSet","DaemonSet","CronJob","ReplicationController"]'
jq -s --argjson work "$work" '{apiVersion: "v1", kind: "List", items: map(select(.kind as $k | $work | index($k) == null))}' \
  "$items" > "$new/apply/1-first.json" &&
  jq -s --argjson work "$work" '{apiVersion: "v1", kind: "List", items: map(select(.kind as $k | $work | index($k) != null))}' \
    "$items" > "$new/apply/2-workloads.json" || { echo "objects: the lists to give back could not be written"; exit 1; }

rm -rf "$out/raw" "$out/apply"
mv "$new/raw" "$new/apply" "$out/" && rmdir "$new"
echo "objects: $kinds kinds read, $(wc -l < "$items") objects to give back"
if [ -n "$unread" ]; then echo "objects: could not be read:$unread"; fi
exit 0
