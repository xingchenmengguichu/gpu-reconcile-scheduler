package provenance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStatusClaimsAreConsistent pins the status surfaces that drifted before:
// a finding marked fixed in the gap register must not still be described as
// open in the README, ROADMAP, design review, assessment, evidence page, or
// paper. It is a small guard against stale prose, not a semantic proof.
func TestStatusClaimsAreConsistent(t *testing.T) {
	root := repoRoot(t)
	forbidden := map[string][]string{
		"README.md": {
			"tracked P0 gap (F-01)",
			"Known P0 gaps",
			"framework adapter remains a scaffold",
			"kube-scheduler scaffold",
			"framework hooks (G-01)",
		},
		"README.zh-CN.md": {
			"| kube-scheduler adapter | scaffold |",
		},
		"ROADMAP.md": {
			"open P0 (F-03)",
			"it has no consumer or CLI",
			"wire the library into a queue or scorer",
			"framework adapter is a scaffold",
		},
		"docs/faq.md": {
			"framework adapter is still a scaffold",
			"Filter and Score hooks are stubs",
		},
		"docs/architecture/design-review.md": {
			"not compiled in CI",
			"10k-card p99 budget is still open",
			"adapter hooks are still TODOs",
			"reclaim after restore and any background controller are unproven",
			"| PreFilter | Absent |",
			"framework adapter is a scaffold",
		},
		"docs/architecture/assessment-2026-12.md": {
			"no generation-change test",
			"At risk after a device-set change",
			"F-03 and the adapter hooks remain open",
			"No 10k-card p99 or sustained-scale evidence",
			"The framework adapter compiles but its hooks are stubs",
			"the hook bodies remain TODOs",
			"the adapter hooks remain open",
			"conversion bodies are TODOs",
			"hook bodies and conversion are still TODOs",
			"PreFilter, Reserve, PreBind, and Bind adapters are absent",
			"PreFilter and real kube-scheduler conformance remain open",
		},
		"docs/architecture/overview.md": {
			"Framework adapter stubs",
			"framework adapter is a skeleton",
			"no production adapter yet",
			"planning only",
		},
		"docs/architecture/repository-layout.md": {
			"kube-scheduler scaffold",
		},
		"docs/architecture/thesis-alignment-2026-12.md": {
			"planner only",
			"no eviction executor",
		},
		"docs/operations/README.md": {
			"framework adapter is a stub",
		},
		"docs/operations/ci.md": {
			"hook bodies are still TODOs",
			"the conversion is not implemented",
		},
		"docs/security/threat-model.md": {
			"a cross-channel check is not implemented",
			"reclaim after restore is not scheduled",
		},
		"evidence/idle-reclaim.md": {
			"restart loses every lease",
			"no persistence",
		},
		"paper/main.tex": {
			"has no Kubernetes dependencies",
			"persistence, and leader election are not implemented",
			"framework adapter is a scaffold",
			"hooks are stubs",
		},
		"pkg/plugin/plugin.go": {
			"future adapter can call",
		},
	}
	for name, phrases := range forbidden {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(body)
		for _, phrase := range phrases {
			if strings.Contains(text, phrase) {
				t.Errorf("%s still contains stale phrase %q", name, phrase)
			}
		}
	}

	register, err := os.ReadFile(filepath.Join(root, "docs/operations/gap-register.md"))
	if err != nil {
		t.Fatalf("read gap register: %v", err)
	}
	for _, id := range []string{"G-01", "G-02", "G-03", "G-08", "G-09", "G-10", "G-12", "G-13", "G-14", "G-17", "G-18", "G-19", "G-20", "G-21", "G-22", "G-23", "G-24", "G-25"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `done` |") {
			t.Errorf("%s is not marked done in the gap register: %s", id, row)
		}
	}

	assessment, err := os.ReadFile(filepath.Join(root, "docs/architecture/assessment-2026-12.md"))
	if err != nil {
		t.Fatalf("read assessment: %v", err)
	}
	text := string(assessment)
	for _, id := range []string{"F-01", "F-02", "F-03", "F-04", "F-05", "F-06", "F-07", "F-09"} {
		row := registerRow(t, text, "| "+id+" |")
		if !strings.Contains(row, "**Fixed**") {
			t.Errorf("%s is not marked Fixed in the assessment: %s", id, row)
		}
	}
	if !strings.Contains(text, "**Fixed** in F-03") {
		t.Error("assessment claim ladder does not record the F-03 fix")
	}

	alignment, err := os.ReadFile(filepath.Join(root, "docs/architecture/thesis-alignment-2026-12.md"))
	if err != nil {
		t.Fatalf("read thesis alignment: %v", err)
	}
	if !strings.Contains(string(alignment), "6e7bbd63") {
		t.Error("thesis alignment does not pin the archive commit")
	}
}

func registerRow(t *testing.T, table, id string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), id) || strings.HasPrefix(strings.TrimSpace(line), "| "+id+" |") {
			return line
		}
	}
	t.Fatalf("no row for %s", id)
	return ""
}
