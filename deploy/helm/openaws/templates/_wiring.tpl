{{/* Name of the Secret holding the shared openaws token. */}}
{{- define "openaws.umbrella.tokenSecret" -}}
{{- .Values.global.openaws.token.secretName | default "openaws-token" -}}
{{- end }}
