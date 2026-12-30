package contract

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

type expectedActiveLoopScenario struct {
	Name          string `json:"name"`
	MinimumChecks int    `json:"minimum_checks"`
}

type expectedActiveLoopDocument struct {
	Schema    string                       `json:"schema"`
	Scenarios []expectedActiveLoopScenario `json:"scenarios"`
}

func readExpectedActiveLoopScenarios(t *testing.T) expectedActiveLoopDocument {
	t.Helper()
	content := readFixtureFile(t, "test/e2e/active-loop/expected-scenarios.json")
	var document expectedActiveLoopDocument
	if err := json.Unmarshal([]byte(content), &document); err != nil {
		t.Fatalf("decode expected-scenarios.json: %v", err)
	}
	return document
}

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

// TestActiveLoopWorkflowPinsActionsAndCapturesEvidence guards the scheduled
// active-loop workflow: matching path filters, image builds through the single
// image script, packaged Helm chart e2e, pinned actions, transcript and
// failure diagnostics, and an always-uploaded retained artifact.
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
		`"deploy/helm/gpu-reconcile-scheduler/**"`,
		`"deploy/images/Dockerfile.extender"`,
		`"deploy/images/Dockerfile.lease-controller"`,
		`"deploy/images/Dockerfile.lease-gate-controller"`,
		`"deploy/images/Dockerfile.collector"`,
		`"hack/build-images.sh"`,
		`"test/e2e/active-loop/**"`,
		`".github/workflows/active-loop-e2e.yml"`,
		"SKIP_CLUSTER_CREATE: \"1\"",
		"SKIP_IMAGE_BUILD: \"1\"",
		"SCENARIO_MANIFEST: artifacts/e2e/active-loop/scenario-manifest.json",
		"bash hack/build-images.sh",
		"bash test/e2e/active-loop/run.sh",
		"python3 test/e2e/active-loop/verify_manifest.py",
		"test/e2e/active-loop/expected-scenarios.json",
		"test/e2e/active-loop/values/active-loop.yaml",
		"test/e2e/active-loop/manifests/telemetry-feed.yaml",
		"test/e2e/active-loop/manifests/scheduler.yaml",
		"test/e2e/active-loop/manifests/scheduler-rbac.yaml",
		"2>&1 | tee",
		"transcript.log",
		"if: failure()",
		"failure-logs.txt",
		"if: always()",
		"scenario-manifest.json",
		"metadata.txt",
		"openssl",
		"retention-days: 30",
		"kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0",
		"version: v0.33.0",
		"azure/setup-helm@2f5e7bc67f1f9972ab16657bb795f36d8f04de0e",
		"azure/setup-kubectl@bda439f5f36b99b262ebdcd3613869bddb064c8e",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("active-loop-e2e.yml is missing %q", want)
		}
	}
	for _, removed := range []string{
		"manifests/admission.yaml",
		"manifests/extender.yaml",
		"manifests/lease-gate-controller.yaml",
		"manifests/observer.yaml",
		"manifests/webhook.yaml",
	} {
		if strings.Contains(workflow, removed) {
			t.Errorf("active-loop-e2e.yml still references removed hand-written manifest %q", removed)
		}
	}
	for _, pattern := range []string{
		`uses: actions/checkout@[0-9a-f]{40}(?:\s|$)`,
		`uses: helm/kind-action@[0-9a-f]{40}(?:\s|$)`,
		`uses: actions/upload-artifact@[0-9a-f]{40}(?:\s|$)`,
		`uses: azure/setup-helm@[0-9a-f]{40}(?:\s|$)`,
		`uses: azure/setup-kubectl@[0-9a-f]{40}(?:\s|$)`,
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

// TestActiveLoopScriptUsesPackagedChartAndStrictScenarios pins the Helm
// activeLoop deployment path, the named credentials and webhook wiring, the
// ADR 0029 scenarios, the synthetic boundary, and the strict scenario set.
func TestActiveLoopScriptUsesPackagedChartAndStrictScenarios(t *testing.T) {
	script := readFixtureFile(t, "test/e2e/active-loop/run.sh")
	for _, want := range []string{
		"CLUSTER_NAME",
		"NAMESPACE",
		"RELEASE_NAME",
		"CHART_DIR",
		"VALUES_TEMPLATE",
		"EXPECTED_SCENARIOS",
		"SKIP_CLUSTER_CREATE",
		"SKIP_IMAGE_BUILD",
		"KEEP_CLUSTER",
		"KEEP_RESOURCES",
		"KUBECONFIG",
		"CARD_ID",
		"COLLECTOR_IMAGE",
		"TELEMETRY_HOST_PATH",
		"JOURNAL_HOST_PATH",
		"helm upgrade --install",
		"active-loop-values.yaml",
		"deploy/images/Dockerfile.collector",
		"active-loop-admission-callers",
		"active-loop-owner",
		"active-loop-observer",
		"active-loop-reader",
		"active-loop-webhook-tls",
		"mutatingwebhookconfigurations",
		"MutatingWebhookConfiguration",
		"gpu-reconcile.io/active-loop",
		"gpu-reconcile/webhook-inject",
		"-require-lease",
		"-max-live-leases-per-card",
		"-unscheduled-timeout",
		"schedulerName",
		"release-snapshot.json",
		"declared_source",
		"static-capacity",
		"hostPath",
		"persistentVolumeClaim",
		"expected-scenarios.json",
		"verify_manifest.py",
		"scenario_set_complete",
		"minimum_checks",
		"scenarios_pending_dependency",
		"run_attempt",
		"images_valid",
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
	for _, removed := range []string{
		"manifests/admission.yaml",
		"manifests/extender.yaml",
		"manifests/lease-gate-controller.yaml",
		"manifests/observer.yaml",
		"manifests/webhook.yaml",
	} {
		if strings.Contains(script, removed) {
			t.Errorf("run.sh still references removed hand-written manifest %q", removed)
		}
	}

	expected := readExpectedActiveLoopScenarios(t)
	if expected.Schema != "active-loop-e2e-expected-scenarios/v1" {
		t.Errorf("expected-scenarios.json schema = %q", expected.Schema)
	}
	required := []string{
		"packaged_chart_install",
		"closed_loop_bind",
		"strict_lease_rejection",
		"evidence_rejections",
		"terminal_evidence_gate",
		"capacity_reuse",
		"idempotent_duplicate_retry",
		"webhook_gate_injection",
		"restart_while_pods_exist",
		"admission_outage_fail_closed",
		"succeeded_pod_complete",
		"observer_hydration_after_pod_gone",
		"admission_restart_state",
		"persistent_journal",
		"collector_fixture_telemetry",
		"unsatisfiable_unscheduled_timeout",
		"observer_direct_pod_gone",
	}
	seen := make(map[string]bool, len(expected.Scenarios))
	for _, scenario := range expected.Scenarios {
		if scenario.Name == "" {
			t.Error("expected-scenarios.json contains an empty scenario name")
			continue
		}
		if seen[scenario.Name] {
			t.Errorf("expected-scenarios.json lists %q more than once", scenario.Name)
		}
		seen[scenario.Name] = true
		if scenario.MinimumChecks < 2 {
			t.Errorf("scenario %q minimum_checks = %d, want at least 2", scenario.Name, scenario.MinimumChecks)
		}
		if !strings.Contains(script, `begin_scenario "`+scenario.Name+`"`) {
			t.Errorf("run.sh does not begin scenario %q", scenario.Name)
		}
	}
	for _, name := range required {
		if !seen[name] {
			t.Errorf("expected-scenarios.json is missing required scenario %q", name)
		}
	}
}

// TestActiveLoopValuesContract pins the activeLoop chart values contract:
// external named secrets, persistent journal hostPath/PVC, webhook TLS and
// namespace selection, strict extender and gate-controller flags, shared
// telemetry volume, and no shared-token admission or plaintext keys.
func TestActiveLoopValuesContract(t *testing.T) {
	values := readFixtureFile(t, "test/e2e/active-loop/values/active-loop.yaml")
	script := readFixtureFile(t, "test/e2e/active-loop/run.sh")
	for _, want := range []string{
		"activeLoop:",
		"enabled: true",
		"NAMESPACE_PLACEHOLDER",
		"NODE_NAME_PLACEHOLDER",
		"CARD_ID_PLACEHOLDER",
		"EXTENDER_IMAGE_PLACEHOLDER",
		"LEASE_CONTROLLER_IMAGE_PLACEHOLDER",
		"LEASE_GATE_CONTROLLER_IMAGE_PLACEHOLDER",
		"COLLECTOR_IMAGE_PLACEHOLDER",
		"WEBHOOK_CA_BUNDLE_PLACEHOLDER",
		"TELEMETRY_HOST_PATH_PLACEHOLDER",
		"JOURNAL_HOST_PATH_PLACEHOLDER",
		"active-loop-admission-callers",
		"active-loop-owner",
		"active-loop-observer",
		"active-loop-reader",
		"active-loop-webhook-tls",
		"maxLiveLeasesPerCard: 1",
		"unscheduledTimeout: 30s",
		"requireLease: true",
		"requireTelemetry: true",
		"schedulerName: gpu-reconcile-scheduler",
		"journalPath: /var/lib/gpu-reconcile/leases.json",
		"mountPath: /var/lib/gpu-reconcile",
		"hostPath: TELEMETRY_HOST_PATH_PLACEHOLDER",
		"hostPath: JOURNAL_HOST_PATH_PLACEHOLDER",
		"snapshotPath: /var/lib/gpu-reconcile/telemetry/snapshot.json",
		"snapshotPath: /var/lib/gpu-reconcile/telemetry/release-snapshot.json",
		"declaredSource: static-capacity",
		"namespaceSelector:",
		"gpu-reconcile.io/active-loop: \"true\"",
		"objectSelector:",
		"gpu-reconcile/webhook-inject: \"true\"",
		"failurePolicy: Fail",
		"sideEffects: None",
		"baselineUsedMiB: 0",
		"baselineUsedSlices: 0",
	} {
		if !strings.Contains(values, want) {
			t.Errorf("active-loop values are missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"auth.existingSecret",
		"allowUnauthenticated",
		"ADMISSION_AUTH_TOKEN",
		"-----BEGIN",
		"PRIVATE KEY",
	} {
		if strings.Contains(values, forbidden) {
			t.Errorf("active-loop values must not contain %q", forbidden)
		}
	}
	placeholderRe := regexp.MustCompile(`[A-Z0-9_]+_PLACEHOLDER`)
	placeholders := make(map[string]bool)
	for _, match := range placeholderRe.FindAllString(values, -1) {
		placeholders[match] = true
	}
	if len(placeholders) == 0 {
		t.Error("active-loop values have no render placeholders")
	}
	for placeholder := range placeholders {
		if !strings.Contains(script, placeholder) {
			t.Errorf("run.sh does not render active-loop values placeholder %q", placeholder)
		}
	}
}

// TestActiveLoopTelemetryFeedFixtureContract guards the no-GPU telemetry
// fixture feed: collector image, fixture CSV with UUID/PCI identity, explicit
// declared provenance and static-capacity source, atomic shared-volume writes,
// and non-root read-only container security.
func TestActiveLoopTelemetryFeedFixtureContract(t *testing.T) {
	feed := readFixtureFile(t, "test/e2e/active-loop/manifests/telemetry-feed.yaml")
	for _, want := range []string{
		"NAMESPACE_PLACEHOLDER",
		"COLLECTOR_IMAGE_PLACEHOLDER",
		"TELEMETRY_HOST_PATH_PLACEHOLDER",
		"TELEMETRY_MOUNT_PATH_PLACEHOLDER",
		"active-loop-telemetry-fixture",
		"active-loop-telemetry-feed",
		"gpu-reconcile-scheduler telemetry collect",
		"-input /fixtures/gpu.csv",
		"-declared-file /tmp/declared.json",
		"declared_source",
		"static-capacity",
		"GPU-00000000-0000-0000-0000-000000000000",
		"0000:01:00.0",
		"declared_free_mib",
		"declared_sampled_at_millis",
		"mv /shared/snapshot.json.tmp /shared/snapshot.json",
		"hostPath:",
		"type: DirectoryOrCreate",
		"runAsNonRoot: true",
		"readOnlyRootFilesystem: true",
		"allowPrivilegeEscalation: false",
	} {
		if !strings.Contains(feed, want) {
			t.Errorf("telemetry-feed.yaml is missing %q", want)
		}
	}
}

// TestActiveLoopSchedulerFixture pins the kind-only second kube-scheduler test
// fixture that remains outside the packaged chart.
func TestActiveLoopSchedulerFixture(t *testing.T) {
	scheduler := readFixtureFile(t, "test/e2e/active-loop/manifests/scheduler.yaml")
	for _, want := range []string{
		"name: active-loop-scheduler-config",
		"secretName: active-loop-scheduler-kubeconfig",
		"/etc/scheduler/config.yaml",
		"/etc/scheduler/kubeconfig",
		"SCHEDULER_IMAGE_PLACEHOLDER",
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

// TestActiveLoopManifestVerifierAndREADME guards the strict manifest verifier
// and the documented Helm installation, scenarios, required CI path, artifact
// retention, and evidence boundary.
func TestActiveLoopManifestVerifierAndREADME(t *testing.T) {
	verifier := readFixtureFile(t, "test/e2e/active-loop/verify_manifest.py")
	for _, want := range []string{
		"active-loop-e2e-scenarios/v1",
		"synthetic_functional",
		"claim_grade",
		"scenarios_failed",
		"scenarios_pending_dependency",
		"minimum_checks",
		"expected_scenarios",
		"scenario_set_complete",
		"images",
		"digest",
		"commit",
		"run_attempt",
		"workflow",
		"pending_dependencies",
		"verify_manifest: self-test passed",
	} {
		if !strings.Contains(verifier, want) {
			t.Errorf("verify_manifest.py is missing %q", want)
		}
	}

	readme := readFixtureFile(t, "test/e2e/active-loop/README.md")
	for _, want := range []string{
		"ADR 0027",
		"ADR 0028",
		"ADR 0029",
		"synthetic functional evidence",
		"not claim-grade",
		"OOM",
		"CLUSTER_NAME",
		"NAMESPACE",
		"RELEASE_NAME",
		"CHART_DIR",
		"VALUES_TEMPLATE",
		"SKIP_CLUSTER_CREATE",
		"SKIP_IMAGE_BUILD",
		"KEEP_CLUSTER",
		"KEEP_RESOURCES",
		"KUBECONFIG",
		"bash test/e2e/active-loop/run.sh",
		"helm upgrade --install",
		"activeLoop",
		"values/active-loop.yaml",
		"hack/build-images.sh",
		"kind active-loop chart",
		"ci gate",
		"expected-scenarios.json",
		"verify_manifest.py",
		"active-loop-e2e-scenarios/v1",
		"pending",
		"30 days",
		"Cleanup",
		"SCENARIO_MANIFEST",
		"scenario-manifest.json",
		"openssl",
		"webhook",
		"restart",
		"Succeeded",
		"persistent journal",
		"collector",
		"unsatisfiable",
		"admission_restart_state",
		"observer_direct_pod_gone",
		"persistent_journal",
		"collector_fixture_telemetry",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("test/e2e/active-loop/README.md is missing %q", want)
		}
	}
}

// TestActiveLoopRequiredCIJob pins the required packaged-chart job in ci.yml
// and its gate dependency, artifacts, metadata, and failure diagnostics.
func TestActiveLoopRequiredCIJob(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	job := yamlBlockAtHeading(t, workflow, "  active-loop:")
	for _, want := range []string{
		"name: kind active-loop chart",
		"bash hack/build-images.sh",
		"bash test/e2e/active-loop/run.sh",
		"python3 test/e2e/active-loop/verify_manifest.py",
		"test/e2e/active-loop/expected-scenarios.json",
		"test/e2e/active-loop/values/active-loop.yaml",
		"SKIP_CLUSTER_CREATE: \"1\"",
		"SKIP_IMAGE_BUILD: \"1\"",
		"SCENARIO_MANIFEST: artifacts/e2e/active-loop/scenario-manifest.json",
		"EXTENDER_IMAGE",
		"LEASE_CONTROLLER_IMAGE",
		"LEASE_GATE_CONTROLLER_IMAGE",
		"COLLECTOR_IMAGE",
		"metadata.txt",
		"transcript.log",
		"2>&1 | tee",
		"if: failure()",
		"failure-logs.txt",
		"if: always()",
		"actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9",
		"retention-days: 30",
		"azure/setup-helm@2f5e7bc67f1f9972ab16657bb795f36d8f04de0e",
		"azure/setup-kubectl@bda439f5f36b99b262ebdcd3613869bddb064c8e",
		"helm/kind-action@ea822c7bf1874f08e5a491df991c228edffc3376",
		"kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0",
		"version: v0.33.0",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("ci.yml active-loop job is missing %q", want)
		}
	}
	gate := yamlBlockAtHeading(t, workflow, "  gate:")
	needs := yamlBlockAtHeading(t, gate, "    needs:")
	for _, want := range []string{"- build", "- modules", "- guards", "- dco", "- active-loop"} {
		if !strings.Contains(needs, want) {
			t.Errorf("ci gate needs list is missing %q", want)
		}
	}
	for _, want := range []string{
		"ACTIVE_LOOP: ${{ needs['active-loop'].result }}",
		`"kind active-loop chart:$ACTIVE_LOOP"`,
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("ci gate is missing active-loop result wiring %q", want)
		}
	}
}

// TestActiveLoopWorkflowScheduleAndPathFilters pins the weekly schedule,
// manual dispatch, matching push/pull-request path sets, and always-uploaded
// artifacts of the scheduled active-loop kind workflow.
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
		"deploy/helm/gpu-reconcile-scheduler/**",
		"deploy/images/Dockerfile.extender",
		"deploy/images/Dockerfile.lease-controller",
		"deploy/images/Dockerfile.lease-gate-controller",
		"deploy/images/Dockerfile.collector",
		"hack/build-images.sh",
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
		"retention-days: 30",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("active-loop-e2e.yml artifact contract is missing %q", want)
		}
	}
}
