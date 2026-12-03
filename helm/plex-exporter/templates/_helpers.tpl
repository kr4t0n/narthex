{{- define "plex-exporter.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
The release name when it already holds the chart's name, else
"<release>-<chart>", so two releases can share a namespace.
*/}}
{{- define "plex-exporter.fullname" -}}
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

{{- define "plex-exporter.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "plex-exporter.selectorLabels" . }}
app.kubernetes.io/version: {{ include "plex-exporter.tag" . | trunc 63 | trimSuffix "-" | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Nothing that changes on upgrade: a Deployment's selector is immutable.
*/}}
{{- define "plex-exporter.selectorLabels" -}}
app.kubernetes.io/name: {{ include "plex-exporter.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "plex-exporter.tag" -}}
{{- default .Chart.AppVersion .Values.image.tag -}}
{{- end -}}

{{- define "plex-exporter.image" -}}
{{- printf "%s/%s:%s" (.Values.image.registry | default "docker.io") .Values.image.repository (include "plex-exporter.tag" .) -}}
{{- end -}}

{{- define "plex-exporter.secretName" -}}
{{- .Values.plex.existingSecret | default (include "plex-exporter.fullname" .) -}}
{{- end -}}

{{/*
Refuse values that would leave the exporter without a token or a server,
and the slips it would refuse at startup, which would crash-loop the pod.
The messages never quote url, which could hold a password or a token.
*/}}
{{- define "plex-exporter.validate" -}}
{{- if and .Values.plex.token .Values.plex.existingSecret -}}
{{- fail "Set plex.token or plex.existingSecret, not both." -}}
{{- end -}}
{{- if not (or .Values.plex.token .Values.plex.existingSecret) -}}
{{- fail "Set plex.token, or plex.existingSecret naming a Secret that holds the token." -}}
{{- end -}}
{{- if not (regexMatch "^https://[^/?#@\\s]+/?$" (toString .Values.plex.url)) -}}
{{- fail "plex.url must be https://<host>[:<port>] with no user, path, query or fragment, such as https://plex.example.com:32400." -}}
{{- end -}}
{{- with .Values.plex.tlsServerName -}}
{{- if not (regexMatch "^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?([.][A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$" (toString .)) -}}
{{- fail "plex.tlsServerName must be a host name only, such as abc.0123456789abcdef.plex.direct." -}}
{{- end -}}
{{- end -}}
{{- $interval := toString .Values.plex.refreshInterval -}}
{{- if not (and (regexMatch "^\\+?(([0-9]+(\\.[0-9]*)?|\\.[0-9]+)(ns|us|ms|s|m|h))+$" $interval) (regexMatch "[1-9]" $interval)) -}}
{{- fail (printf "plex.refreshInterval must be a positive Go duration with a unit, such as 60s or 5m, got %q." $interval) -}}
{{- end -}}
{{- end -}}
