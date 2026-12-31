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

{{/*
The agent's image. By its digest when the values give one: a digest names
the image's bytes, and a tag is a name that whoever can push to the
registry can point at another image. The tag is then not used.
*/}}
{{- define "rb.image" -}}
{{- if .Values.image.digest -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" .Values.image.digest) -}}
{{- fail "image.digest is sha256: and the 64 hex digits of the image's digest" -}}
{{- end -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- end -}}

{{/* Dropped everywhere; a container adds what its work needs. */}}
{{- define "rb.confined" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
seccompProfile: {type: RuntimeDefault}
{{- end -}}
