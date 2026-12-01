{{/*
openaws-common: helpers shared by every service chart.

Conventions (convention over configuration):
  - The chart name is the service name and the top-level config section
    (chart "sqs" -> config.sqs.*, env var SQS__SERVERSECRET, image sqs-server).
  - .Values.config is rendered verbatim as the server's config.yaml.
  - The server secret lives in a Secret (secret.serverSecret or secret.existingSecret)
    and is injected as <SERVICE>__SERVERSECRET.
*/}}

{{- define "openaws.service" -}}
{{- default .Chart.Name .Values.serviceName -}}
{{- end }}

{{- define "openaws.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "openaws.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "openaws.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "openaws.selectorLabels" -}}
app.kubernetes.io/name: {{ include "openaws.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "openaws.labels" -}}
helm.sh/chart: {{ include "openaws.chart" . }}
{{ include "openaws.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: openaws
{{- end }}

{{- define "openaws.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "openaws.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "openaws.secretName" -}}
{{- default (include "openaws.fullname" .) .Values.secret.existingSecret }}
{{- end }}

{{- define "openaws.serverSecretEnv" -}}
{{- printf "%s__SERVERSECRET" (include "openaws.service" . | upper) }}
{{- end }}

{{- define "openaws.validateSecret" -}}
{{- if and (not .Values.secret.existingSecret) (not .Values.secret.serverSecret) -}}
{{- fail (printf "%s: either secret.serverSecret or secret.existingSecret must be set. Refusing to install with an empty server secret." (include "openaws.service" .)) -}}
{{- end -}}
{{- end }}

{{/* Container port numbers, read from the rendered server config. */}}
{{- define "openaws.port.api" -}}{{ .Values.config.server.port }}{{- end }}
{{- define "openaws.port.ui" -}}{{ .Values.config.ui.port }}{{- end }}
{{- define "openaws.port.metrics" -}}{{ .Values.config.metrics.port }}{{- end }}
{{- define "openaws.port.health" -}}{{ .Values.config.health.port }}{{- end }}

{{/*
Server config.yaml: .Values.config with defaults that depend on the release
(nodeAddress defaults to the in-cluster service address). serverSecret is never
written to the ConfigMap.
*/}}
{{- define "openaws.configYaml" -}}
{{- $cfg := deepCopy .Values.config -}}
{{- $svc := include "openaws.service" . -}}
{{- $section := get $cfg $svc | default dict -}}
{{- if not (get $section "nodeAddress") -}}
{{- $_ := set $section "nodeAddress" (printf "%s.%s.svc:%v" (include "openaws.fullname" .) .Release.Namespace .Values.service.ports.api) -}}
{{- end -}}
{{- $_ := unset $section "serverSecret" -}}
{{- $_ := set $cfg $svc $section -}}
{{- toYaml $cfg -}}
{{- end }}

{{/*
openaws integration (admin API + console registration).
Values come from the service chart (`openaws:`) or, when installed through the
umbrella chart, from `global.openaws` so every service registers with the
console automatically.
  openaws.token.secretName / secretKey : Secret holding the shared token
  openaws.console.url                  : console URL (empty = no registration)
*/}}
{{- define "openaws.integration" -}}
{{- $local := .Values.openaws | default dict -}}
{{- $global := (.Values.global | default dict).openaws | default dict -}}
{{- $gt := $global.token | default dict -}}
{{- $gc := $global.console | default dict -}}
{{- $lt := $local.token | default dict -}}
{{- $lc := $local.console | default dict -}}
{{- $gi := $global.iam | default dict -}}
{{- $li := $local.iam | default dict -}}
{{- /* Umbrella: a token value means the umbrella created the openaws-token Secret. */ -}}
{{- $secretName := $lt.secretName | default $gt.secretName | default (ternary "openaws-token" "" (not (empty $gt.value))) -}}
{{- $secretKey := $lt.secretKey | default $gt.secretKey | default "token" -}}
{{- $url := $lc.url | default $gc.url | default (ternary "http://openaws-console:9320" "" (eq (toString $global.consoleEnabled) "true")) -}}
{{- $iamURL := $li.url | default $gi.url | default (ternary "http://openaws-iam:9380" "" (eq (toString $global.iamEnabled) "true")) -}}
{{- /* OpenIAM itself authorizes in-process. */ -}}
{{- if eq (include "openaws.service" .) "iam" }}{{ $iamURL = "" }}{{ end -}}
{{- dict "token" (dict "secretName" $secretName "secretKey" $secretKey) "console" (dict "url" $url) "iam" (dict "url" $iamURL) | toYaml -}}
{{- end }}

{{- define "openaws.integrationEnv" -}}
{{- $i := include "openaws.integration" . | fromYaml -}}
{{- if $i.token.secretName }}
- name: OPENAWS__TOKEN
  valueFrom:
    secretKeyRef:
      name: {{ $i.token.secretName }}
      key: {{ $i.token.secretKey | default "token" }}
{{- end }}
{{- if $i.iam.url }}
- name: OPENAWS__IAM__URL
  value: {{ $i.iam.url | quote }}
{{- end }}
{{- if $i.console.url }}
- name: OPENAWS__CONSOLE__URL
  value: {{ $i.console.url | quote }}
- name: OPENAWS__CONSOLE__APIURL
  value: {{ printf "http://%s.%s.svc:%v" (include "openaws.fullname" .) .Release.Namespace .Values.service.ports.api | quote }}
{{- with (get (get .Values.config (include "openaws.service" .) | default dict) "nodeAddress") }}
- name: OPENAWS__CONSOLE__PUBLICURL
  value: {{ (hasPrefix "http" .) | ternary . (printf "http://%s" .) | quote }}
{{- end }}
{{- if .Values.config.ui.enabled }}
- name: OPENAWS__CONSOLE__UIURL
  value: {{ printf "http://%s.%s.svc:%v" (include "openaws.fullname" .) .Release.Namespace .Values.service.ports.ui | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Whether the web UI port is published on the Service: when the UI is enabled
and either the console proxies it (console registration configured) or
service.exposeUI is true. The UI requires a sign-in, but it gives full access
to the service's data, so it is not published by default.
*/}}
{{- define "openaws.exposeUI" -}}
{{- $i := include "openaws.integration" . | fromYaml -}}
{{- if and .Values.config.ui.enabled (or .Values.service.exposeUI $i.console.url) -}}true{{- end -}}
{{- end }}
