package provenance

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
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
			"etcd-based leader election/fencing for HA (G-26)",
			"release areas described later in this file are frozen historical records",
			"and release records below are retained for history",
		},
		"README.zh-CN.md": {
			"| kube-scheduler adapter | scaffold |",
			"framework adapter 仍是脚手架",
			"kube-scheduler 脚手架",
			"| 核心指标导出器（参考） | stable |",
			"| 插件核心（与调度器无关） | stable |",
			"go-1.27-",
			"| CLI 与 MCP | beta | 单一二进制，只读 MCP 工具 |",
			"发布能力均为冻结历史记录",
			"可观测性和发布记录均为历史保留",
		},
		"ROADMAP.md": {
			"open P0 (F-03)",
			"it has no consumer or CLI",
			"wire the library into a queue or scorer",
			"framework adapter is a scaffold",
			"leader election and true concurrent-writer fencing remain open",
			"production admission-serving daemon remains a later step",
			"multi-host leader election and distributed fencing remain open (G-26; draft",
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
			"G-97 tracks remaining supply-chain follow-ups",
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
			"placeholder image tag `0.0.6`",
			"etcd backup/restore replaces journal backup",
			"The repository does not publish registry images",
			"v0.0.6 is a published release",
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
			"base-image digests and release-environment approvals remain open G-97 follow-ups",
			"Releases publish source, extender, and DRA-driver SBOMs plus signed OCI archives",
			"The release workflow signs the checksums file and the image archives with cosign and attaches the SBOM and signature bundles",
		},
		"docs/security/scan-limitations.md": {
			"Required CI runs `gitleaks`",
		},
		"docs/operations/publication-checklist.md": {
			"CodeQL, dependency review, and Scorecard run on public pushes and pull requests",
			"Releases remain paused/owner-gated",
			"Scorecard runs on branch-protection pushes, weekly schedule, and manual dispatch",
		},
		"docs/operations/branch-protection.md": {
			"releases remain paused/owner-gated",
			"Release operations are\nfrozen historical records",
		},
		"docs/scope.md": {
			"Registry publishing is owner-gated per release",
		},
		"docs/architecture/formal-contract.md": {
			"release operations are frozen historical material",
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
			"`VERSION` 0.0.6",
			"v0.0.6 is published (2026-12-12)",
			"New releases remain paused by owner decision",
			"`main` still points at the v0.0.6 integration commit",
			"v0.0.6 release archives include SBOMs",
			"Required CI contexts/ruleset and branch hygiene | in-progress",
			"owner must choose target/storage first",
			"Multi-replica leader election, distributed fencing, HA | open",
			"e2e, CodeQL, dependency review, and Scorecard are still optional contexts",
			"CodeQL and dependency review run as separate optional workflows",
			"No owner-cluster two-replica validation, Helm/adapter etcd modes",
			"The owner must select the deployment target and linearizable storage primitive",
			"default lease store is in memory (the journal is opt-in",
			"Split/multi-leg migration scope | blocked",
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
		"docs/contributing/review.md": {
			"require the single `ci gate` context",
		},
		"docs/rfcs/README.md": {
			"Draft for discussion; G-26 remains open",
		},
		"docs/rfcs/0001-leader-election-fencing.md": {
			"It proposes no code change",
			"does not choose the storage primitive",
			"No cross-host test exists because no cross-host storage or elector is implemented",
			"It does not change code, dependencies",
			"requires owner selection of the target backend",
			"Close G-26 only after the owner selects the target deployment",
		},
		"docs/architecture/dra-core.md": {
			"Device health changes and node restarts are not exercised",
		},
		"docs/architecture/requirements-traceability.md": {
			"G-26 open, owner-gated",
			"helm/adapter etcd modes remain",
		},
		"plugins/kube-scheduler/README.md": {
			"Active leases are assumed to be reflected by the",
			"active leases still rely on telemetry",
		},
		"docs/operations/collector.md": {
			"re-parses a file when its mtime or size changes",
			"v0.0.6 is a published release",
			"`-node` is required with\n`-push-url`",
		},
		"docs/integrations/kube-scheduler-extender.md": {
			"parsed again only when a file's mtime or size changes",
		},
		"docs/security/threat-model.md": {
			"a cross-channel check is not implemented",
			"reclaim after restore is not scheduled",
			"Extender spoofing | Wrong admission decisions | TLS, optional bearer token, and in-cluster network policy | A shared token does not identify the scheduler",
			"Lease store and audit log: in memory by default",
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
	for _, id := range []string{"G-01", "G-02", "G-03", "G-08", "G-09", "G-10", "G-11", "G-12", "G-13", "G-14", "G-17", "G-18", "G-19", "G-20", "G-21", "G-22", "G-23", "G-24", "G-25", "G-27", "G-28", "G-29", "G-31", "G-32", "G-33", "G-34", "G-35", "G-36", "G-37", "G-38", "G-39", "G-40", "G-41", "G-42", "G-43", "G-44", "G-45", "G-46", "G-47", "G-48", "G-49", "G-50", "G-51", "G-52", "G-53", "G-54", "G-55", "G-56", "G-57", "G-58", "G-59", "G-60", "G-61", "G-62", "G-63", "G-64", "G-65", "G-66", "G-67", "G-68", "G-69", "G-70", "G-71", "G-72", "G-73", "G-74", "G-75", "G-76", "G-77", "G-78", "G-79", "G-80", "G-81", "G-82", "G-83", "G-84", "G-85", "G-86", "G-87", "G-88", "G-89", "G-90", "G-91", "G-92", "G-93", "G-94", "G-95", "G-96", "G-97"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `done` |") {
			t.Errorf("%s is not marked done in the gap register: %s", id, row)
		}
	}
	for _, id := range []string{"G-04", "G-05", "G-06", "G-07", "G-16", "G-30"} {
		row := registerRow(t, string(register), id)
		if !strings.HasSuffix(strings.TrimSpace(row), "| `blocked (owner)` |") {
			t.Errorf("%s is not marked blocked (owner) in the gap register: %s", id, row)
		}
	}
	for _, id := range []string{"G-26"} {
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
	for _, id := range []string{"F-01", "F-02", "F-03", "F-04", "F-05", "F-06", "F-07", "F-08", "F-09"} {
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

func TestVersionAndRequiredContextsSurfaces(t *testing.T) {
	root := repoRoot(t)
	version := strings.TrimSpace(readStatusFile(t, root, "VERSION"))
	if version == "" {
		t.Fatal("VERSION is empty")
	}

	goSource := readStatusFile(t, root, "internal/version/version.go")
	goVersionRe := regexp.MustCompile(`(?m)^const Version = "([^"]+)"$`)
	goMatches := goVersionRe.FindAllStringSubmatch(goSource, -1)
	if len(goMatches) != 1 {
		t.Fatalf("internal/version/version.go has %d const Version declarations, want 1", len(goMatches))
	}
	if goMatches[0][1] != version {
		t.Errorf("internal/version/version.go Version = %q, want VERSION %q", goMatches[0][1], version)
	}

	chart := readStatusFile(t, root, "deploy/helm/gpu-reconcile-scheduler/Chart.yaml")
	if got := topLevelStatusField(t, "Chart.yaml", chart, "version"); got != version {
		t.Errorf("Chart.yaml version = %q, want %q", got, version)
	}
	if got := topLevelStatusField(t, "Chart.yaml", chart, "appVersion"); got != version {
		t.Errorf("Chart.yaml appVersion = %q, want %q", got, version)
	}

	values := readStatusFile(t, root, "deploy/helm/gpu-reconcile-scheduler/values.yaml")
	if got := rootImageStatusTag(t, values); got != version {
		t.Errorf("values.yaml root image tag = %q, want %q", got, version)
	}

	citation := readStatusFile(t, root, "CITATION.cff")
	if got := topLevelStatusField(t, "CITATION.cff", citation, "version"); got != version {
		t.Errorf("CITATION.cff version = %q, want %q", got, version)
	}
	released := topLevelStatusField(t, "CITATION.cff", citation, "date-released")
	if _, err := time.Parse("2006-01-02", released); err != nil {
		t.Errorf("CITATION.cff date-released = %q, want a valid calendar date: %v", released, err)
	}

	for _, relative := range []string{
		"deploy/kustomize/base/deployment.yaml",
		"deploy/kustomize/admission/deployment.yaml",
	} {
		body := readStatusFile(t, root, relative)
		if got := kustomizeStatusImageTag(t, relative, body); got != version {
			t.Errorf("%s image tag = %q, want %q", relative, got, version)
		}
	}

	review := readStatusFile(t, root, "docs/contributing/review.md")
	contexts := []string{"ci gate", "dependency review", "codeql gate"}
	for _, rulesetPath := range []string{".github/rulesets/main.json", ".github/rulesets/dev.json"} {
		body := readStatusFile(t, root, rulesetPath)
		for _, context := range contexts {
			if !strings.Contains(body, `"`+context+`"`) {
				t.Errorf("%s does not require context %q", rulesetPath, context)
			}
		}
	}
	for _, context := range contexts {
		if !strings.Contains(review, context) {
			t.Errorf("review guide does not mention required context %q", context)
		}
	}
}

func readStatusFile(t *testing.T, root, relative string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, relative))
	if err != nil {
		t.Fatalf("read %s: %v", relative, err)
	}
	return string(body)
}

func topLevelStatusField(t *testing.T, label, body, key string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	matches := pattern.FindAllStringSubmatch(body, -1)
	if len(matches) != 1 {
		t.Fatalf("%s has %d %s fields, want 1", label, len(matches), key)
	}
	value := strings.TrimSpace(matches[0][1])
	value = strings.Trim(value, `"'`)
	if value == "" {
		t.Fatalf("%s %s is empty", label, key)
	}
	return value
}

func rootImageStatusTag(t *testing.T, body string) string {
	t.Helper()
	inImage := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		if !inImage {
			if line == "image:" {
				inImage = true
			}
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			break
		}
		if strings.HasPrefix(trimmed, "tag:") {
			value := strings.TrimSpace(strings.TrimPrefix(trimmed, "tag:"))
			value = strings.Trim(value, `"'`)
			if value == "" {
				t.Fatal("values.yaml root image tag is empty")
			}
			return value
		}
	}
	t.Fatal("values.yaml root image block has no tag")
	return ""
}

func kustomizeStatusImageTag(t *testing.T, label, body string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?m)^\s*image:\s*(\S+)\s*$`)
	matches := pattern.FindAllStringSubmatch(body, -1)
	if len(matches) != 1 {
		t.Fatalf("%s has %d image fields, want 1", label, len(matches))
	}
	reference := strings.Trim(matches[0][1], `"'`)
	if strings.Contains(reference, "@") || !strings.Contains(reference, ":") {
		t.Fatalf("%s image reference %q is not a tagged image reference", label, reference)
	}
	return reference[strings.LastIndex(reference, ":")+1:]
}

func TestDocsIndexAndNavCoverDocumentation(t *testing.T) {
	root := repoRoot(t)
	indexBytes, err := os.ReadFile(filepath.Join(root, "docs/DOCS_INDEX.md"))
	if err != nil {
		t.Fatalf("read docs index: %v", err)
	}
	index := string(indexBytes)
	mkdocsBytes, err := os.ReadFile(filepath.Join(root, "mkdocs.yml"))
	if err != nil {
		t.Fatalf("read mkdocs.yml: %v", err)
	}
	mkdocs := string(mkdocsBytes)
	if !strings.Contains(mkdocs, "docs/DOCS_INDEX.md") {
		t.Error("mkdocs.yml nav does not include docs/DOCS_INDEX.md")
	}
	for _, pattern := range []string{"docs/**/*.md", "evidence/**/*.md"} {
		if strings.Contains(mkdocs, pattern) {
			t.Errorf("mkdocs.yml still excludes published docs via %q", pattern)
		}
	}
	for _, dir := range []string{"docs", "evidence", "experiments"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "docs/DOCS_INDEX.md" {
				return nil
			}
			if !strings.Contains(index, rel) {
				t.Errorf("docs/DOCS_INDEX.md is missing %s", rel)
			}
			if dir != "experiments" && !strings.Contains(mkdocs, rel) {
				t.Errorf("mkdocs.yml nav is missing %s", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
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
