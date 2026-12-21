package provenance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestKubernetesVersionMatrix pins the supported Kubernetes line across the
// nested module go.mod files, chart, kind fixtures, and CI tools. A component
// bump is a deliberate matrix change, not an accidental drift.
func TestKubernetesVersionMatrix(t *testing.T) {
	root := repoRoot(t)
	const (
		k8sModules   = "v0.35.12"
		kindNode     = "kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0"
		schedulerTag = "registry.k8s.io/kube-scheduler:v1.35.8"
	)

	moduleRe := regexp.MustCompile(`(?m)^\s*(k8s\.io/(?:api|apimachinery|client-go|kubelet|kube-scheduler))\s+(\S+)`)
	for _, name := range []string{"plugins/kube-scheduler/go.mod", "plugins/dra-driver/go.mod"} {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		matches := moduleRe.FindAllStringSubmatch(string(body), -1)
		if len(matches) == 0 {
			t.Fatalf("%s pins no Kubernetes modules", name)
		}
		for _, match := range matches {
			if match[2] != k8sModules {
				t.Errorf("%s pins %s %s, want %s", name, match[1], match[2], k8sModules)
			}
		}
	}

	chart, err := os.ReadFile(filepath.Join(root, "deploy/helm/gpu-reconcile-scheduler/Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(chart), `kubeVersion: ">=1.35.0-0"`) {
		t.Errorf("chart kubeVersion does not match the Kubernetes 1.35 matrix:\n%s", chart)
	}

	kindFiles := []string{
		"test/e2e/dra/run.sh",
		"test/e2e/dra/run-multi.sh",
		"test/e2e/kind/run.sh",
		"test/e2e/kind/capacity.sh",
		"test/e2e/kind/collector.sh",
		"test/e2e/kind/eviction.sh",
		".github/workflows/dra-e2e.yml",
		".github/workflows/e2e.yml",
	}
	nodeImageRe := regexp.MustCompile(`kindest/node:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}`)
	for _, name := range kindFiles {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		matches := nodeImageRe.FindAllString(string(body), -1)
		if len(matches) == 0 {
			t.Errorf("%s does not pin a kindest/node image", name)
			continue
		}
		for _, match := range matches {
			if match != kindNode {
				t.Errorf("%s pins node image %s, want %s", name, match, kindNode)
			}
		}
	}

	for _, name := range []string{"test/e2e/kind/run.sh", "test/e2e/kind/capacity.sh"} {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), schedulerTag) {
			t.Errorf("%s does not default to %s", name, schedulerTag)
		}
	}

	ci, err := os.ReadFile(filepath.Join(root, ".github/workflows/ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ci), "version: v1.35.8") {
		t.Error("ci.yml does not pin kubectl to v1.35.8")
	}
	workflows := []string{
		".github/workflows/dra-e2e.yml",
		".github/workflows/e2e.yml",
	}
	for _, name := range workflows {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "version: v0.33.0") {
			t.Errorf("%s does not pin kind v0.33.0", name)
		}
	}

	// The DRA driver uses the GA Kubernetes 1.35 APIs, not the 1.32
	// v1beta1 surface that preceded them.
	err = filepath.WalkDir(filepath.Join(root, "plugins/dra-driver"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(body)
		for _, legacy := range []string{"resource/v1beta1", "apis/dra/v1beta1"} {
			if strings.Contains(text, legacy) {
				t.Errorf("%s still imports legacy API %s", path, legacy)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan DRA module: %v", err)
	}

	workload, err := os.ReadFile(filepath.Join(root, "deploy/dra/workload.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(workload), "resource.k8s.io/v1beta1") || !strings.Contains(string(workload), "exactly:") {
		t.Errorf("deploy/dra/workload.yaml does not use the resource.k8s.io/v1 exactly schema")
	}
}
