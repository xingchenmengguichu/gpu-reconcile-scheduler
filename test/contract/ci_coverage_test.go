package contract

import (
	"regexp"
	"strings"
	"testing"
)

const (
	ciWorkflowFixture = ".github/workflows/ci.yml"
	makefileFixture   = "Makefile"
	activePackageList = "hack/active-packages.txt"
)

func leadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// yamlBlockAtHeading returns the YAML block that starts at the exact heading
// line and stops before the next non-blank line at the same or lower indent.
func yamlBlockAtHeading(t *testing.T, source, heading string) string {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	start := -1
	for index, line := range lines {
		if line == heading {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("heading %q not found", heading)
	}
	indent := leadingSpaces(lines[start])
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == "" {
			continue
		}
		if leadingSpaces(lines[index]) <= indent {
			end = index
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

// yamlSteps splits a job block into step blocks that begin with six-space
// dash-name lines. Workflow scripts are indented deeper than that prefix.
func yamlSteps(jobBlock string) []string {
	var steps []string
	var current []string
	flush := func() {
		if len(current) > 0 {
			steps = append(steps, strings.Join(current, "\n"))
			current = nil
		}
	}
	for _, line := range strings.Split(jobBlock, "\n") {
		if strings.HasPrefix(line, "      - name:") {
			flush()
		}
		if len(current) > 0 || strings.HasPrefix(line, "      - name:") {
			current = append(current, line)
		}
	}
	flush()
	return steps
}

func yamlStepContaining(t *testing.T, jobBlock, needle string) string {
	t.Helper()
	for _, step := range yamlSteps(jobBlock) {
		if strings.Contains(step, needle) {
			return step
		}
	}
	t.Fatalf("no workflow step contains %q", needle)
	return ""
}

func makeTargetBlock(t *testing.T, makefile, target string) string {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(makefile, "\r\n", "\n"), "\n")
	prefix := target + ":"
	start := -1
	for index, line := range lines {
		if strings.HasPrefix(line, prefix) {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("make target %q not found", target)
	}
	end := start + 1
	for end < len(lines) && (strings.HasPrefix(lines[end], "\t") || strings.TrimSpace(lines[end]) == "") {
		end++
	}
	return strings.Join(lines[start:end], "\n")
}

func TestBuildJobRunsRequiredActiveAndSingleNodeChecks(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	build := yamlBlockAtHeading(t, workflow, "  build:")
	for _, want := range []string{
		"bash hack/verify-active.sh",
		"bash hack/verify-fuzz.sh",
		"experiments/single-node/test_single_node.py",
		"bash experiments/single-node/env/test_preflight.sh",
		"bash experiments/single-node/env/test_run_native_linux.sh",
		"bash experiments/single-node/env/test_run_wsl_platform_limited.sh",
		"bash hack/verify-active-evidence.sh",
		"go test ./test/observability ./test/dashboards",
		"bash hack/verify-observability.sh",
	} {
		if !strings.Contains(build, want) {
			t.Errorf("build job is missing %q", want)
		}
	}

	lintStep := yamlStepContaining(t, build, "golangci-lint-action@")
	pinnedAction := regexp.MustCompile(`uses: golangci/golangci-lint-action@[0-9a-f]{40}(?:\s|$)`)
	if !pinnedAction.MatchString(lintStep) {
		t.Error("root golangci-lint step does not use a pinned golangci-lint-action commit")
	}
	for _, want := range []string{
		"version: v2.16.0",
		"args: --timeout=5m",
	} {
		if !strings.Contains(lintStep, want) {
			t.Errorf("root golangci-lint step is missing %q", want)
		}
	}
	if strings.Contains(lintStep, "working-directory:") {
		t.Error("root golangci-lint step sets working-directory")
	}
}

func TestGuardsJobShellSyntaxCoversTrackedScripts(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	shellStep := yamlStepContaining(t, guards, "bash -n")
	for _, want := range []string{"git ls-files", "*.sh", "bash -n"} {
		if !strings.Contains(shellStep, want) {
			t.Errorf("shell syntax step is missing %q", want)
		}
	}
	if strings.Contains(shellStep, "find hack test") {
		t.Error("shell syntax step still restricts the scan to hack and test")
	}
}

func TestModulesJobRunsRequiredProvenanceAndModuleChecks(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	modules := yamlBlockAtHeading(t, workflow, "  modules:")
	for _, want := range []string{
		"go test -race ./test/provenance",
		"working-directory: plugins/kube-scheduler",
		"go test -race ./...",
		"go test -tags k8s -race ./...",
		"working-directory: plugins/dra-driver",
		"working-directory: backends/etcd",
		"name: golangci-lint (kube-scheduler plugin)",
		"--build-tags=k8s --config=../../.golangci.yml",
		"name: golangci-lint (dra-driver)",
		"name: golangci-lint (etcd backend)",
	} {
		if !strings.Contains(modules, want) {
			t.Errorf("modules job is missing %q", want)
		}
	}
	if strings.Contains(modules, "if:") {
		t.Error("modules job must run on every event without a job-level condition")
	}
	for _, module := range []string{"plugins/kube-scheduler", "plugins/dra-driver", "backends/etcd"} {
		if !strings.Contains(modules, module) {
			t.Errorf("modules job does not set up module %s", module)
		}
	}
	if got := strings.Count(modules, "golangci-lint-action@7ea8a6a1a5d2fe712d3dd4b2c555144a110eb5b6"); got < 3 {
		t.Errorf("modules job has %d pinned golangci-lint action steps, want at least 3", got)
	}
	if count := strings.Count(modules, "working-directory:"); count < 3 {
		t.Errorf("modules job has %d golangci-lint working-directory settings, want at least 3", count)
	}
}

func TestGuardsJobRunsRequiredActionPinAndDocsChecks(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	for _, want := range []string{
		"bash hack/verify-naming.sh",
		"bash hack/verify-sensitive.sh",
		"bash hack/verify-active-docs.sh",
		"bash hack/verify-action-pins.sh --self-test",
		"bash hack/verify-action-pins.sh",
		"bash hack/verify-chart-version.sh",
		"bash hack/verify-image-pins.sh",
		"bash hack/verify-workflow-pip-pins.sh",
		"actions/setup-python@6d4fd22b20465ccc0f7354476588e8df7c9ca0e0",
		"python -m pip install --require-hashes -r requirements/ci-requirements.txt",
		"bash hack/build-docs.sh --strict",
	} {
		if !strings.Contains(guards, want) {
			t.Errorf("guards job is missing required step snippet %q", want)
		}
	}
	if strings.Contains(guards, "continue-on-error") {
		t.Error("guards job must not allow required checks to pass on error")
	}
}

func TestGateJobRequiresBuildModulesGuardsAndDCO(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	gate := yamlBlockAtHeading(t, workflow, "  gate:")
	needs := yamlBlockAtHeading(t, gate, "    needs:")
	for _, want := range []string{"- build", "- modules", "- guards", "- images", "- dco"} {
		if !strings.Contains(needs, want) {
			t.Errorf("gate needs list is missing %q", want)
		}
	}
	for _, want := range []string{
		"if: always()",
		"BUILD: ${{ needs.build.result }}",
		"MODULES: ${{ needs.modules.result }}",
		"GUARDS: ${{ needs.guards.result }}",
		"IMAGES: ${{ needs.images.result }}",
		"DCO: ${{ needs.dco.result }}",
		`"build and test:$BUILD"`,
		`"modules and provenance:$MODULES"`,
		`"repository guards:$GUARDS"`,
		`"image matrix build and smoke:$IMAGES"`,
		`"dco sign-off:$DCO"`,
		"skipped)",
		`"$name" == "dco sign-off" && "$EVENT_NAME" != "pull_request"`,
		"was skipped unexpectedly on $EVENT_NAME",
		"status=1",
		`exit "$status"`,
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("gate job is missing %q", want)
		}
	}
}

func TestOptionalWorkflowsKeepPathFiltersAndAddWeeklySchedule(t *testing.T) {
	for _, path := range []string{
		".github/workflows/e2e.yml",
		".github/workflows/dra-e2e.yml",
		".github/workflows/observability-live.yml",
	} {
		workflow := readFixtureFile(t, path)
		for _, want := range []string{
			"schedule:",
			"cron:",
			"workflow_dispatch:",
			"paths:",
		} {
			if !strings.Contains(workflow, want) {
				t.Errorf("%s is missing %q", path, want)
			}
		}
		if !strings.Contains(workflow, "pull_request:") || !strings.Contains(workflow, "push:") {
			t.Errorf("%s must keep both push and pull_request path filters", path)
		}
	}
}

func TestMakefileCoversActiveAndSingleNodeChecks(t *testing.T) {
	makefile := readFixtureFile(t, makefileFixture)
	verifyActive := makeTargetBlock(t, makefile, "verify-active")
	for _, want := range []string{
		"bash hack/verify-active.sh",
		"experiments/single-node/test_single_node.py",
		"bash experiments/single-node/env/test_preflight.sh",
		"bash experiments/single-node/env/test_run_native_linux.sh",
		"bash experiments/single-node/env/test_run_wsl_platform_limited.sh",
		"$(GO) test ./test/observability ./test/dashboards",
		"bash hack/verify-active-evidence.sh",
	} {
		if !strings.Contains(verifyActive, want) {
			t.Errorf("verify-active target is missing %q", want)
		}
	}

	singleNode := makeTargetBlock(t, makefile, "test-single-node")
	for _, want := range []string{
		"experiments/single-node/test_single_node.py",
		"experiments/single-node/test_render_results.py",
		"bash experiments/single-node/env/test_preflight.sh",
		"bash experiments/single-node/env/test_run_native_linux.sh",
		"bash experiments/single-node/env/test_run_wsl_platform_limited.sh",
	} {
		if !strings.Contains(singleNode, want) {
			t.Errorf("test-single-node target is missing %q", want)
		}
	}

	shellCheck := makeTargetBlock(t, makefile, "shell-check")
	for _, want := range []string{"git ls-files", "*.sh", "bash -n"} {
		if !strings.Contains(shellCheck, want) {
			t.Errorf("shell-check target is missing %q", want)
		}
	}
	if strings.Contains(shellCheck, "find hack test") {
		t.Error("shell-check target still restricts the scan to hack and test")
	}
}

func TestActivePackageListIncludesTimerBaseline(t *testing.T) {
	list := readFixtureFile(t, activePackageList)
	found := false
	commentMentionsBaseline := false
	for _, line := range strings.Split(list, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "./experiments/single-node/timer-baseline" {
			found = true
		}
		if strings.HasPrefix(trimmed, "#") &&
			strings.Contains(trimmed, "single-node") &&
			strings.Contains(trimmed, "timer-baseline") {
			commentMentionsBaseline = true
		}
	}
	if !found {
		t.Error("hack/active-packages.txt does not list ./experiments/single-node/timer-baseline")
	}
	if !commentMentionsBaseline {
		t.Error("hack/active-packages.txt comment does not identify the single-node timer-baseline tool")
	}
}

func TestDependabotIgnoresKubernetesMinorUpdates(t *testing.T) {
	config := strings.ReplaceAll(readFixtureFile(t, ".github/dependabot.yml"), "\r\n", "\n")
	for _, directory := range []string{
		"/plugins/kube-scheduler",
		"/plugins/dra-driver",
		"/test/integration/etcd-adapter",
	} {
		marker := "    directory: " + directory
		start := strings.Index(config, marker)
		if start < 0 {
			t.Errorf("dependabot.yml is missing directory %s", directory)
			continue
		}
		block := config[start:]
		if next := strings.Index(block[len(marker):], "\n  - package-ecosystem:"); next >= 0 {
			block = block[:len(marker)+next]
		}
		for _, want := range []string{
			`dependency-name: "k8s.io/*"`,
			"version-update:semver-major",
			"version-update:semver-minor",
		} {
			if !strings.Contains(block, want) {
				t.Errorf("dependabot.yml %s entry is missing %s", directory, want)
			}
		}
	}
	if count := strings.Count(config, `dependency-name: "k8s.io/*"`); count < 3 {
		t.Errorf("dependabot.yml has %d k8s.io ignore rule(s), want at least 3", count)
	}
}
