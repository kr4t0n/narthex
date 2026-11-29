{{- define "pcloud-exporter.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
The release name when it already holds the chart's name, else
"<release>-<chart>", so two releases can share a namespace.
*/}}
{{- define "pcloud-exporter.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "pcloud-exporter.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "pcloud-exporter.selectorLabels" . }}
app.kubernetes.io/version: {{ include "pcloud-exporter.tag" . | trunc 63 | trimSuffix "-" | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Nothing that changes on upgrade: a Deployment's selector is immutable.
*/}}
{{- define "pcloud-exporter.selectorLabels" -}}
app.kubernetes.io/name: {{ include "pcloud-exporter.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "pcloud-exporter.tag" -}}
{{- default .Chart.AppVersion .Values.image.tag -}}
{{- end -}}

{{- define "pcloud-exporter.image" -}}
{{- printf "%s/%s:%s" (.Values.image.registry | default "docker.io") .Values.image.repository (include "pcloud-exporter.tag" .) -}}
{{- end -}}

{{- define "pcloud-exporter.secretName" -}}
{{- .Values.pcloud.existingSecret | default (include "pcloud-exporter.fullname" .) -}}
{{- end -}}

{{/*
Refuse values that would leave the exporter without a token, and the slips
it would refuse at startup, which would crash-loop the pod. The messages
never quote apiUrl, which could hold a password or a token.
*/}}
{{- define "pcloud-exporter.validate" -}}
{{- if and .Values.pcloud.accessToken .Values.pcloud.existingSecret -}}
{{- fail "Set pcloud.accessToken or pcloud.existingSecret, not both." -}}
{{- end -}}
{{- if not (or .Values.pcloud.accessToken .Values.pcloud.existingSecret) -}}
{{- fail "Set pcloud.accessToken, or pcloud.existingSecret naming a Secret that holds the token." -}}
{{- end -}}
{{- if not (regexMatch "^https://[^/?#@\\s]+/?$" (toString .Values.pcloud.apiUrl)) -}}
{{- fail "pcloud.apiUrl must be https://<host> with no user, path, query or fragment, such as https://api.pcloud.com." -}}
{{- end -}}
{{- $interval := toString .Values.pcloud.refreshInterval -}}
{{- if not (and (regexMatch "^\\+?(([0-9]+(\\.[0-9]*)?|\\.[0-9]+)(ns|us|ms|s|m|h))+$" $interval) (regexMatch "[1-9]" $interval)) -}}
{{- fail (printf "pcloud.refreshInterval must be a positive Go duration with a unit, such as 60s or 5m, got %q." $interval) -}}
{{- end -}}
{{- end -}}
