package contract

import (
	"strings"
	"testing"
)

// workflowStepBlock returns the text of a named step in a workflow file,
// bounded by the next sibling list item.
func workflowStepBlock(t *testing.T, workflow, stepName string) string {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	start := -1
	for index, line := range lines {
		if line == "      - name: "+stepName {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("workflow is missing step %q", stepName)
	}
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "      - ") {
			end = index
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

// workflowJobBlock returns the text of a named job in a workflow file,
// bounded by the next two-space indented top-level job key.
func workflowJobBlock(t *testing.T, workflow, jobName string) string {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	start := -1
	for index, line := range lines {
		if line == "  "+jobName+":" {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("workflow is missing job %q", jobName)
	}
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		line := lines[index]
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(line, ":") {
			end = index
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func requireWorkflowSnippets(t *testing.T, label, content string, snippets []string) {
	t.Helper()
	for _, snippet := range snippets {
		if !strings.Contains(content, snippet) {
			t.Errorf("%s is missing %q", label, snippet)
		}
	}
}

// TestE2EWorkflowCapturesKindTranscriptsAndFailureLogs guards the kind e2e
// workflow: every smoke step records metadata and a transcript, failures
// collect cluster diagnostics without aborting, and artifacts upload on every
// outcome.
func TestE2EWorkflowCapturesKindTranscriptsAndFailureLogs(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/e2e.yml")

	for _, step := range []string{
		"Run extender and kube-scheduler e2e",
		"Run capacity ledger e2e",
		"Run collector image e2e",
	} {
		block := workflowStepBlock(t, workflow, step)
		requireWorkflowSnippets(t, "e2e.yml step "+step, block, []string{
			"set -o pipefail",
			"artifacts/e2e/kind/",
			"metadata.txt",
			"2>&1 | tee",
			"transcript.log",
		})
	}

	failureLogs := workflowStepBlock(t, workflow, "Collect logs on failure")
	requireWorkflowSnippets(t, "e2e.yml failure log step", failureLogs, []string{
		"if: failure()",
		"kubectl get pods",
		"kubectl get events",
		"describe",
		"artifacts/e2e/kind/failure-logs.txt",
		"|| true",
	})

	upload := workflowStepBlock(t, workflow, "Upload kind e2e artifacts")
	requireWorkflowSnippets(t, "e2e.yml upload step", upload, []string{
		"if: always()",
		"actions/upload-artifact",
		"path: artifacts/e2e/kind/",
	})
}

// TestDRAE2EWorkflowCapturesJobTranscriptsAndFailureLogs guards each DRA
// conformance job: metadata, transcript, failure diagnostics, and an
// always-uploaded artifact are present per job.
func TestDRAE2EWorkflowCapturesJobTranscriptsAndFailureLogs(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/dra-e2e.yml")

	for _, job := range []struct {
		name         string
		artifactPath string
	}{
		{name: "kind-dra-conformance", artifactPath: "artifacts/e2e/dra/"},
		{name: "kind-dra-multi", artifactPath: "artifacts/e2e/dra-multi/"},
		{name: "kind-dra-combined", artifactPath: "artifacts/e2e/dra-combined/"},
	} {
		block := workflowJobBlock(t, workflow, job.name)
		requireWorkflowSnippets(t, "dra-e2e.yml job "+job.name, block, []string{
			"set -o pipefail",
			"metadata.txt",
			"2>&1 | tee",
			"transcript.log",
			"Collect logs on failure",
			"if: failure()",
			"failure-logs.txt",
			"|| true",
			"if: always()",
			"actions/upload-artifact",
			"path: " + job.artifactPath,
		})
	}
}

// TestObservabilityLiveWorkflowAlwaysUploadsLogs protects the live
// observability smoke log upload from regressing to a success-only condition.
func TestObservabilityLiveWorkflowAlwaysUploadsLogs(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/observability-live.yml")

	upload := workflowStepBlock(t, workflow, "Upload live smoke logs")
	requireWorkflowSnippets(t, "observability-live.yml upload step", upload, []string{
		"if: always()",
		"actions/upload-artifact",
		"path: observability-smoke.log",
	})
}
