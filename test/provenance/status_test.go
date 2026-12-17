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
			"framework adapter 仍是脚手架",
			"kube-scheduler 脚手架",
			"| 核心指标导出器（参考） | stable |",
			"| 插件核心（与调度器无关） | stable |",
			"go-1.27-",
			"| CLI 与 MCP | beta | 单一二进制，只读 MCP 工具 |",
		},
		"ROADMAP.md": {
			"open P0 (F-03)",
			"it has no consumer or CLI",
			"wire the library into a queue or scorer",
			"framework adapter is a scaffold",
			"leader election and true concurrent-writer fencing remain open",
			"production admission-serving daemon remains a later step",
		},
		"docs/architecture/persistence-ha.md": {
			"Two concurrent writers are unsupported",
			"the check and save are not atomic",
			"A multi-replica deployment needs:",
			"no leader election or fencing",
			"not wired into the recovery loop",
			"does not integrate with the extender or kube-scheduler adapter",
			"The journal does not store cards, directory reservations, events, or metrics",
			"No durable cards, directory reservations, events, or metrics",
			"No automatic audit-log rotation or tamper-evidence",
		},
		"docs/architecture/math-model.md": {
			"Two concurrent writers can both pass the",
		},
		"docs/faq.md": {
			"framework adapter is still a scaffold",
			"Filter and Score hooks are stubs",
		},
		"docs/operations/gap-register.md": {
			"no automatic audit rotation",
		},
		"RELEASE.md": {
			"Lease state is in memory in the reference core. A rollback restarts the process and loses leases",
		},
		"docs/architecture/design-review.md": {
			"not compiled in CI",
			"10k-card p99 budget is still open",
			"adapter hooks are still TODOs",
			"reclaim after restore and any background controller are unproven",
			"| PreFilter | Absent |",
			"framework adapter is a scaffold",
			"The next milestone is a real kube-scheduler plugin",
			"The plugin must not bind directly; the kubelet does",
			"no admission-serving service wiring",
		},
		"deploy/dashboards/README.md": {
			"Health, error ratio, configuration revision, switches, telemetry age, active alerts |",
		},
		"docs/architecture/device-enforcement.md": {
			"Add a framework plugin for in-scheduler",
			"does not implement a device plugin, MIG, or a framework plugin",
			"the current extender is stateless",
			"the tagged adapter keeps in-process leases only",
		},
		"evidence/trace-replay.md": {
			"stale=0.00pp",
			"cumulative=2.95pp",
		},
		"evidence/dense-packing.md": {
			"stale=0.00pp",
		},
		"docs/architecture/negative-results.md": {
			"Cumulative fairness is worse than the stale-window view",
		},
		"evidence/scale-10k.md": {
			"b21cc94dc80fbfdc494edc0af0bd88b4145fd055c2b6b2c0b018e2a1098b2043",
		},
		"docs/architecture/quota-boundary.md": {
			"future framework adapter",
		},
		"docs/architecture/first-principles.md": {
			"Persistence, leader election, and a production reclaim controller are future work",
		},
		"docs/adr/0003-lease-terminal-state.md": {
			"A production controller needs persistence and leader election, which are future work",
		},
		"docs/getting-started/install.md": {
			"with no service wiring",
			"There is no leader election, persistence, CRD, or admission webhook",
		},
		"docs/glossary.md": {
			"A planned check that would require the declared and measured channels",
		},
		"evidence/boundaries.md": {
			"no second channel is implemented",
			"admission-service wiring",
		},
		"SECURITY.md": {
			"cross-channel agreement is not implemented",
		},
		"docs/security/scan-limitations.md": {
			"Required CI runs `gitleaks`",
		},
		"docs/operations/publication-checklist.md": {
			"CodeQL, dependency review, and Scorecard run on public pushes and pull requests",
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
			"two concurrent writers can still overcommit",
			"true concurrent-writer fencing, or safe concurrent writers",
			"automatic retention scheduling is not wired",
			"admission metrics have no dashboard panels yet",
			"admission service is standalone (G-43)",
			"no extender/plugin integration (G-43)",
			"That `serve` attaches a device, enforces GPU isolation, is wired into the extender or kube-scheduler adapter",
			"That admission events, audit logs, cards, or metrics are durable; only the lease journal is persisted",
			"other self-gated residuals are G-43 (service integration), G-44 (durable events/audit), and G-45 (kustomize admission parity)",
			"no automatic audit rotation",
			"admission audit log records decisions, replay, errors, lifecycle outcomes, reclaim, and compaction with strict sequence validation; it has no automatic rotation",
		},
		"docs/architecture/overview.md": {
			"Framework adapter stubs",
			"framework adapter is a skeleton",
			"no production adapter yet",
			"planning only",
			"Drain admissions; rebuild from the cluster",
			"Neither adapter owns leases",
			"The journal is single-writer and not wired into a shipped service",
			"not wired into an admission-serving service",
			"adapter keeps pending/active leases in its in-process lease manager without journal wiring",
			"A deployment that moves durable lease ownership into the scheduler plugin needs an RFC and a persistence design",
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
			"cards, events, and metrics still reset on restart",
		},
		"docs/operations/audit-log.md": {
			"There is no automatic audit-log rotation, compression, or retention",
		},
		"docs/rfcs/0002-admission-service-integration.md": {
			"state-idempotent only in the",
			"Idempotency key on transitions:** not implemented",
		},
		"deploy/kustomize/admission/README.md": {
			"TLS is not configured in this base",
			"Authenticated callers can use named identities only through",
		},
		"docs/operations/ci.md": {
			"hook bodies are still TODOs",
			"the conversion is not implemented",
			"dra single-node",
			"Aligning the adapter version with the supported cluster is G-01",
		},
		"plugins/kube-scheduler/README.md": {
			"Active leases are assumed to be reflected by the",
			"active leases still rely on telemetry",
		},
		"docs/operations/collector.md": {
			"re-parses a file when its mtime or size changes",
		},
		"docs/integrations/kube-scheduler-extender.md": {
			"parsed again only when a file's mtime or size changes",
		},
		"docs/security/threat-model.md": {
			"a cross-channel check is not implemented",
			"reclaim after restore is not scheduled",
			"Extender spoofing | Wrong admission decisions | TLS, optional bearer token, and in-cluster network policy | A shared token does not identify the scheduler",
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
			"three pre-registered local experiments",
			"does not implement the hooks",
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
	for _, id := range []string{"G-01", "G-02", "G-03", "G-08", "G-09", "G-10", "G-12", "G-13", "G-14", "G-17", "G-18", "G-19", "G-20", "G-21", "G-22", "G-23", "G-24", "G-25", "G-27", "G-28", "G-29", "G-34", "G-35", "G-36", "G-37", "G-38", "G-39", "G-40", "G-41", "G-42", "G-43", "G-44", "G-45", "G-46", "G-47", "G-48", "G-49", "G-50", "G-51", "G-52", "G-53", "G-54", "G-55", "G-56", "G-57", "G-58", "G-59", "G-60", "G-61", "G-62", "G-63", "G-64", "G-65", "G-66", "G-67", "G-68", "G-69", "G-70", "G-71", "G-72", "G-73", "G-74", "G-75", "G-76", "G-77", "G-78", "G-79", "G-80", "G-81", "G-82", "G-83", "G-84", "G-85", "G-86", "G-87", "G-88", "G-89", "G-90", "G-91", "G-92", "G-93", "G-94", "G-95", "G-96"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `done` |") {
			t.Errorf("%s is not marked done in the gap register: %s", id, row)
		}
	}
	for _, id := range []string{"G-97"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `open` |") {
			t.Errorf("%s is not marked open in the gap register: %s", id, row)
		}
	}
	for _, id := range []string{"G-04", "G-05", "G-06", "G-07", "G-16", "G-30", "G-31", "G-32", "G-33"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `blocked (owner)` |") {
			t.Errorf("%s is not marked blocked (owner) in the gap register: %s", id, row)
		}
	}
	for _, id := range []string{"G-11", "G-26"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `in-progress` |") {
			t.Errorf("%s is not marked in-progress: %s", id, row)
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

func TestPackageTablesListEveryPackage(t *testing.T) {
	root := repoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	layout, err := os.ReadFile(filepath.Join(root, "docs/architecture/repository-layout.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "pkg/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.Contains(string(layout), "| `pkg/"+name+"` |") {
			t.Errorf("repository-layout package table is missing pkg/%s", name)
		}
		if !strings.Contains(string(readme), "| `"+name+"` |") {
			t.Errorf("pkg/README package table is missing %s", name)
		}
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
