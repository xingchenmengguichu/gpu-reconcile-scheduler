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

{{- define "gpu-reconcile-scheduler.requirePositiveDuration" -}}
{{- include "gpu-reconcile-scheduler.activeLoop.requirePositiveDuration" (dict "name" .name "value" .value) -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requirePositiveDuration" -}}
{{- $value := trim (toString (.value | default "")) -}}
{{- $pattern := "^([0-9]+(\\.[0-9]+)?(ns|us|ms|s|m|h))+$" -}}
{{- if or (eq $value "") (hasPrefix "-" $value) (not (regexMatch $pattern $value)) -}}
{{- fail (printf "%s must be a positive Go duration" .name) -}}
{{- end -}}
{{- $total := 0.0 -}}
{{- range $part := regexFindAll "[0-9]+(\\.[0-9]+)?(ns|us|ms|s|m|h)" $value -1 -}}
{{- $unit := last (regexFindAll "(ns|us|ms|s|m|h)" $part -1) -}}
{{- $number := float64 (trimSuffix $unit $part) -}}
{{- if eq $unit "h" -}}
{{- $total = addf $total (mulf $number 3600000000000.0) -}}
{{- else if eq $unit "m" -}}
{{- $total = addf $total (mulf $number 60000000000.0) -}}
{{- else if eq $unit "s" -}}
{{- $total = addf $total (mulf $number 1000000000.0) -}}
{{- else if eq $unit "ms" -}}
{{- $total = addf $total (mulf $number 1000000.0) -}}
{{- else if eq $unit "us" -}}
{{- $total = addf $total (mulf $number 1000.0) -}}
{{- else -}}
{{- $total = addf $total $number -}}
{{- end -}}
{{- end -}}
{{- if le $total 0.0 -}}
{{- fail (printf "%s must be a positive Go duration" .name) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requireBoolean" -}}
{{- if not (kindIs "bool" .value) -}}
{{- fail (printf "%s must be a boolean" .name) -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requireInteger" -}}
{{- $value := .value -}}
{{- if or (kindIs "string" $value) (kindIs "bool" $value) (not (or (kindIs "int64" $value) (kindIs "int" $value) (kindIs "float64" $value))) -}}
{{- fail (printf "%s must be an integer" .name) -}}
{{- end -}}
{{- if kindIs "float64" $value -}}
{{- if ne (float64 (int64 $value)) (float64 $value) -}}
{{- fail (printf "%s must be an integer" .name) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.requireWholeSecondDuration" -}}
{{- $value := trim (toString (.value | default "")) -}}
{{- include "gpu-reconcile-scheduler.activeLoop.requirePositiveDuration" (dict "name" .name "value" $value) -}}
{{- if not (regexMatch "^([0-9]+(h|m|s))+$" $value) -}}
{{- fail (printf "%s must be a positive whole number of seconds" .name) -}}
{{- end -}}
{{- $total := 0 -}}
{{- range $part := regexFindAll "[0-9]+[hms]" $value -1 -}}
{{- $unit := last (regexFindAll "[hms]" $part -1) -}}
{{- $number := int (trimSuffix $unit $part) -}}
{{- if eq $unit "h" -}}
{{- $total = add $total (mul $number 3600) -}}
{{- else if eq $unit "m" -}}
{{- $total = add $total (mul $number 60) -}}
{{- else -}}
{{- $total = add $total $number -}}
{{- end -}}
{{- end -}}
{{- if lt $total 1 -}}
{{- fail (printf "%s must be at least one second" .name) -}}
{{- end -}}
{{- printf "%d" $total -}}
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

{{- define "gpu-reconcile-scheduler.activeLoop.webhookNamespaceSelectorValues" -}}
{{- $watchedNamespace := trim (toString (.watchedNamespace | default "")) -}}
{{- $values := list $watchedNamespace -}}
{{- $exemptNamespacesCSV := trim (toString (.exemptNamespacesCSV | default "")) -}}
{{- if ne $exemptNamespacesCSV "" -}}
{{- range $namespace := splitList "," $exemptNamespacesCSV -}}
{{- $values = append $values $namespace -}}
{{- end -}}
{{- end -}}
{{- join "," (sortAlpha (uniq $values)) -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.validateWebhookNamespaceSelector" -}}
{{- $watchedNamespace := trim (toString (.watchedNamespace | default "")) -}}
{{- $selector := .namespaceSelector | default dict -}}
{{- if not (kindIs "map" $selector) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector must be a label selector map" -}}
{{- end -}}
{{- $exemptNamespacesCSV := trim (toString (.exemptNamespacesCSV | default "")) -}}
{{- $exemptNamespaces := list -}}
{{- if ne $exemptNamespacesCSV "" -}}
{{- $exemptNamespaces = splitList "," $exemptNamespacesCSV -}}
{{- end -}}
{{- if $selector -}}
{{- $selectorKeys := keys $selector | sortAlpha -}}
{{- if eq (join "," $selectorKeys) "matchLabels" -}}
{{- if gt (len $exemptNamespaces) 0 -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchLabels cannot be combined with non-empty exemptNamespaces; use matchExpressions selecting the watched namespace and every exempt namespace" -}}
{{- end -}}
{{- $selectorLabels := index $selector "matchLabels" -}}
{{- if not (kindIs "map" $selectorLabels) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchLabels must be a label map" -}}
{{- end -}}
{{- $labelKeys := keys $selectorLabels | sortAlpha -}}
{{- if ne (join "," $labelKeys) "kubernetes.io/metadata.name" -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchLabels must contain only kubernetes.io/metadata.name" -}}
{{- end -}}
{{- $selectedNamespace := trim (toString (index $selectorLabels "kubernetes.io/metadata.name")) -}}
{{- if ne $selectedNamespace $watchedNamespace -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector must select the watched namespace %q, not %q" $watchedNamespace $selectedNamespace) -}}
{{- end -}}
{{- else if eq (join "," $selectorKeys) "matchExpressions" -}}
{{- $expressions := index $selector "matchExpressions" -}}
{{- if not (kindIs "slice" $expressions) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must be a list" -}}
{{- end -}}
{{- if ne (len $expressions) 1 -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must contain exactly one expression" -}}
{{- end -}}
{{- $expression := index $expressions 0 -}}
{{- if not (kindIs "map" $expression) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions entries must be maps" -}}
{{- end -}}
{{- $expressionKeys := keys $expression | sortAlpha -}}
{{- if ne (join "," $expressionKeys) "key,operator,values" -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must contain only key, operator, and values" -}}
{{- end -}}
{{- $expressionKey := trim (toString (index $expression "key")) -}}
{{- if ne $expressionKey "kubernetes.io/metadata.name" -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must use key kubernetes.io/metadata.name" -}}
{{- end -}}
{{- $expressionOperator := trim (toString (index $expression "operator")) -}}
{{- if ne $expressionOperator "In" -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must use operator In" -}}
{{- end -}}
{{- $rawValues := index $expression "values" -}}
{{- if not (kindIs "slice" $rawValues) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions values must be a list" -}}
{{- end -}}
{{- if eq (len $rawValues) 0 -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions values must not be empty" -}}
{{- end -}}
{{- $values := list -}}
{{- range $item := $rawValues -}}
{{- $namespace := trim (toString $item) -}}
{{- if or (eq $namespace "") (contains "," $namespace) -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions values must be non-empty namespace names without commas" -}}
{{- end -}}
{{- if or (gt (len $namespace) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $namespace)) -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions value %q must be a valid Kubernetes namespace name" $namespace) -}}
{{- end -}}
{{- if has $namespace $values -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must not repeat namespace %q" $namespace) -}}
{{- end -}}
{{- $values = append $values $namespace -}}
{{- end -}}
{{- if not (has $watchedNamespace $values) -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must include the watched namespace %q" $watchedNamespace) -}}
{{- end -}}
{{- range $exemptNamespace := $exemptNamespaces -}}
{{- if not (has $exemptNamespace $values) -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must include exempt namespace %q" $exemptNamespace) -}}
{{- end -}}
{{- end -}}
{{- $allowedNamespaces := append $exemptNamespaces $watchedNamespace -}}
{{- range $namespace := $values -}}
{{- if not (has $namespace $allowedNamespaces) -}}
{{- fail (printf "activeLoop.leaseGateController.webhook.namespaceSelector.matchExpressions must not select unlisted namespace %q" $namespace) -}}
{{- end -}}
{{- end -}}
{{- else -}}
{{- fail "activeLoop.leaseGateController.webhook.namespaceSelector must contain only matchLabels selecting the watched namespace or matchExpressions selecting kubernetes.io/metadata.name with operator In" -}}
{{- end -}}
{{- end -}}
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

{{- define "gpu-reconcile-scheduler.activeLoop.observerBaselines" -}}
{{- $raw := .value -}}
{{- if not (kindIs "map" $raw) -}}
{{- fail "activeLoop.observer.deviceReleaseBaselines must be a map of card ID to baseline fields" -}}
{{- end -}}
{{- $cards := dict -}}
{{- range $cardID := (keys $raw | sortAlpha) -}}
{{- $card := trim (toString $cardID) -}}
{{- if eq $card "" -}}
{{- fail "activeLoop.observer.deviceReleaseBaselines card IDs must not be empty" -}}
{{- end -}}
{{- if ne $card (toString $cardID) -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines card ID %q must not have surrounding whitespace" (toString $cardID)) -}}
{{- end -}}
{{- $entry := index $raw $cardID -}}
{{- if not (kindIs "map" $entry) -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s must be a map" $card) -}}
{{- end -}}
{{- $normalized := dict -}}
{{- range $field := (keys $entry | sortAlpha) -}}
{{- $value := index $entry $field -}}
{{- if eq $field "used_mib" -}}
{{- include "gpu-reconcile-scheduler.activeLoop.requireInteger" (dict "name" (printf "activeLoop.observer.deviceReleaseBaselines.%s.used_mib" $card) "value" $value) -}}
{{- $number := int64 $value -}}
{{- if lt $number 0 -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s.used_mib must be >= 0" $card) -}}
{{- end -}}
{{- $_ := set $normalized "used_mib" $number -}}
{{- else if eq $field "used_slices" -}}
{{- include "gpu-reconcile-scheduler.activeLoop.requireInteger" (dict "name" (printf "activeLoop.observer.deviceReleaseBaselines.%s.used_slices" $card) "value" $value) -}}
{{- $number := int64 $value -}}
{{- if lt $number 0 -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s.used_slices must be >= 0" $card) -}}
{{- end -}}
{{- $_ := set $normalized "used_slices" $number -}}
{{- else if eq $field "uuid" -}}
{{- if not (kindIs "string" $value) -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s.uuid must be a string" $card) -}}
{{- end -}}
{{- $text := trim $value -}}
{{- if ne $text "" -}}
{{- $_ := set $normalized "uuid" $text -}}
{{- end -}}
{{- else if eq $field "pci_address" -}}
{{- if not (kindIs "string" $value) -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s.pci_address must be a string" $card) -}}
{{- end -}}
{{- $text := trim $value -}}
{{- if ne $text "" -}}
{{- $_ := set $normalized "pci_address" $text -}}
{{- end -}}
{{- else -}}
{{- fail (printf "activeLoop.observer.deviceReleaseBaselines.%s has unsupported field %q" $card $field) -}}
{{- end -}}
{{- end -}}
{{- if not (hasKey $normalized "used_mib") -}}
{{- $_ := set $normalized "used_mib" (int64 0) -}}
{{- end -}}
{{- if not (hasKey $normalized "used_slices") -}}
{{- $_ := set $normalized "used_slices" (int64 0) -}}
{{- end -}}
{{- $_ := set $cards $card $normalized -}}
{{- end -}}
{{- toJson (dict "cards" $cards) -}}
{{- end -}}

{{- define "gpu-reconcile-scheduler.activeLoop.collectorScript" -}}
#!/bin/sh
# Writes the shared atomic telemetry snapshot read by admission, extender,
# and observer. Failures are logged and retried on the next interval.
set -u
while true; do
{{- if eq .source "dcgm" }}
  if ! gpu-reconcile-scheduler telemetry collect \
    -dcgm-url "{{ .dcgmURL }}" \
    -node "$NODE_NAME" \
    -form "{{ .form }}" \
    -slice-count {{ .sliceCount }} \
    -dcgm-token-env {{ .dcgmTokenEnv }} \
    {{- if .dcgmCA }}
    -dcgm-ca "{{ .dcgmCA }}" \
    {{- end }}
    -dcgm-timeout {{ .dcgmTimeout }} \
    {{- if .declaredFile }}
    -declared-file "{{ .declaredFile }}" \
    {{- end }}
    -declared-source "{{ .declaredSource }}" \
    -output "{{ .snapshotPath }}"; then
    echo "dcgm telemetry collect failed; retrying on the next interval" >&2
  fi
{{- else }}
  if nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id \
    --format=csv,noheader,nounits > /tmp/gpu.csv 2>/tmp/nvidia-smi.err; then
    if ! gpu-reconcile-scheduler telemetry collect \
      -input /tmp/gpu.csv \
      -output "{{ .snapshotPath }}" \
      -node "$NODE_NAME" \
      -form "{{ .form }}" \
      -slice-count {{ .sliceCount }} \
      {{- if .declaredFile }}
      -declared-file "{{ .declaredFile }}" \
      {{- end }}
      -declared-source "{{ .declaredSource }}"; then
      echo "telemetry collect failed; retrying on the next interval" >&2
    fi
  else
    cat /tmp/nvidia-smi.err >&2 || true
    echo "nvidia-smi failed; retrying on the next interval" >&2
  fi
{{- end }}
  sleep {{ .intervalSeconds }}
done
{{ end -}}
