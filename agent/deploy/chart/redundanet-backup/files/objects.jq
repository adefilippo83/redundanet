# One kind's list, or one object, as the cluster gives it, to its objects
# as `kubectl apply` takes them back. Called with gv, kind, release, chart.

# Annotations a cluster writes about where an object ended up.
def placed: [
  "pv.kubernetes.io/", "volume.kubernetes.io/", "volume.beta.kubernetes.io/",
  "deployment.kubernetes.io/", "kubectl.kubernetes.io/last-applied-configuration"
];

(if has("items") then (.items // [])[] else . end)
| .apiVersion = $gv | .kind = $kind
# What another object owns is made again by its owner.
| select(((.metadata.ownerReferences // []) | length) == 0)
| select(.metadata.deletionTimestamp == null)
# A job that ran would run again.
| select($kind != "Job")
# What every namespace is given.
| select(($kind == "ConfigMap" and .metadata.name == "kube-root-ca.crt") | not)
| select(($kind == "ServiceAccount" and .metadata.name == "default") | not)
| select(($kind == "Secret" and .type == "kubernetes.io/service-account-token") | not)
# This release itself: Helm installs it before anything is given back.
| select(($kind == "Secret" and .type == "helm.sh/release.v1" and .metadata.labels.name == $release) | not)
| select((.metadata.labels["app.kubernetes.io/name"] == $chart and .metadata.labels["app.kubernetes.io/instance"] == $release) | not)
| del(.metadata.uid, .metadata.resourceVersion, .metadata.creationTimestamp, .metadata.generation,
      .metadata.managedFields, .metadata.selfLink, .status)
| if .metadata.annotations then
    .metadata.annotations |= with_entries(select(.key as $k | placed | any(. as $p | $k | startswith($p)) | not))
    | if (.metadata.annotations | length) == 0 then del(.metadata.annotations) else . end
  else . end
| if $kind == "PersistentVolumeClaim" then del(.spec.volumeName) else . end
| if $kind == "Service" then del(.spec.clusterIP, .spec.clusterIPs) else . end
| if $kind == "Namespace" then del(.spec.finalizers) else . end
