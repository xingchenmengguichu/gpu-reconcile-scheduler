{{- define "gpu-reconcile-scheduler.name" -}}
{{- .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "gpu-reconcile-scheduler.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: gpu-reconcile-scheduler
{{- end -}}

{{- define "gpu-reconcile-scheduler.selectorLabels" -}}
app.kubernetes.io/name: {{ include "gpu-reconcile-scheduler.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "gpu-reconcile-scheduler.serviceAccountName" -}}
{{- include "gpu-reconcile-scheduler.fullname" . -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.image" -}}
{{- printf "%s/%s:%s" .Values.registry .Values.image.repository .Values.image.tag -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.featureGates" -}}
{{- $gates := list -}}
{{- range $name, $enabled := .Values.featureGates -}}
{{- $gates = append $gates (printf "%s=%t" $name $enabled) -}}
{{- end -}}
{{- join "," $gates -}}
{{- end -}}
