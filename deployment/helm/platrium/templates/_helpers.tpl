{{/* The parts of this file take a dict of root ($) and name, which is engine, worker or conduit. */}}

{{- define "platrium.fullname" -}}
{{- $base := .root.Release.Name -}}
{{- if not (contains "platrium" $base) }}{{ $base = printf "%s-platrium" $base }}{{ end -}}
{{- printf "%s-%s" (trunc 54 $base | trimSuffix "-") .name -}}
{{- end }}

{{- define "platrium.selector" -}}
app.kubernetes.io/name: platrium
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .name }}
{{- end }}

{{- define "platrium.metadata" -}}
name: {{ include "platrium.fullname" . }}
namespace: {{ .root.Release.Namespace }}
labels:
  {{- include "platrium.selector" . | nindent 2 }}
  app.kubernetes.io/version: {{ .root.Values.image.tag | default .root.Chart.AppVersion | quote }}
  app.kubernetes.io/managed-by: {{ .root.Release.Service }}
  helm.sh/chart: {{ .root.Chart.Name }}-{{ .root.Chart.Version }}
{{- end }}

{{- define "platrium.serviceAccount" -}}
{{- with .Values.serviceAccount -}}
{{- if .create }}{{ .name | default (include "platrium.fullname" (dict "root" $ "name" "server")) }}{{ else }}{{ .name | default "default" }}{{ end -}}
{{- end -}}
{{- end }}

{{/* Settings from a map. A value that is a map itself says where the value is. Helm would
write large numbers as 1e+06, so they are written as JSON. */}}
{{- define "platrium.env" -}}
{{- range $name, $value := . }}
{{- if kindIs "map" $value }}
- name: {{ $name }}
  {{- toYaml $value | nindent 2 }}
{{- else if not (kindIs "invalid" $value) }}
- name: {{ $name }}
  value: {{ kindIs "string" $value | ternary $value (toJson $value) | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/* A deployment. The dict also has container, the YAML of what only this container has. */}}
{{- define "platrium.deployment" -}}
{{- $values := index .root.Values .name -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  {{- include "platrium.metadata" . | nindent 2 }}
spec:
  replicas: {{ $values.replicas }}
  selector:
    matchLabels:
      {{- include "platrium.selector" . | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "platrium.selector" . | nindent 8 }}
      {{- with $values.podAnnotations }}
      annotations:
        {{- toYaml . | nindent 8 }}
      {{- end }}
    spec:
      {{- if ne .name "conduit" }}
      serviceAccountName: {{ include "platrium.serviceAccount" .root }}
      {{- end }}
      # They don't talk to Kubernetes.
      automountServiceAccountToken: false
      # A pause before it stops, 30 seconds for what is running, and some to close.
      terminationGracePeriodSeconds: 45
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      {{- with .root.Values.imagePullSecrets }}
      imagePullSecrets:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      containers:
        - name: {{ .name }}
          image: {{ printf "%s/platrium/%s:%s" .root.Values.image.registry .name (.root.Values.image.tag | default .root.Chart.AppVersion) | quote }}
          imagePullPolicy: {{ .root.Values.image.pullPolicy }}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
          {{- .container | nindent 10 }}
          resources:
            {{- toYaml $values.resources | nindent 12 }}
          volumeMounts:
            - {name: tmp, mountPath: /tmp}
            {{- if ne .name "conduit" }}
            {{- with .root.Values.volumeMounts }}
            {{- toYaml . | nindent 12 }}
            {{- end }}
            {{- end }}
      volumes:
        - {name: tmp, emptyDir: {}}
        {{- if ne .name "conduit" }}
        {{- with .root.Values.volumes }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
        {{- end }}
      {{- range $key := list "nodeSelector" "tolerations" "affinity" }}
      {{- with index $values $key }}
      {{ $key }}:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{- end }}
{{- end }}

{{/* The settings that engines and workers have in common, and must agree on. */}}
{{- define "platrium.settings" -}}
{{- $key := index .Values.env "PLATRIUM_SECRET_KEY" -}}
{{- if and $key (not (kindIs "map" $key)) }}
{{- fail "Don't put PLATRIUM_SECRET_KEY into the values, which Helm keeps. Name a Secret that has it under envFrom." }}
{{- end -}}
{{- with .Values.envFrom -}}
envFrom:
  {{- toYaml . | nindent 2 }}
{{ end -}}
env:
  - {name: PLATRIUM_DEPLOYMENT_TYPE, value: cluster}
  {{- with .Values.trustedProxies }}
  - name: TRUSTED_PROXIES
    value: {{ join "," . | quote }}
  {{- end }}
  {{- with .Values.outboundPrivateNetworks }}
  - name: OUTBOUND_PRIVATE_NETWORKS
    value: {{ join "," . | quote }}
  {{- end }}
  {{- include "platrium.env" (omit .Values.env "PLATRIUM_DEPLOYMENT_TYPE") | nindent 2 }}
{{- end }}

{{- define "platrium.network" -}}
{{- $values := index .root.Values .name -}}
apiVersion: v1
kind: Service
metadata:
  {{- include "platrium.metadata" . | nindent 2 }}
  {{- with $values.service.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  type: {{ $values.service.type }}
  selector:
    {{- include "platrium.selector" . | nindent 4 }}
  ports:
    - {name: http, port: {{ $values.service.port }}, targetPort: http}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  {{- include "platrium.metadata" . | nindent 2 }}
spec:
  maxUnavailable: 1
  selector:
    matchLabels:
      {{- include "platrium.selector" . | nindent 6 }}
{{- with $values.ingress }}
{{- if .enabled }}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  {{- include "platrium.metadata" $ | nindent 2 }}
  {{- with .annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  {{- with .className }}
  ingressClassName: {{ . }}
  {{- end }}
  {{- $host := required (printf "%s.ingress.host is missing" $.name) .host }}
  {{- with .tlsSecret }}
  tls:
    - {hosts: [{{ $host | quote }}], secretName: {{ . }}}
  {{- end }}
  rules:
    - host: {{ $host | quote }}
      http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: {{ include "platrium.fullname" $ }}, port: {name: http}}}
{{- end }}
{{- end }}
{{- end }}
