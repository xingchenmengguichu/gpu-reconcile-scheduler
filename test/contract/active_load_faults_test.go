package contract

import (
	"regexp"
	"strings"
	"testing"
)

func TestActiveLoadAndFaultsAreActivePackagesAndTargets(t *testing.T) {
	list := readFixtureFile(t, "hack/active-packages.txt")
	for _, entry := range []string{"./experiments/active-load", "./experiments/active-faults"} {
		if !strings.Contains(list, entry+"\n") {
			t.Errorf("hack/active-packages.txt is missing %s", entry)
		}
	}

	makefile := readFixtureFile(t, "Makefile")
	load := makeTargetBlock(t, makefile, "load-active")
	for _, want := range []string{
		"$(GO) run ./experiments/active-load",
		"mktemp",
		"-workers 4",
		"-operations 16",
		"-trials 1",
		"-seed 20261230",
		"-out",
		"-summary",
	} {
		if !strings.Contains(load, want) {
			t.Errorf("Makefile load-active target is missing %q", want)
		}
	}
	soak := makeTargetBlock(t, makefile, "load-active-soak")
	for _, want := range []string{
		"$(GO) run ./experiments/active-load",
		"-workers 16",
		"-operations 512",
		"-trials 3",
		"-seed 20261230",
		"$(ACTIVE_LOAD_OUT)",
	} {
		if !strings.Contains(soak, want) {
			t.Errorf("Makefile load-active-soak target is missing %q", want)
		}
	}
	verifyActive := makeTargetBlock(t, makefile, "verify-active")
	if !strings.Contains(verifyActive, "$(MAKE) load-active") {
		t.Error("Makefile verify-active target does not run load-active")
	}
}

func TestActiveLoadShortRunIsInRequiredCI(t *testing.T) {
	workflow := readFixtureFile(t, ciWorkflowFixture)
	build := yamlBlockAtHeading(t, workflow, "  build:")
	step := yamlStepContaining(t, build, "make load-active")
	for _, want := range []string{"name: active load short run", "run: make load-active"} {
		if !strings.Contains(step, want) {
			t.Errorf("ci build active load short-run step is missing %q", want)
		}
	}
}

func TestNightlyActiveLoadSoakIsScheduledAndPinned(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/nightly.yml")
	for _, want := range []string{
		"schedule:",
		"cron:",
		"workflow_dispatch:",
		"  active-load-soak:",
		"name: active load soak",
		"make load-active-soak",
		"active-load-soak.log",
		"artifacts/active-load/",
		"if: always()",
		"retention-days: 14",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("nightly.yml is missing %q", want)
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
			t.Errorf("nightly.yml action reference is not pinned to a 40-character commit SHA: %s", reference)
		}
	}
}

func TestActiveLoadAndFaultsReadmesStateBoundaries(t *testing.T) {
	load := readFixtureFile(t, "experiments/active-load/README.md")
	for _, want := range []string{
		"timing and loopback",
		"not claim-grade",
		"no absolute latency threshold",
		"make load-active",
		"make load-active-soak",
		"go test -count=1 ./experiments/active-load",
		"reserve, bind, activate",
		"compaction",
		"restart",
	} {
		if !strings.Contains(load, want) {
			t.Errorf("experiments/active-load/README.md is missing %q", want)
		}
	}

	faults := readFixtureFile(t, "experiments/active-faults/README.md")
	for _, want := range []string{
		"deterministic failure matrix",
		"not claim-grade",
		"readonly_journal_directory",
		"truncated_corrupt_journal_tail",
		"writer_lock_busy",
		"clock_rollback",
		"backup_restore",
		"compaction",
		"restart_recovery",
		"65b21c8f2e07be8cae7c748072c8cc7c616b1d0a0b23acd47a9d5aaf19dde77a",
		"d784f89f38785d9d8995e3a81d7ea891d4d91ffe9511ad496bda785b72a775ed",
		"go test -count=1 ./experiments/active-faults",
	} {
		if !strings.Contains(faults, want) {
			t.Errorf("experiments/active-faults/README.md is missing %q", want)
		}
	}
}
