package contract

import (
	"regexp"
	"strings"
	"testing"
)

// TestActiveLoopDockerfilePinsBaseImages guards the gate-controller image build:
// both base stages stay digest-pinned and the build uses the nested module.
func TestActiveLoopDockerfilePinsBaseImages(t *testing.T) {
	dockerfile := readFixtureFile(t, "deploy/images/Dockerfile.lease-gate-controller")
	for _, want := range []string{
		"FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build",
		"FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab",
		"COPY plugins/kube-scheduler/go.mod plugins/kube-scheduler/go.sum ./plugins/kube-scheduler/",
		"./cmd/lease-gate-controller",
		`ENTRYPOINT ["/usr/local/bin/lease-gate-controller"]`,
	} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("Dockerfile.lease-gate-controller is missing %q", want)
		}
	}
	for _, line := range strings.Split(dockerfile, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(trimmed), "FROM ") && !strings.Contains(trimmed, "@sha256:") {
			t.Errorf("Dockerfile.lease-gate-controller has an unpinned FROM line: %q", trimmed)
		}
	}
}

// TestActiveLoopWorkflowPinsActionsAndCapturesEvidence guards the optional
// active-loop workflow: matching path filters, pinned actions, a transcript on
// run, diagnostics on failure, and an always-uploaded artifact.
func TestActiveLoopWorkflowPinsActionsAndCapturesEvidence(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/active-loop-e2e.yml")
	for _, want := range []string{
		"pull_request:",
		"workflow_dispatch:",
		`"plugins/kube-scheduler/cmd/lease-gate-controller/**"`,
		`"plugins/kube-scheduler/cmd/lease-controller/**"`,
		`"pkg/leaseagent/**"`,
		`"pkg/extender/**"`,
		`"pkg/admission/**"`,
		`"deploy/images/Dockerfile.extender"`,
		`"deploy/images/Dockerfile.lease-controller"`,
		`"deploy/images/Dockerfile.lease-gate-controller"`,
		`"test/e2e/active-loop/**"`,
		`".github/workflows/active-loop-e2e.yml"`,
		"SKIP_CLUSTER_CREATE: \"1\"",
		"SCENARIO_MANIFEST: artifacts/e2e/active-loop/scenario-manifest.json",
		"bash test/e2e/active-loop/run.sh",
		"2>&1 | tee",
		"transcript.log",
		"if: failure()",
		"failure-logs.txt",
		"if: always()",
		"scenario-manifest.json",
		"test/e2e/active-loop/manifests/webhook.yaml",
		"openssl",
		"retention-days: 14",
		"kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0",
		"version: v0.33.0",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("active-loop-e2e.yml is missing %q", want)
		}
	}
	for _, pattern := range []string{
		`uses: actions/checkout@[0-9a-f]{40}(?:\s|$)`,
		`uses: helm/kind-action@[0-9a-f]{40}(?:\s|$)`,
		`uses: actions/upload-artifact@[0-9a-f]{40}(?:\s|$)`,
	} {
		re := regexp.MustCompile(pattern)
		if !re.MatchString(workflow) {
			t.Errorf("active-loop-e2e.yml has no reference matching %s", pattern)
		}
	}
	usesRe := regexp.MustCompile(`(?m)^[ \t]*-?[ \t]*uses:[ \t]*(\S+)`)
	for _, match := range usesRe.FindAllStringSubmatch(workflow, -1) {
		reference := match[1]
		if strings.HasPrefix(reference, "./") {
			continue
		}
		action, sha, found := strings.Cut(reference, "@")
		if !found || action == "" || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
			t.Errorf("active-loop-e2e.yml action reference is not pinned to a 40-character commit SHA: %s", reference)
		}
	}
}

// TestActiveLoopScriptAndManifestsWireContract pins the component flags and
// synthetic boundary of the active closed-loop kind smoke.
func TestActiveLoopScriptAndManifestsWireContract(t *testing.T) {
	script := readFixtureFile(t, "test/e2e/active-loop/run.sh")
	for _, want := range []string{
		"CLUSTER_NAME",
		"NAMESPACE",
		"SKIP_CLUSTER_CREATE",
		"KEEP_CLUSTER",
		"KEEP_RESOURCES",
		"KUBECONFIG",
		"port-forward",
		"evidence_observer",
		"read_only",
		"lease_missing",
		"lease_controller_evidence_blocked_total",
		"device_release_unconfirmed",
		"gpu-reconcile/lease-bound",
		"gpu-reconcile/lease-id",
		"/live-leases",
		"declared_free_mib",
		"declared_sampled_at_millis",
		"dump_debug",
		"describe pods",
		"get events",
		"webhook",
		"/mutate",
		"mutating admission webhook",
		"gpu-reconcile/webhook-inject",
		"evidence_rejections",
		"owner evidence rejected with 403",
		"partial evidence rejected with 409",
		"terminal_evidence_required",
		"invalid_terminal_evidence",
		"idempotent_duplicate_retry",
		"replay kept admission revision",
		"restart_while_pods_exist",
		"rollout restart",
		"lease_unavailable",
		"admission_outage_fail_closed",
		"gpu-outage",
		"succeeded_pod_complete",
		"observer recorded one complete action",
		"observer_hydration_after_pod_gone",
		"pending_dependency",
		"SCENARIO_MANIFEST",
		"scenario-manifest.json",
		"active-loop-e2e-scenarios/v1",
		"claim_grade",
		"synthetic functional evidence only",
		"not claim-grade",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("test/e2e/active-loop/run.sh is missing %q", want)
		}
	}

	admission := readFixtureFile(t, "test/e2e/active-loop/manifests/admission.yaml")
	for _, want := range []string{
		"serve",
		"-addr=:8080",
		"-journal=/var/lib/gpu-reconcile/leases.json",
		"-telemetry-snapshot=/etc/gpu/snapshot.json",
		"-margin-mib=0",
		"-max-age=30m",
		"-auth-config=/etc/gpu/auth/callers.json",
		"-interval=1s",
		"path: /readyz",
		"emptyDir: {}",
		"path: auth/callers.json",
		"image: ADMISSION_IMAGE_PLACEHOLDER",
	} {
		if !strings.Contains(admission, want) {
			t.Errorf("admission.yaml is missing %q", want)
		}
	}

	extender := readFixtureFile(t, "test/e2e/active-loop/manifests/extender.yaml")
	for _, want := range []string{
		"-addr=:8080",
		"-margin-mib=0",
		"-max-age=30m",
		"-telemetry-snapshot=/etc/gpu/snapshot.json",
		"-lease-admission-url=http://admission:8080",
		"-lease-token-env=ADMISSION_LEASE_TOKEN",
		"-require-lease",
		"key: reader-token",
		"path: /healthz",
		"name: gpu-reconcile-scheduler",
		"image: EXTENDER_IMAGE_PLACEHOLDER",
	} {
		if !strings.Contains(extender, want) {
			t.Errorf("extender.yaml is missing %q", want)
		}
	}

	gate := readFixtureFile(t, "test/e2e/active-loop/manifests/lease-gate-controller.yaml")
	for _, want := range []string{
		"-admission-url=http://admission:8080",
		"-admission-token-env=ADMISSION_TOKEN",
		"-node=NODE_NAME_PLACEHOLDER",
		"-card=gpu-0",
		"-namespace=NAMESPACE_PLACEHOLDER",
		"-retry-base=250ms",
		"-retry-max=2s",
		"-webhook-listen=:9443",
		"-webhook-cert=/etc/webhook-tls/tls.crt",
		"-webhook-key=/etc/webhook-tls/tls.key",
		"secretName: lease-gate-controller-webhook-tls",
		"name: lease-gate-controller",
		"port: 9443",
		"key: owner-token",
		`verbs: ["get", "list", "watch", "patch"]`,
		`resources: ["nodes"]`,
		`verbs: ["get", "list", "watch"]`,
		"image: LEASE_GATE_CONTROLLER_IMAGE_PLACEHOLDER",
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("lease-gate-controller.yaml is missing %q", want)
		}
	}
	if strings.Contains(gate, "readinessProbe") || strings.Contains(gate, "livenessProbe") {
		t.Error("lease-gate-controller.yaml configures a probe although controller mode has no HTTP health endpoint")
	}

	webhook := readFixtureFile(t, "test/e2e/active-loop/manifests/webhook.yaml")
	for _, want := range []string{
		"kind: MutatingWebhookConfiguration",
		"caBundle: CA_BUNDLE_PLACEHOLDER",
		"namespace: NAMESPACE_PLACEHOLDER",
		"path: /mutate",
		"port: 9443",
		"failurePolicy: Fail",
		"sideEffects: None",
		"gpu-reconcile/webhook-inject",
		`admissionReviewVersions: ["v1"]`,
	} {
		if !strings.Contains(webhook, want) {
			t.Errorf("webhook.yaml is missing %q", want)
		}
	}

	observer := readFixtureFile(t, "test/e2e/active-loop/manifests/observer.yaml")
	for _, want := range []string{
		"-role=observer",
		"-admission-url=http://admission:8080",
		"-admission-token-env=ADMISSION_OBSERVER_TOKEN",
		"-namespace=NAMESPACE_PLACEHOLDER",
		"-require-terminal-evidence",
		"-device-release-snapshot=/etc/gpu/release-snapshot.json",
		"-device-release-max-age=30m",
		"-device-release-baseline-used-mib=0",
		"-device-release-baseline-used-slices=0",
		"key: observer-token",
		"path: /healthz",
		"name: observer-release-snapshot",
		"image: LEASE_CONTROLLER_IMAGE_PLACEHOLDER",
	} {
		if !strings.Contains(observer, want) {
			t.Errorf("observer.yaml is missing %q", want)
		}
	}
	if regexp.MustCompile(`(?m)^\s*subPath:`).MatchString(observer) {
		t.Error("observer.yaml must mount the release snapshot without subPath so kubelet can refresh it")
	}

	scheduler := readFixtureFile(t, "test/e2e/active-loop/manifests/scheduler.yaml")
	for _, want := range []string{
		"name: active-loop-scheduler-config",
		"secretName: active-loop-scheduler-kubeconfig",
		"/etc/scheduler/config.yaml",
		"/etc/scheduler/kubeconfig",
	} {
		if !strings.Contains(scheduler, want) {
			t.Errorf("scheduler.yaml is missing %q", want)
		}
	}
	schedulerConfig := readFixtureFile(t, "test/e2e/kind/scheduler-config.yaml")
	for _, want := range []string{
		"schedulerName: gpu-reconcile-scheduler",
		"gpu-reconcile-scheduler.NAMESPACE.svc.cluster.local:8080/extender",
		"name: nvidia.com/gpu",
		"ignoredByScheduler: true",
	} {
		if !strings.Contains(schedulerConfig, want) {
			t.Errorf("scheduler-config.yaml is missing %q", want)
		}
	}
}

// TestActiveLoopREADMEStatesBoundaryAndEnvironment guards the README's scope,
// required environment variables, cleanup, and evidence boundary.
func TestActiveLoopREADMEStatesBoundaryAndEnvironment(t *testing.T) {
	readme := readFixtureFile(t, "test/e2e/active-loop/README.md")
	for _, want := range []string{
		"ADR 0027",
		"synthetic functional evidence",
		"not claim-grade",
		"OOM",
		"CLUSTER_NAME",
		"NAMESPACE",
		"SKIP_CLUSTER_CREATE",
		"KEEP_CLUSTER",
		"KEEP_RESOURCES",
		"KUBECONFIG",
		"bash test/e2e/active-loop/run.sh",
		"Cleanup",
		"SCENARIO_MANIFEST",
		"scenario-manifest.json",
		"active-loop-e2e-scenarios/v1",
		"pending_dependency",
		"openssl",
		"webhook",
		"restart",
		"Succeeded",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("test/e2e/active-loop/README.md is missing %q", want)
		}
	}
}

// TestActiveLoopWorkflowScheduleAndPathFilters pins the weekly schedule,
// manual dispatch, matching push/pull-request path sets, and always-uploaded
// artifacts of the optional active-loop kind workflow.
func TestActiveLoopWorkflowScheduleAndPathFilters(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/active-loop-e2e.yml")
	schedule := yamlBlockAtHeading(t, workflow, "  schedule:")
	for _, want := range []string{"cron:", "schedule:"} {
		if !strings.Contains(workflow, want) {
			t.Errorf("active-loop-e2e.yml is missing %q", want)
		}
	}
	if !strings.Contains(schedule, "cron:") {
		t.Error("active-loop-e2e.yml schedule block is missing cron")
	}
	if !strings.Contains(workflow, "\n  workflow_dispatch:\n") {
		t.Error("active-loop-e2e.yml is missing workflow_dispatch")
	}
	push := yamlBlockAtHeading(t, workflow, "  push:")
	pullRequest := yamlBlockAtHeading(t, workflow, "  pull_request:")
	if !strings.Contains(push, "branches: [main]") {
		t.Error("active-loop-e2e.yml push trigger does not restrict to main")
	}
	pathPattern := regexp.MustCompile(`(?m)^\s*- "([^"]+)"$`)
	pathSet := func(block string) map[string]bool {
		paths := make(map[string]bool)
		for _, match := range pathPattern.FindAllStringSubmatch(block, -1) {
			paths[match[1]] = true
		}
		return paths
	}
	pushPaths := pathSet(push)
	pullRequestPaths := pathSet(pullRequest)
	requiredPaths := []string{
		"plugins/kube-scheduler/cmd/lease-gate-controller/**",
		"plugins/kube-scheduler/cmd/lease-controller/**",
		"pkg/leaseagent/**",
		"pkg/extender/**",
		"pkg/admission/**",
		"pkg/lease/**",
		"pkg/model/**",
		"pkg/reconcile/**",
		"pkg/feasibility/**",
		"pkg/telemetry/**",
		"pkg/cardownership/**",
		"api/**",
		"internal/**",
		"cmd/gpu-reconcile-scheduler/**",
		"deploy/images/Dockerfile.extender",
		"deploy/images/Dockerfile.lease-controller",
		"deploy/images/Dockerfile.lease-gate-controller",
		"test/e2e/active-loop/**",
		"test/e2e/kind/scheduler-config.yaml",
		"plugins/kube-scheduler/go.mod",
		"plugins/kube-scheduler/go.sum",
		"go.mod",
		"go.sum",
		".github/workflows/active-loop-e2e.yml",
	}
	for _, path := range requiredPaths {
		if !pushPaths[path] {
			t.Errorf("active-loop-e2e.yml push paths are missing %q", path)
		}
		if !pullRequestPaths[path] {
			t.Errorf("active-loop-e2e.yml pull_request paths are missing %q", path)
		}
	}
	for path := range pushPaths {
		if !pullRequestPaths[path] {
			t.Errorf("active-loop-e2e.yml pull_request paths are missing push path %q", path)
		}
	}
	for path := range pullRequestPaths {
		if !pushPaths[path] {
			t.Errorf("active-loop-e2e.yml push paths are missing pull_request path %q", path)
		}
	}
	for _, want := range []string{
		"if: failure()",
		"if: always()",
		"name: kind-active-loop-artifacts",
		"path: artifacts/e2e/active-loop/",
		"metadata.txt",
		"transcript.log",
		"failure-logs.txt",
		"retention-days: 14",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("active-loop-e2e.yml artifact contract is missing %q", want)
		}
	}
}
