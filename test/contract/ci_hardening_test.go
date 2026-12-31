package contract

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var ownedCIWorkflows = []string{
	".github/workflows/active-loop-e2e.yml",
	".github/workflows/ci.yml",
	".github/workflows/codeql.yml",
	".github/workflows/dependency-review.yml",
	".github/workflows/dra-e2e.yml",
	".github/workflows/e2e.yml",
	".github/workflows/fuzz-nightly.yml",
	".github/workflows/labels.yml",
	".github/workflows/main-guard.yml",
	".github/workflows/nightly.yml",
	".github/workflows/observability-live.yml",
	".github/workflows/plugin.yml",
	".github/workflows/publish-images.yml",
	".github/workflows/release-dry-run.yml",
	".github/workflows/release.yml",
	".github/workflows/scorecard.yml",
}

func workflowFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repositoryRoot(t), ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatalf("list workflow files: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no workflow files found")
	}
	return paths
}

func linesContaining(source, needle string) []string {
	var found []string
	for _, line := range strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n") {
		if strings.Contains(line, needle) {
			found = append(found, line)
		}
	}
	return found
}

func TestRequiredGuardsIncludePromotedChecks(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	for _, want := range []string{
		"bash hack/verify-chart-version.sh",
		"bash hack/verify-image-pins.sh",
		"bash hack/verify-workflow-pip-pins.sh",
		"bash hack/verify-action-pins.sh --self-test",
		"bash hack/verify-action-pins.sh",
		"bash hack/verify-naming.sh",
		"bash hack/verify-sensitive.sh",
		"bash hack/verify-active-docs.sh",
		"bash hack/verify-ruleset.sh",
		"bash hack/verify-layout.sh",
		"bash hack/verify-action-pins.sh --self-test",
		"bash hack/verify-action-pins.sh",
		"python hack/verify-doc-style.py",
		"python -m pip install --require-hashes -r requirements/ci-requirements.txt",
		"bash hack/build-docs.sh --strict",
	} {
		if !strings.Contains(guards, want) {
			t.Errorf("guards job is missing %q", want)
		}
	}
	for _, forbidden := range []string{"continue-on-error", "mkdocs-material pyyaml"} {
		if strings.Contains(guards, forbidden) {
			t.Errorf("guards job must not contain %q", forbidden)
		}
	}
}

func TestRequiredGuardsRunLintAndActionPinChecks(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	for _, want := range []string{
		"timeout-minutes: 15",
		"actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5",
		"go-version: ${{ env.GO_VERSION }}",
		"shellcheck is required for actionlint shell checks",
		"github.com/rhysd/actionlint/cmd/actionlint@03d0035246f3e81f36aed592ffb4bebf33a03106",
		`"$(go env GOPATH)/bin/actionlint" -color`,
		"DavidAnson/markdownlint-cli2-action@3ce8f712b5d8f31acd8e201be6d97e3d2bb23eb7",
		"config: .markdownlint.json",
		"**/*.md",
		"python hack/verify-doc-style.py",
	} {
		if !strings.Contains(guards, want) {
			t.Errorf("guards job is missing %q", want)
		}
	}
	historical := yamlBlockAtHeading(t, workflow, "  historical:")
	for _, forbidden := range []string{
		"DavidAnson/markdownlint-cli2-action@",
		"github.com/rhysd/actionlint/cmd/actionlint@",
	} {
		if strings.Contains(historical, forbidden) {
			t.Errorf("historical job still contains promoted check %q", forbidden)
		}
	}
}

func TestRequiredActiveLoopJobPinsBuildx(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	activeLoop := yamlBlockAtHeading(t, workflow, "  active-loop:")
	buildx := yamlStepContaining(t, activeLoop, "docker/setup-buildx-action@")
	if !strings.Contains(buildx, "docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069") {
		t.Error("active-loop setup-buildx step does not use the pinned docker/setup-buildx-action commit")
	}
	if !strings.Contains(buildx, "version: v0.39.1") {
		t.Error("active-loop setup-buildx step is not pinned to v0.39.1")
	}
	scheduled := readFixtureFile(t, ".github/workflows/active-loop-e2e.yml")
	scheduledBuildx := yamlStepContaining(t, yamlBlockAtHeading(t, scheduled, "  kind-active-loop:"), "docker/setup-buildx-action@")
	if !strings.Contains(scheduledBuildx, "docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069") ||
		!strings.Contains(scheduledBuildx, "version: v0.39.1") {
		t.Error("active-loop-e2e setup-buildx step is not pinned like the images job")
	}
}

func TestRequiredGuardsRunChartRenderFixtures(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	helmStep := yamlStepContaining(t, guards, "azure/setup-helm@")
	if !strings.Contains(helmStep, "azure/setup-helm@2f5e7bc67f1f9972ab16657bb795f36d8f04de0e") {
		t.Error("guards setup-helm step does not use the pinned azure/setup-helm commit")
	}
	if !strings.Contains(helmStep, "version: v3.17.3") {
		t.Error("guards setup-helm step is not pinned to v3.17.3")
	}
	if !strings.Contains(guards, "bash hack/verify-chart.sh") {
		t.Error("guards job is missing bash hack/verify-chart.sh")
	}

	historical := yamlBlockAtHeading(t, workflow, "  historical:")
	if strings.Contains(historical, "bash hack/verify-chart.sh") {
		t.Error("historical job must not run bash hack/verify-chart.sh")
	}

	gate := yamlBlockAtHeading(t, workflow, "  gate:")
	needs := yamlBlockAtHeading(t, gate, "    needs:")
	if !strings.Contains(needs, "- guards") {
		t.Error("ci gate needs list is missing guards")
	}
}

func TestRequiredGateDependsOnEveryRequiredJob(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	gate := yamlBlockAtHeading(t, workflow, "  gate:")
	needs := yamlBlockAtHeading(t, gate, "    needs:")
	wantNeeds := map[string]bool{
		"build": true, "modules": true, "guards": true, "images": true, "dco": true, "active-loop": true,
	}
	seenNeeds := map[string]bool{}
	for _, line := range strings.Split(needs, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "- ") {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		seenNeeds[name] = true
		if !wantNeeds[name] {
			t.Errorf("gate needs list contains unexpected job %q", name)
		}
	}
	for job := range wantNeeds {
		if !seenNeeds[job] {
			t.Errorf("gate needs list is missing %q", job)
		}
	}
	for _, want := range []string{
		"BUILD: ${{ needs.build.result }}",
		"MODULES: ${{ needs.modules.result }}",
		"GUARDS: ${{ needs.guards.result }}",
		"IMAGES: ${{ needs.images.result }}",
		"DCO: ${{ needs.dco.result }}",
		"ACTIVE_LOOP: ${{ needs['active-loop'].result }}",
		`"build and test:$BUILD"`,
		`"modules and provenance:$MODULES"`,
		`"repository guards:$GUARDS"`,
		`"image matrix build and smoke:$IMAGES"`,
		`"dco sign-off:$DCO"`,
		`"kind active-loop chart:$ACTIVE_LOOP"`,
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("gate job is missing %q", want)
		}
	}
}

func TestWorkflowToolVersionsArePinned(t *testing.T) {
	ciWorkflow := readFixtureFile(t, ciWorkflowFixture)
	for _, want := range []string{
		`version: "v2.20.7"`,
		"version: v0.39.1",
		"version: v3.17.3",
		"github.com/rhysd/actionlint/cmd/actionlint@03d0035246f3e81f36aed592ffb4bebf33a03106",
	} {
		if !strings.Contains(ciWorkflow, want) {
			t.Errorf("ci.yml is missing pinned tool version %q", want)
		}
	}
	for _, forbidden := range []string{
		`version: "~> v2"`,
		"actionlint@v1.7.7",
	} {
		if strings.Contains(ciWorkflow, forbidden) {
			t.Errorf("ci.yml still contains floating tool reference %q", forbidden)
		}
	}

	for _, path := range ownedCIWorkflows {
		workflow := readFixtureFile(t, path)
		lines := strings.Split(strings.ReplaceAll(workflow, "\r\n", "\n"), "\n")
		for index, line := range lines {
			if !strings.Contains(line, "uses: azure/setup-helm@") {
				continue
			}
			sawVersion := false
			for lookahead := index + 1; lookahead < len(lines) && lookahead <= index+4; lookahead++ {
				if strings.Contains(lines[lookahead], "version: v3.17.3") ||
					strings.Contains(lines[lookahead], `version: "v3.17.3"`) {
					sawVersion = true
					break
				}
			}
			if !sawVersion {
				t.Errorf("%s:%d setup-helm is not pinned to v3.17.3", path, index+1)
			}
		}
	}

	goVersionLine := regexp.MustCompile(`^[[:space:]]*(go-version|GO_VERSION):[[:space:]]*(.+)$`)
	for _, path := range workflowFiles(t) {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, match := range goVersionLine.FindAllStringSubmatch(string(source), -1) {
			value := strings.TrimSpace(match[2])
			value = strings.Trim(value, `"'`)
			if value == "${{ env.GO_VERSION }}" {
				continue
			}
			if value != "1.27.5" {
				t.Errorf("%s sets %s to %q; want 1.27.5", filepath.Base(path), match[1], value)
			}
		}
	}
}

func TestWorkflowPipInstallsUseHashPinnedRequirements(t *testing.T) {
	script := readFixtureFile(t, "hack/verify-workflow-pip-pins.sh")
	for _, want := range []string{
		"--require-hashes",
		"requirements/ci-requirements.txt",
		"PIP_INSTALL_RE",
		"unpinned pip install",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("hack/verify-workflow-pip-pins.sh is missing %q", want)
		}
	}

	requirements := readFixtureFile(t, "requirements/ci-requirements.txt")
	pinnedPackages := map[string]bool{}
	lines := strings.Split(strings.ReplaceAll(requirements, "\r\n", "\n"), "\n")
	for index := 0; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "==") {
			name, _, _ := strings.Cut(line, "==")
			pinnedPackages[name] = true
			hasHash := false
			for lookahead := index + 1; lookahead < len(lines); lookahead++ {
				next := strings.TrimSpace(lines[lookahead])
				if strings.HasPrefix(next, "--hash=sha256:") {
					hasHash = true
					continue
				}
				if strings.HasPrefix(next, "--hash=") {
					t.Errorf("requirements/ci-requirements.txt uses a non-sha256 hash: %s", next)
				}
				break
			}
			if !hasHash {
				t.Errorf("requirements/ci-requirements.txt entry %q has no sha256 hash", name)
			}
			continue
		}
		if !strings.HasPrefix(line, "--hash=") {
			t.Errorf("requirements/ci-requirements.txt has an unexpected line: %q", line)
		}
	}
	for _, packagePin := range []string{"mkdocs-material==9.8.3", "pyyaml==6.0.5"} {
		if strings.Contains(requirements, packagePin) {
			name, _, _ := strings.Cut(packagePin, "==")
			if !pinnedPackages[name] {
				t.Errorf("requirements/ci-requirements.txt does not pin %s", packagePin)
			}
		} else {
			t.Errorf("requirements/ci-requirements.txt is missing %s", packagePin)
		}
	}

	for _, path := range ownedCIWorkflows {
		workflow := readFixtureFile(t, path)
		for _, line := range linesContaining(workflow, "pip install") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			if !strings.Contains(line, "--require-hashes") ||
				!strings.Contains(line, "-r requirements/ci-requirements.txt") {
				t.Errorf("%s has an unpinned pip install: %q", path, strings.TrimSpace(line))
			}
		}
	}
}

func TestWorkflowPermissionsAndCheckoutHardening(t *testing.T) {
	codeql := readFixtureFile(t, ".github/workflows/codeql.yml")
	codeqlHeader := strings.Split(codeql, "\njobs:\n")[0]
	for _, forbidden := range []string{"security-events: write", "packages: read"} {
		if strings.Contains(codeqlHeader, forbidden) {
			t.Errorf("codeql.yml top-level permissions must not include %q", forbidden)
		}
	}
	analyze := yamlBlockAtHeading(t, codeql, "  analyze:")
	for _, want := range []string{
		"security-events: write",
		"packages: read",
		"- module: etcd-adapter",
		"path: test/integration/etcd-adapter",
		"build: go build -tags k8s ./...",
	} {
		if !strings.Contains(analyze, want) {
			t.Errorf("codeql analyze job is missing %q", want)
		}
	}

	review := readFixtureFile(t, ".github/workflows/dependency-review.yml")
	reviewHeader := strings.Split(review, "\njobs:\n")[0]
	if strings.Contains(reviewHeader, "pull-requests: write") {
		t.Error("dependency-review.yml top-level permissions must not include pull-requests: write")
	}
	reviewJob := yamlBlockAtHeading(t, review, "  review:")
	for _, want := range []string{
		"pull-requests: write",
		"fail-on-scopes: runtime, development",
		"allow-licenses: Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC, MIT, MPL-2.0, LicenseRef-scancode-google-patent-license-golang",
		"warn-on-openssf-scorecard-level: 5",
		"# v5.0.1",
		"persist-credentials: false",
	} {
		if !strings.Contains(reviewJob, want) {
			t.Errorf("dependency-review review job is missing %q", want)
		}
	}
	if strings.Contains(review, "# v4") {
		t.Error("dependency-review action comment still uses the floating v4 label")
	}

	scorecard := readFixtureFile(t, ".github/workflows/scorecard.yml")
	if !strings.Contains(scorecard, "\n  workflow_dispatch:\n") {
		t.Error("scorecard.yml is missing workflow_dispatch")
	}
	for _, forbidden := range []string{"\n  pull_request:"} {
		if strings.Contains(scorecard, forbidden) {
			t.Error("scorecard.yml must not gain a pull_request trigger")
		}
	}

	dependabot := readFixtureFile(t, ".github/dependabot.yml")
	if !strings.Contains(dependabot, "directory: /test/integration/etcd-adapter") {
		t.Error("dependabot.yml is missing the etcd-adapter gomod entry")
	}

	for _, path := range workflowFiles(t) {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		lines := strings.Split(strings.ReplaceAll(string(source), "\r\n", "\n"), "\n")
		for index, line := range lines {
			if !strings.Contains(line, "uses: actions/checkout@") {
				continue
			}
			sawPersist := false
			for lookahead := index + 1; lookahead < len(lines) && lookahead <= index+8; lookahead++ {
				if strings.Contains(lines[lookahead], "persist-credentials: false") {
					sawPersist = true
					break
				}
				if strings.HasPrefix(lines[lookahead], "      - name:") {
					break
				}
			}
			if !sawPersist {
				t.Errorf("%s:%d checkout step does not set persist-credentials: false", filepath.Base(path), index+1)
			}
		}
	}
}

func TestWorkflowPathFiltersCoverScriptInputs(t *testing.T) {
	e2e := readFixtureFile(t, ".github/workflows/e2e.yml")
	if got := strings.Count(e2e, `"experiments/eviction-smoke/**"`); got != 2 {
		t.Errorf("e2e.yml has %d eviction-smoke path filter entries, want 2", got)
	}
	if strings.Contains(e2e, `"pkg/extender/**"`) {
		t.Error("e2e.yml still has the redundant pkg/extender/** path filter")
	}

	dra := readFixtureFile(t, ".github/workflows/dra-e2e.yml")
	for _, want := range []string{
		`"deploy/images/Dockerfile.extender"`,
		`"plugins/kube-scheduler/go.mod"`,
		`"plugins/kube-scheduler/go.sum"`,
		`"backends/etcd/**"`,
		`"pkg/**"`,
	} {
		if got := strings.Count(dra, want); got != 2 {
			t.Errorf("dra-e2e.yml has %d %s path filter entries, want 2", got, want)
		}
	}

	observability := readFixtureFile(t, ".github/workflows/observability-live.yml")
	if got := strings.Count(observability, `"backends/etcd/**"`); got != 2 {
		t.Errorf("observability-live.yml has %d backends/etcd/** path filter entries, want 2", got)
	}

	releaseDryRun := readFixtureFile(t, ".github/workflows/release-dry-run.yml")
	for _, want := range []string{
		`"go.mod"`,
		`"go.sum"`,
		`"plugins/kube-scheduler/go.mod"`,
		`"plugins/kube-scheduler/go.sum"`,
		`"plugins/dra-driver/go.mod"`,
		`"plugins/dra-driver/go.sum"`,
		`"backends/etcd/go.mod"`,
		`"backends/etcd/go.sum"`,
		`"test/integration/etcd-adapter/go.mod"`,
		`"test/integration/etcd-adapter/go.sum"`,
	} {
		if !strings.Contains(releaseDryRun, want) {
			t.Errorf("release-dry-run.yml path filter is missing %s", want)
		}
	}
}

func TestOptionalWorkflowsAvoidDeadTriggersAndSkipBranches(t *testing.T) {
	e2e := readFixtureFile(t, ".github/workflows/e2e.yml")
	if strings.Contains(e2e, "labeled]") {
		t.Error("e2e.yml pull_request types must not include labeled without a label condition")
	}
	if !strings.Contains(e2e, "types: [opened, synchronize, reopened]") {
		t.Error("e2e.yml pull_request types must stay opened, synchronize, reopened")
	}

	plugin := readFixtureFile(t, ".github/workflows/plugin.yml")
	for _, forbidden := range []string{"hashFiles(", "Skip notice"} {
		if strings.Contains(plugin, forbidden) {
			t.Errorf("plugin.yml still contains dead skip guard %q", forbidden)
		}
	}
	if !strings.Contains(plugin, `"plugins/kube-scheduler/**"`) {
		t.Error("plugin.yml must keep its path-scoped kube-scheduler filter")
	}
}
