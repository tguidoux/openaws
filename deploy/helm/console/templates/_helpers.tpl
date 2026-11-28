{{/*
Token Secret: local values win; under the umbrella chart, global.openaws.token
(the umbrella creates the `openaws-token` Secret from global.openaws.token.value).
*/}}
{{- define "console.globalToken" -}}
{{- (((.Values.global | default dict).openaws | default dict).token | default dict) | toYaml -}}
{{- end }}

{{- define "console.tokenSecret" -}}
{{- $g := include "console.globalToken" . | fromYaml -}}
{{- if .Values.openaws.token.secretName -}}{{ .Values.openaws.token.secretName }}
{{- else if $g.secretName -}}{{ $g.secretName }}
{{- else if $g.value -}}openaws-token
{{- else -}}{{ include "openaws.fullname" . }}-token{{- end -}}
{{- end }}

{{- define "console.tokenKey" -}}
{{- $g := include "console.globalToken" . | fromYaml -}}
{{- .Values.openaws.token.secretKey | default $g.secretKey | default "token" -}}
{{- end }}

{{/* The console chart creates its own token Secret only when standalone. */}}
{{- define "console.createToken" -}}
{{- $g := include "console.globalToken" . | fromYaml -}}
{{- if and (not .Values.openaws.token.secretName) (not $g.secretName) (not $g.value) -}}true{{- end -}}
{{- end }}
