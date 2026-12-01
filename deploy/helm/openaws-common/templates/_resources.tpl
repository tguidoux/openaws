{{/* ===================================================================== */}}
{{/* ConfigMap: server config.yaml                                          */}}
{{/* ===================================================================== */}}
{{- define "openaws.configmap" -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "openaws.fullname" . }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
data:
  config.yaml: |
    # serverSecret is injected from the Secret via the {{ include "openaws.serverSecretEnv" . }} env var
    {{- include "openaws.configYaml" . | nindent 4 }}
{{- end }}

{{/* ===================================================================== */}}
{{/* Secret                                                                 */}}
{{/* ===================================================================== */}}
{{- define "openaws.secret" -}}
{{- include "openaws.validateSecret" . -}}
{{- if not .Values.secret.existingSecret }}
apiVersion: v1
kind: Secret
metadata:
  name: {{ include "openaws.fullname" . }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
type: Opaque
stringData:
  serverSecret: {{ .Values.secret.serverSecret | quote }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* Deployment                                                             */}}
{{/* ===================================================================== */}}
{{- define "openaws.deployment" -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
spec:
  {{- if not .Values.autoscaling.enabled }}
  replicas: {{ .Values.replicaCount }}
  {{- end }}
  selector:
    matchLabels:
      {{- include "openaws.selectorLabels" . | nindent 6 }}
  template:
    metadata:
      annotations:
        checksum/config: {{ include "openaws.configYaml" . | sha256sum }}
        {{- with .Values.podAnnotations }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
      labels:
        {{- include "openaws.selectorLabels" . | nindent 8 }}
        {{- with .Values.podLabels }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
    spec:
      terminationGracePeriodSeconds: {{ .Values.terminationGracePeriodSeconds | default 30 }}
      serviceAccountName: {{ include "openaws.serviceAccountName" . }}
      {{- with .Values.priorityClassName }}
      priorityClassName: {{ . }}
      {{- end }}
      {{- with .Values.imagePullSecrets }}
      imagePullSecrets:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      securityContext:
        seccompProfile:
          type: RuntimeDefault
        {{- toYaml .Values.podSecurityContext | nindent 8 }}
      containers:
        - name: {{ include "openaws.service" . }}
          securityContext:
            {{- toYaml .Values.securityContext | nindent 12 }}
          image: "{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}"
          imagePullPolicy: {{ .Values.image.pullPolicy }}
          ports:
            - name: api
              containerPort: {{ include "openaws.port.api" . }}
              protocol: TCP
            - name: ui
              containerPort: {{ include "openaws.port.ui" . }}
              protocol: TCP
            - name: metrics
              containerPort: {{ include "openaws.port.metrics" . }}
              protocol: TCP
            - name: health
              containerPort: {{ include "openaws.port.health" . }}
              protocol: TCP
            {{- range .Values.extraPorts }}
            - name: {{ .name }}
              containerPort: {{ .containerPort | default .port }}
              protocol: {{ .protocol | default "TCP" }}
            {{- end }}
          {{- with .Values.readinessProbe }}
          readinessProbe:
            {{- toYaml . | nindent 12 }}
          {{- end }}
          {{- with .Values.livenessProbe }}
          livenessProbe:
            {{- toYaml . | nindent 12 }}
          {{- end }}
          {{- with .Values.startupProbe }}
          startupProbe:
            {{- toYaml . | nindent 12 }}
          {{- end }}
          env:
            - name: CONFIG_PATH
              value: /etc/openaws/config.yaml
            - name: {{ include "openaws.serverSecretEnv" . }}
              valueFrom:
                secretKeyRef:
                  name: {{ include "openaws.secretName" . }}
                  key: serverSecret
            {{- include "openaws.integrationEnv" . | nindent 12 }}
            {{- with .Values.extraEnv }}
            {{- toYaml . | nindent 12 }}
            {{- end }}
          {{- with .Values.extraEnvFrom }}
          envFrom:
            {{- toYaml . | nindent 12 }}
          {{- end }}
          resources:
            {{- toYaml .Values.resources | nindent 12 }}
          volumeMounts:
            - name: config
              mountPath: /etc/openaws
              readOnly: true
            {{- if .Values.persistence.enabled }}
            - name: data
              mountPath: {{ .Values.persistence.mountPath }}
            {{- end }}
            {{- with .Values.extraVolumeMounts }}
            {{- toYaml . | nindent 12 }}
            {{- end }}
      volumes:
        - name: config
          configMap:
            name: {{ include "openaws.fullname" . }}
        {{- if .Values.persistence.enabled }}
        - name: data
          persistentVolumeClaim:
            claimName: {{ .Values.persistence.existingClaim | default (include "openaws.fullname" .) }}
        {{- end }}
        {{- with .Values.extraVolumes }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
      {{- with .Values.nodeSelector }}
      nodeSelector:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{- with .Values.affinity }}
      affinity:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{- with .Values.tolerations }}
      tolerations:
        {{- toYaml . | nindent 8 }}
      {{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* Service                                                                */}}
{{/* ===================================================================== */}}
{{- define "openaws.serviceResource" -}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
  {{- with .Values.service.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  type: {{ .Values.service.type }}
  ports:
    - name: api
      port: {{ .Values.service.ports.api }}
      targetPort: api
      protocol: TCP
    {{- if include "openaws.exposeUI" . }}
    - name: ui
      port: {{ .Values.service.ports.ui }}
      targetPort: ui
      protocol: TCP
    {{- end }}
    - name: metrics
      port: {{ .Values.service.ports.metrics }}
      targetPort: metrics
      protocol: TCP
    {{- range .Values.extraPorts }}
    {{- if not (eq (toString .service) "false") }}
    - name: {{ .name }}
      port: {{ .port }}
      targetPort: {{ .name }}
      protocol: {{ .protocol | default "TCP" }}
    {{- end }}
    {{- end }}
  selector:
    {{- include "openaws.selectorLabels" . | nindent 4 }}
{{- end }}

{{/* ===================================================================== */}}
{{/* Ingress: each host routes to the api (default) or ui port              */}}
{{/* ===================================================================== */}}
{{- define "openaws.ingress" -}}
{{- if .Values.ingress.enabled -}}
{{- range .Values.ingress.hosts }}
{{- $hostPort := .port | default "api" }}
{{- range .paths }}
{{- if and (eq (toString (.port | default $hostPort)) "ui") (not $.Values.ingress.allowUI) }}
{{- fail (printf "%s: ingress routes to the web UI port; set ingress.allowUI=true to publish the UI (it requires a sign-in) and allow the ingress controller in networkPolicy.ui.from" (include "openaws.service" $)) }}
{{- end }}
{{- end }}
{{- end }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
  {{- with .Values.ingress.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  {{- if .Values.ingress.className }}
  ingressClassName: {{ .Values.ingress.className }}
  {{- end }}
  {{- if .Values.ingress.tls }}
  tls:
    {{- range .Values.ingress.tls }}
    - hosts:
        {{- range .hosts }}
        - {{ . | quote }}
        {{- end }}
      secretName: {{ .secretName }}
    {{- end }}
  {{- end }}
  rules:
    {{- range .Values.ingress.hosts }}
    - host: {{ .host | quote }}
      http:
        paths:
          {{- $port := .port | default "api" }}
          {{- range .paths }}
          - path: {{ .path }}
            pathType: {{ .pathType }}
            backend:
              service:
                name: {{ include "openaws.fullname" $ }}
                port:
                  name: {{ .port | default $port }}
          {{- end }}
    {{- end }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* HorizontalPodAutoscaler                                                */}}
{{/* ===================================================================== */}}
{{- define "openaws.hpa" -}}
{{- if .Values.autoscaling.enabled -}}
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: {{ include "openaws.fullname" . }}
  minReplicas: {{ .Values.autoscaling.minReplicas }}
  maxReplicas: {{ .Values.autoscaling.maxReplicas }}
  metrics:
    {{- if .Values.autoscaling.targetCPUUtilizationPercentage }}
    - type: Resource
      resource:
        name: cpu
        target:
          type: Utilization
          averageUtilization: {{ .Values.autoscaling.targetCPUUtilizationPercentage }}
    {{- end }}
    {{- if .Values.autoscaling.targetMemoryUtilizationPercentage }}
    - type: Resource
      resource:
        name: memory
        target:
          type: Utilization
          averageUtilization: {{ .Values.autoscaling.targetMemoryUtilizationPercentage }}
    {{- end }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* PodDisruptionBudget                                                    */}}
{{/* ===================================================================== */}}
{{- define "openaws.pdb" -}}
{{- if .Values.podDisruptionBudget.enabled -}}
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
spec:
  {{- if .Values.podDisruptionBudget.minAvailable }}
  minAvailable: {{ .Values.podDisruptionBudget.minAvailable }}
  {{- else if .Values.podDisruptionBudget.maxUnavailable }}
  maxUnavailable: {{ .Values.podDisruptionBudget.maxUnavailable }}
  {{- else }}
  maxUnavailable: 1
  {{- end }}
  selector:
    matchLabels:
      {{- include "openaws.selectorLabels" . | nindent 6 }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* PersistentVolumeClaim                                                  */}}
{{/* ===================================================================== */}}
{{- define "openaws.pvc" -}}
{{- if and .Values.persistence.enabled (not .Values.persistence.existingClaim) -}}
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
spec:
  accessModes:
    {{- toYaml .Values.persistence.accessModes | nindent 4 }}
  {{- if .Values.persistence.storageClass }}
  {{- if (eq "-" .Values.persistence.storageClass) }}
  storageClassName: ""
  {{- else }}
  storageClassName: {{ .Values.persistence.storageClass | quote }}
  {{- end }}
  {{- end }}
  resources:
    requests:
      storage: {{ .Values.persistence.size | quote }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* ServiceAccount                                                         */}}
{{/* ===================================================================== */}}
{{- define "openaws.serviceaccount" -}}
{{- if .Values.serviceAccount.create -}}
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ include "openaws.serviceAccountName" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
  {{- with .Values.serviceAccount.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
automountServiceAccountToken: false
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* NetworkPolicy                                                          */}}
{{/* ===================================================================== */}}
{{- define "openaws.networkpolicy" -}}
{{- if .Values.networkPolicy.enabled -}}
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
spec:
  podSelector:
    matchLabels:
      {{- include "openaws.selectorLabels" . | nindent 6 }}
  policyTypes:
    - Ingress
    - Egress
  ingress:
    {{- if .Values.networkPolicy.ingress.allowAll }}
    - {}
    {{- else }}
    # API, metrics and health: open (the API authenticates every request).
    - ports:
        - port: api
        - port: metrics
        - port: health
        {{- range .Values.extraPorts }}
        - port: {{ .name }}
          protocol: {{ .protocol | default "TCP" }}
        {{- end }}
    # Web UI: only the openaws console (and networkPolicy.ui.from).
    - from:
        - podSelector:
            matchLabels:
              app.kubernetes.io/name: console
              app.kubernetes.io/part-of: openaws
        {{- with (.Values.networkPolicy.ui | default dict).from }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
      ports:
        - port: ui
    {{- with .Values.networkPolicy.ingress.rules }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
    {{- end }}
  egress:
    {{- if .Values.networkPolicy.egress.allowAll }}
    - {}
    {{- else }}
    {{- toYaml .Values.networkPolicy.egress.rules | nindent 4 }}
    {{- end }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* ServiceMonitor (Prometheus Operator)                                   */}}
{{/* ===================================================================== */}}
{{- define "openaws.servicemonitor" -}}
{{- if .Values.serviceMonitor.enabled -}}
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: {{ include "openaws.fullname" . }}
  labels:
    {{- include "openaws.labels" . | nindent 4 }}
    {{- with .Values.serviceMonitor.labels }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
spec:
  selector:
    matchLabels:
      {{- include "openaws.selectorLabels" . | nindent 6 }}
  endpoints:
    - port: metrics
      path: /metrics
      interval: {{ .Values.serviceMonitor.interval | default "30s" }}
{{- end }}
{{- end }}

{{/* ===================================================================== */}}
{{/* Everything at once (used by service charts' templates/all.yaml)        */}}
{{/* ===================================================================== */}}
{{- define "openaws.all" -}}
{{- $parts := list "openaws.serviceaccount" "openaws.secret" "openaws.configmap" "openaws.pvc" "openaws.serviceResource" "openaws.deployment" "openaws.ingress" "openaws.hpa" "openaws.pdb" "openaws.networkpolicy" "openaws.servicemonitor" -}}
{{- range $parts }}
{{- $out := include . $ | trim }}
{{- if $out }}
---
{{ $out }}
{{- end }}
{{- end }}
{{- end }}
