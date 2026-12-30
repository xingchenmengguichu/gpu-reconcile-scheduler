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

{{- define "gpu-reconcile-scheduler.imageReference" -}}
{{- $registry := trim (toString (.registry | default "")) -}}
{{- $repository := trim (toString (.repository | default "")) -}}
{{- $tag := trim (toString (.tag | default "")) -}}
{{- $digest := trim (toString (.digest | default "")) -}}
{{- $prefixRegistry := .prefixRegistry | default false -}}
{{- if eq $repository "" -}}
{{- fail "image.repository is required" -}}
{{- end -}}
{{- $hasDigest := contains "@" $repository -}}
{{- if and $hasDigest $digest -}}
{{- fail "image repository already contains a digest; leave image.digest empty" -}}
{{- end -}}
{{- if $hasDigest -}}
{{- if not (regexMatch "^[^@]+@sha256:[0-9a-f]{64}$" $repository) -}}
{{- fail (printf "image reference %q is malformed; expected repository@sha256:<64 lowercase hex>" $repository) -}}
{{- end -}}
{{- end -}}
{{- $base := $repository -}}
{{- if and $prefixRegistry $registry -}}
{{- $first := first (splitList "/" $repository) -}}
{{- if not (or (contains "." $first) (contains ":" $first) (eq $first "localhost")) -}}
{{- $base = printf "%s/%s" $registry $repository -}}
{{- end -}}
{{- end -}}
{{- if $hasDigest -}}
{{- $base -}}
{{- else if $digest -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" $digest) -}}
{{- fail (printf "image digest %q is malformed; expected sha256:<64 lowercase hex>" $digest) -}}
{{- end -}}
{{- printf "%s@%s" $base $digest -}}
{{- else if $tag -}}
{{- printf "%s:%s" $base $tag -}}
{{- else -}}
{{- fail (printf "image %q needs tag or digest" $repository) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.image" -}}
{{- include "gpu-reconcile-scheduler.imageReference" (dict "registry" .Values.registry "repository" .Values.image.repository "tag" .Values.image.tag "digest" (.Values.image.digest | default "") "prefixRegistry" true) -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requireFileName" -}}
{{- $value := trim (toString (.value | default "")) -}}
{{- if or (eq $value "") (eq $value ".") (eq $value "..") (contains "/" $value) (contains "\\" $value) -}}
{{- fail (printf "%s must be a single file name" .name) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requireAbsolutePath" -}}
{{- $value := trim (toString (.value | default "")) -}}
{{- if or (eq $value "") (not (hasPrefix "/" $value)) (ne $value (clean $value)) -}}
{{- fail (printf "%s must be a clean absolute path" .name) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requirePositiveDuration" -}}
{{- $value := trim (toString (.value | default "")) -}}
{{- $pattern := "^([0-9]+(\\.[0-9]+)?(ns|us|ms|s|m|h))+$" -}}
{{- if or (eq $value "") (hasPrefix "-" $value) (not (regexMatch $pattern $value)) (regexMatch "^0+(\\.0+)?(ns|us|ms|s|m|h)$" $value) -}}
{{- fail (printf "%s must be a positive Go duration" .name) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.webhookExemptNamespaces" -}}
{{- $namespaces := .exemptNamespaces | default list -}}
{{- if not (kindIs "slice" $namespaces) -}}
{{- fail "activeLoop.leaseGateController.webhook.exemptNamespaces must be a list" -}}
{{- end -}}
{{- $cleaned := list -}}
{{- range $item := $namespaces -}}
{{- $namespace := trim (toString $item) -}}
{{- if or (eq $namespace "") (contains "," $namespace) -}}
{{- fail "activeLoop.leaseGateController.webhook.exemptNamespaces entries must be non-empty namespace names without commas" -}}
{{- end -}}
{{- if or (gt (len $namespace) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $namespace)) -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.exemptNamespaces entry %q must be a valid Kubernetes namespace name" $namespace) -}}
{{- end -}}
{{- if not (has $namespace $cleaned) -}}
{{- $cleaned = append $cleaned $namespace -}}
{{- end -}}
{{- end -}}
{{- join "," $cleaned -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.webhookExemptionLabel" -}}
{{- $raw := trim (toString (.value | default "")) -}}
{{- if ne $raw "" -}}
{{- $parts := splitList "=" $raw -}}
{{- if ne (len $parts) 2 -}}
{{- fail "activeLoop.leaseGateController.webhook.exemptionLabel must be key=value" -}}
{{- end -}}
{{- $key := trim (index $parts 0) -}}
{{- $value := trim (index $parts 1) -}}
{{- if or (eq $key "") (eq $value "") -}}
{{- fail "activeLoop.leaseGateController.webhook.exemptionLabel must be key=value" -}}
{{- end -}}
{{- printf "%s=%s" $key $value -}}
{{- end -}}
{{- end -}}
