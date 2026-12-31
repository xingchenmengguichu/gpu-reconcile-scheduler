package contract

import (
	"strings"
	"testing"
)

// TestActiveLoopChartValuesDefineProfileAndDigestImages guards the values
// contract of the active-loop profile and the digest-ready component images.
func TestActiveLoopChartValuesDefineProfileAndDigestImages(t *testing.T) {
	values := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/values.yaml")
	for _, want := range []string{
		"activeLoop:",
		"enabled: false",
		"schedulerName: gpu-reconcile-scheduler",
		"credentials:",
		"existingSecret: \"\"",
		"callersKey: callers.json",
		"ownerTokenKey: owner-token",
		"observerTokenKey: observer-token",
		"readerTokenKey: reader-token",
		"telemetry:",
		"declaredSource: static-capacity",
		"maxAge: 30s",
		"declaredMaxAgeMillis: 30000",
		"evidenceMaxAge: 30s",
		"journalPath: /var/lib/gpu-reconcile/journal/leases.json",
		"leaseGateController:",
		"metricsPort: 9094",
		"unscheduledTimeout: 5m",
		"caBundle: \"\"",
		"enforceSchedulerName: true",
		"exemptionLabel: \"\"",
		"exemptNamespaces: []",
		"deviceReleaseSource: \"\"",
		"deviceReleaseBaselines: {}",
		"keepOnUninstall: true",
		"source: nvidia-smi",
		"dcgmURL: \"\"",
		"digest: \"\"",
		"multiCard:",
		"deviceClass: gpu-reconcile",
		"driverName: dra.gpu-reconcile.io",
		"attributeDomain: gpu-reconcile.io",
		"claimPrefix: gpu-reconcile",
		"panel:",
		"port: 8080",
		"readerTokenKey: reader-token",
		"timeout: 5s",
		"components: {}",
	} {
		if !strings.Contains(values, want) {
			t.Errorf("chart values.yaml is missing %q", want)
		}
	}
	for _, component := range []string{"image:", "leaseController:", "leaseGateController:", "collector:"} {
		if !strings.Contains(values, component) {
			t.Errorf("chart values.yaml is missing component block %q", component)
		}
	}
	activeLoopValues := yamlBlockAtHeading(t, values, "activeLoop:")
	if strings.Count(activeLoopValues, "marginMiB: 512") != 2 {
		t.Error("activeLoop values must default both margins to 512")
	}
	if !strings.Contains(activeLoopValues, `hostPath: ""`) {
		t.Error("activeLoop values must default telemetry.hostPath to empty")
	}
}

// TestActiveLoopChartImageReferenceSupportsDigestPins guards the shared image
// helper that renders repository@sha256:... references and rejects malformed
// digests.
func TestActiveLoopChartImageReferenceSupportsDigestPins(t *testing.T) {
	helpers := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/templates/_helpers.tpl")
	for _, want := range []string{
		`define "gpu-reconcile-scheduler.imageReference"`,
		`contains "@" $repository`,
		`regexMatch "^[^@]+@sha256:[0-9a-f]{64}$"`,
		`regexMatch "^sha256:[0-9a-f]{64}$"`,
		`printf "%s@%s" $base $digest`,
		`define "gpu-reconcile-scheduler.activeLoop.requireWholeSecondDuration"`,
		`regexMatch "^([0-9]+(h|m|s))+$"`,
		`define "gpu-reconcile-scheduler.activeLoop.webhookExemptNamespaces"`,
		`define "gpu-reconcile-scheduler.activeLoop.webhookNamespaceSelectorValues"`,
		`define "gpu-reconcile-scheduler.activeLoop.validateWebhookNamespaceSelector"`,
		`define "gpu-reconcile-scheduler.activeLoop.webhookExemptionLabel"`,
		`define "gpu-reconcile-scheduler.activeLoop.collectorScript"`,
		`nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id`,
		`shared atomic telemetry snapshot`,
		`-dcgm-url`,
		`-declared-source`,
		`-declared-file`,
		`-output`,
		`sleep {{ .intervalSeconds }}`,
		`join "," $cleaned`,
		`must be key=value`,
		`requireBoolean`,
		`requireInteger`,
		`le $total 0.0`,
		`float64 (int64 $value)`,
		`define "gpu-reconcile-scheduler.activeLoop.observerBaselines"`,
		`deviceReleaseBaselines`,
		`toJson (dict "cards" $cards)`,
	} {
		if !strings.Contains(helpers, want) {
			t.Errorf("chart _helpers.tpl is missing %q", want)
		}
	}
}

// TestActiveLoopChartTemplatesWireAllFiveComponents guards the rendered
// active-loop resource set and its strict flags, secret references, probes,
// and single-writer boundaries.
func TestActiveLoopChartTemplatesWireAllFiveComponents(t *testing.T) {
	base := "deploy/helm/gpu-reconcile-scheduler/templates/"
	admission := readFixtureFile(t, base+"active-loop-admission.yaml")
	for _, want := range []string{
		"kind: PersistentVolumeClaim",
		"helm.sh/resource-policy: keep",
		"kind: ServiceAccount",
		"kind: Deployment",
		"kind: Service",
		"kind: PodDisruptionBudget",
		"-journal=",
		"-telemetry-snapshot=",
		"-auth-config=",
		"-max-live-leases-per-card=",
		"-require-freshness=true",
		"-require-fresh-activation=true",
		"-require-terminal-evidence=true",
		"-evidence-max-age=",
		"-declared-max-age-millis=",
		"maxUnavailable: 0",
		"type: Recreate",
		"path: /readyz",
		"path: /healthz",
		`lookup "v1" "PersistentVolumeClaim"`,
		".Release.IsInstall",
		"activeLoop.admission.persistence.existingClaim",
		"activeLoop.observer.deviceReleaseSource",
		"webhookExemptNamespaces",
		"webhookExemptionLabel",
		"validateWebhookNamespaceSelector",
		"webhook.path must be /mutate",
		"namespaceSelector",
		"rotated audit segment",
		"activeLoop.telemetry.hostPath",
		"directory writable by UID/GID 65532",
		"activeLoop.multiCard.enabled",
		"activeLoop.multiCard.deviceClass",
		"activeLoop.multiCard.driverName",
		"activeLoop.multiCard.attributeDomain",
		"activeLoop.multiCard.claimPrefix",
		"activeLoop.card must be empty when activeLoop.multiCard.enabled=true",
		"observerBaselines",
		"activeLoop.panel.port",
		"activeLoop.panel.timeout",
		"activeLoop.panel.components",
	} {
		if !strings.Contains(admission, want) {
			t.Errorf("active-loop-admission.yaml is missing %q", want)
		}
	}
	for _, forbidden := range []string{"ADMISSION_AUTH_TOKEN", "-auth-token", "kind: Secret"} {
		if strings.Contains(admission, forbidden) {
			t.Errorf("active-loop-admission.yaml must not render %q", forbidden)
		}
	}

	extender := readFixtureFile(t, base+"active-loop-extender.yaml")
	for _, want := range []string{
		"-lease-admission-url=",
		"-lease-token-env=ADMISSION_LEASE_TOKEN",
		"-require-lease",
		"-declared-max-age-millis=",
		"-max-age=",
		"-require-telemetry=true",
		"ADMISSION_LEASE_TOKEN",
		"readOnly: true",
		"maxUnavailable: 0",
		"type: Recreate",
		"path: /readyz",
		"path: /healthz",
	} {
		if !strings.Contains(extender, want) {
			t.Errorf("active-loop-extender.yaml is missing %q", want)
		}
	}

	gate := readFixtureFile(t, base+"active-loop-lease-gate-controller.yaml")
	for _, want := range []string{
		"kind: ServiceAccount",
		"kind: Role",
		"kind: RoleBinding",
		"kind: Deployment",
		"kind: Service",
		"kind: PodDisruptionBudget",
		`verbs: ["get", "list", "watch", "patch", "delete"]`,
		"-admission-token-env=ADMISSION_TOKEN",
		"-node=",
		"-card=",
		"-namespace=",
		"-webhook-scheduler-name=",
		"-webhook-enforce-scheduler=",
		"-unscheduled-timeout=",
		"-webhook-listen=",
		"-webhook-cert=",
		"-webhook-key=",
		"-webhook-exempt-namespaces=",
		"webhookExemptNamespaces",
		"webhookExemptionLabel",
		"-metrics-addr=0.0.0.0:{{ $metricsPort }}",
		"metricsPort",
		"$multiCardEnabled",
		"-multi-card",
		"-claim-driver=",
		"-claim-device-class=",
		"-claim-attribute-domain=",
		"-claim-prefix=",
		`verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]`,
		"resourceclaims",
		"prometheus.io/scrape: \"true\"",
		"prometheus.io/port: \"{{ $metricsPort }}\"",
		"prometheus.io/path: \"/metrics\"",
		"name: metrics",
		"containerPort: {{ $metricsPort }}",
		"path: /readyz",
		"port: metrics",
		"path: /healthz",
		"maxUnavailable: 0",
		"type: Recreate",
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("active-loop-lease-gate-controller.yaml is missing %q", want)
		}
	}
	if strings.Contains(gate, "tcpSocket:") {
		t.Error("active-loop-lease-gate-controller.yaml must probe the controller metrics listener instead of the webhook socket")
	}

	webhook := readFixtureFile(t, base+"active-loop-webhook.yaml")
	for _, want := range []string{
		"kind: MutatingWebhookConfiguration",
		"caBundle:",
		"namespaceSelector:",
		"kubernetes.io/metadata.name",
		"matchExpressions",
		"webhookNamespaceSelectorValues",
		"failurePolicy:",
		"sideEffects: None",
		"reinvocationPolicy: Never",
		`admissionReviewVersions: ["v1"]`,
		"operations: [\"CREATE\"]",
		"resources: [\"pods\"]",
		"scope: Namespaced",
	} {
		if !strings.Contains(webhook, want) {
			t.Errorf("active-loop-webhook.yaml is missing %q", want)
		}
	}
	if strings.Contains(webhook, "kind: Secret") {
		t.Error("active-loop-webhook.yaml must reference existing webhook TLS Secrets instead of rendering plaintext")
	}

	observer := readFixtureFile(t, base+"active-loop-observer.yaml")
	for _, want := range []string{
		"kind: ServiceAccount",
		"kind: Role",
		"kind: RoleBinding",
		"kind: Deployment",
		"kind: Service",
		"kind: PodDisruptionBudget",
		"-role=observer",
		"-admission-token-env=ADMISSION_OBSERVER_TOKEN",
		"-lease-read-url=",
		"-lease-read-token-env=ADMISSION_READ_TOKEN",
		"ADMISSION_OBSERVER_TOKEN",
		"ADMISSION_READ_TOKEN",
		"-device-release-snapshot=",
		"-device-release-source=",
		"-device-release-max-age=",
		"-evidence-max-age=",
		"-require-terminal-evidence=true",
		"-device-release-baseline-file=",
		"deviceReleaseBaselines",
		"observer-baselines",
		"baselines.json",
		"subPath: baselines.json",
		"maxUnavailable: 0",
		"type: Recreate",
		"path: /healthz",
	} {
		if !strings.Contains(observer, want) {
			t.Errorf("active-loop-observer.yaml is missing %q", want)
		}
	}

	collector := readFixtureFile(t, base+"active-loop-collector.yaml")
	for _, want := range []string{
		"kind: ConfigMap",
		"kind: DaemonSet",
		"collectorScript",
		"requireWholeSecondDuration",
		"checksum/collector-config",
		"sha256sum $collectorScript",
	} {
		if !strings.Contains(collector, want) {
			t.Errorf("active-loop-collector.yaml is missing %q", want)
		}
	}
	if strings.Contains(collector, "-push-url") {
		t.Error("active-loop-collector.yaml must write the shared snapshot volume instead of pushing to admin")
	}
}

// TestActiveLoopChartNotesWarnOnEmptyObjectSelector guards the post-install
// guidance for empty objectSelector and legacy admin port-forwarding.
func TestActiveLoopChartNotesWarnOnEmptyObjectSelector(t *testing.T) {
	notes := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/templates/NOTES.txt")
	for _, want := range []string{
		`if not (.Values.activeLoop.leaseGateController.webhook.objectSelector | default dict)`,
		"WARNING: activeLoop.leaseGateController.webhook.objectSelector is empty with",
		"failurePolicy=Fail",
		"activeLoop.leaseGateController.webhook.objectSelector to an explicit selector",
		"port-forward service/{{ $fullname }} {{ .Values.admin.port | default 9091 }}:{{ .Values.admin.port | default 9091 }}",
		"activeLoop.multiCard.enabled",
		"port-forward service/{{ $fullname }}-panel",
		"external driver",
		"synthetic kind driver",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("NOTES.txt is missing %q", want)
		}
	}
}

// TestLegacyChartRejectsActiveContractOptionCombinations guards the render-time
// rejection of legacy extender and admission options the CLI refuses.
func TestLegacyChartRejectsActiveContractOptionCombinations(t *testing.T) {
	deployment := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml")
	for _, want := range []string{
		"extender.reconcileEnabled=false is not supported on the active path",
		"extender.allowNoMaxAge=true is not accepted on the active path",
		"admission.allowNoMaxAge=true is not accepted on the active path",
		"gpu-reconcile-scheduler.requirePositiveDuration",
		`"extender.maxAge"`,
		`"admission.maxAge"`,
	} {
		if !strings.Contains(deployment, want) {
			t.Errorf("deployment.yaml is missing %q", want)
		}
	}
}

// TestLegacyChartTemplatesSkipActiveLoopProfile guards that enabling activeLoop
// replaces legacy single-component resources instead of rendering duplicates.
func TestLegacyChartTemplatesSkipActiveLoopProfile(t *testing.T) {
	base := "deploy/helm/gpu-reconcile-scheduler/templates/"
	for _, name := range []string{
		"deployment.yaml",
		"service.yaml",
		"serviceaccount.yaml",
		"admission-pvc.yaml",
		"lease-controller.yaml",
		"collector.yaml",
		"poddisruptionbudget.yaml",
		"networkpolicy.yaml",
		"reservation-controller.yaml",
		"placement-controller.yaml",
		"runtime-config-pvc.yaml",
	} {
		content := readFixtureFile(t, base+name)
		if !strings.HasPrefix(content, "{{- if not .Values.activeLoop.enabled }}") {
			t.Errorf("%s must skip rendering when activeLoop.enabled is true", name)
		}
	}
}

// TestActiveLoopChartPanelTemplate guards the optional read-only panel: root
// image with the panel subcommand, reader token env, ClusterIP Service, and
// locked-down container security.
func TestActiveLoopChartPanelTemplate(t *testing.T) {
	panel := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/templates/active-loop-panel.yaml")
	for _, want := range []string{
		`{{- if .Values.activeLoop.enabled }}`,
		`{{- if $panel.enabled }}`,
		"kind: ServiceAccount",
		"kind: Deployment",
		"kind: Service",
		"type: ClusterIP",
		`command: ["/usr/local/bin/gpu-reconcile-scheduler", "panel"]`,
		"-listen=:{{ $panelPort }}",
		"-admission-url=http://{{ $activeName }}-admission:8080",
		"-token-env=ADMISSION_TOKEN",
		"-timeout={{ $panelTimeout }}",
		"-component={{ $name }}={{ index $componentURLs $name }}",
		"name: ADMISSION_TOKEN",
		"key: {{ $readerTokenKey }}",
		"runAsNonRoot: true",
		"readOnlyRootFilesystem: true",
		"allowPrivilegeEscalation: false",
		"seccompProfile:",
		"type: RuntimeDefault",
		"components",
		"sortAlpha",
		"readerTokenKey",
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("active-loop-panel.yaml is missing %q", want)
		}
	}
	for _, forbidden := range []string{"kind: Ingress", "kind: Secret", "stringData", "ADMISSION_AUTH_TOKEN"} {
		if strings.Contains(panel, forbidden) {
			t.Errorf("active-loop-panel.yaml must not render %q", forbidden)
		}
	}
}

// TestActiveLoopChartDocumentationAndScriptsGuardBoundaries guards the secret
// key contract, webhook certificate contract, active-loop render fixtures, and
// the legacy admission-only Kustomize boundary.
func TestActiveLoopChartDocumentationAndScriptsGuardBoundaries(t *testing.T) {
	readme := readFixtureFile(t, "deploy/helm/gpu-reconcile-scheduler/README.md")
	for _, want := range []string{
		"activeLoop.enabled=true",
		"callers.json",
		"owner-token",
		"observer-token",
		"reader-token",
		"evidence_observer",
		"read_only",
		"caBundle",
		"tls.crt",
		"tls.key",
		"failurePolicy: Fail",
		"maxUnavailable: 0",
		"no leader election and no HA claim",
		"existingClaim",
		"keepOnUninstall",
		"-webhook-exempt-namespaces=",
		"deviceReleaseSource",
		"deviceReleaseSnapshot",
		"-device-release-source=",
		"leaseGateController.metricsPort",
		"prometheus.io/port",
		"/readyz",
		"dra-driver",
		"/mutate",
		"checksum/collector-config",
		"matchExpressions",
		"exemptNamespaces",
		"sleep 90",
		"512",
		"0m0s",
		"does not install kube-scheduler",
		"hostPath",
		"Multi-card DRA mode (experimental)",
		"activeLoop.multiCard.enabled",
		"deviceReleaseBaselines",
		"observer-baselines",
		"Read-only panel",
		"activeLoop.panel.enabled",
		"port-forward service/gpu-reconcile-scheduler-panel",
		"external DRA driver",
		"Real NVIDIA DRA",
		"default off",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("chart README is missing %q", want)
		}
	}

	chartScript := readFixtureFile(t, "hack/verify-chart.sh")
	for _, want := range []string{
		"activeLoop.enabled=true",
		"activeLoop.credentials.existingSecret",
		"shared-token",
		"persistent storage",
		"webhook.tls.existingSecret",
		"caBundle",
		"telemetry input",
		"digest-pinned",
		"maxLiveLeasesPerCard=1",
		"activeLoop.collector.source=dcgm",
		"activeLoop.telemetry.declaredSource=allocator",
		"activeLoop.leaseGateController.webhook.exemptNamespaces",
		"activeLoop.observer.deviceReleaseSource",
		"-webhook-exempt-namespaces=",
		"-device-release-source=",
		"leaseGateController.metricsPort",
		"-metrics-addr=0.0.0.0:9094",
		"activeLoop gate metrics",
		"prometheus.io/port",
		"gate metrics port collision",
		"activeLoop: rendered field assertions passed",
		"--dry-run=server",
		"--is-upgrade",
		"retained admission PVC",
		"existingClaim=ci-journal",
		"admission.persistence.existingClaim",
		"fake-kube-api.py",
		"non-mutate webhook path",
		"unsupported namespace selector label",
		"namespace selector for unwatched namespace",
		"namespace selector matchLabels with exemptNamespaces",
		"namespace selector matchExpressions invalid key",
		"namespace selector matchExpressions invalid operator",
		"namespace selector matchExpressions missing watched namespace",
		"namespace selector matchExpressions missing exempt namespace",
		"namespace selector matchExpressions unlisted namespace",
		"observer source mismatch on shared snapshot",
		"sub-second collector interval",
		"fractional-second collector interval",
		"script template changes",
		"checksum/collector-config",
		"fractional admission margin",
		"fractional extender margin",
		"string enforceSchedulerName",
		"string webhook timeout",
		"string admission margin",
		"rotated audit segment",
		"existingClaim-only",
		"activeLoop default telemetry failure",
		"activeLoop.telemetry.maxAge",
		"activeLoop.multiCard.enabled=true",
		"-multi-card",
		"-claim-device-class=ci-gpu",
		"-claim-driver=dra.ci.example",
		"-claim-attribute-domain=ci.example.io",
		"-claim-prefix=ci-claim",
		"-device-release-baseline-file=/etc/gpu-reconcile/baselines.json",
		"observer-baselines",
		"activeLoop.panel.enabled=true",
		"-token-env=ADMISSION_TOKEN",
		"active-loop-panel",
		"multiCard with card",
		"invalid panel port",
		"baselines unsupported field",
		"activeLoop: multi-card and panel rendered assertions passed",
	} {
		if !strings.Contains(chartScript, want) {
			t.Errorf("hack/verify-chart.sh is missing %q", want)
		}
	}

	kustomizeScript := readFixtureFile(t, "hack/verify-kustomize.sh")
	for _, want := range []string{
		"legacy admission-only",
		"activeLoop",
		"kind: MutatingWebhookConfiguration",
		"rejects shared-token authentication",
	} {
		if !strings.Contains(kustomizeScript, want) {
			t.Errorf("hack/verify-kustomize.sh is missing %q", want)
		}
	}
	kustomizeReadme := readFixtureFile(t, "deploy/kustomize/admission/README.md")
	for _, want := range []string{
		"legacy, admission-only",
		"supported active-loop installer",
		"Helm chart `activeLoop` profile",
		"rejects shared-token authentication",
		"closed-loop installation claim",
	} {
		if !strings.Contains(kustomizeReadme, want) {
			t.Errorf("deploy/kustomize/admission/README.md is missing %q", want)
		}
	}
}
