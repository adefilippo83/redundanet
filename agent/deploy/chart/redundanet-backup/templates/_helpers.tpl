{{/* The release's name is the name of everything it makes. */}}
{{- define "rb.name" -}}
{{- .Release.Name | trunc 52 | trimSuffix "-" -}}
{{- end -}}

{{/* The two labels objects.jq knows this release's own objects by. */}}
{{- define "rb.selector" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "rb.labels" -}}
{{ include "rb.selector" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}

{{- define "rb.claim" -}}
{{- .Values.device.existingClaim | default (printf "%s-device" (include "rb.name" .)) -}}
{{- end -}}

{{/* Dropped everywhere; a container adds what its work needs. */}}
{{- define "rb.confined" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
seccompProfile: {type: RuntimeDefault}
{{- end -}}
