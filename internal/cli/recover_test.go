package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const recoverSnapshotFixture = `{
  "sampled_at_millis": 2000,
  "cards": [
    {
      "id": "card-0", "node": "node-a", "form": "timeslice", "slice_count": 4,
      "used_slices": 0, "memory_mib": 4096, "free_mib": 4096, "used_mib": 0,
      "sampled_at_millis": 2000
    }
  ]
}`

func writeRecoverFixtures(t *testing.T, leases []model.Lease, snapshot string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "leases.json")
	snapshotPath := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(snapshotPath, []byte(snapshot), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&lease.Journal{Path: journalPath}).Save(leases); err != nil {
		t.Fatal(err)
	}
	return journalPath, snapshotPath
}

func TestRecoverCommandReclaimsIdlePendingAndKeepsActive(t *testing.T) {
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{
		{
			ID: "lease-1", PodID: "pod-idle", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 1000,
			MemoryMiB: 1024, Slices: 1,
		},
		{
			ID: "lease-2", PodID: "pod-live", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
			MemoryMiB: 1024, Slices: 1,
		},
		{
			ID: "lease-3", PodID: "pod-pending", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
			State: model.LeasePending, StartMillis: 500, LastActiveMillis: 1000,
			MemoryMiB: 1024, Slices: 1,
		},
	}, recoverSnapshotFixture)

	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"recover", "-journal", journalPath, "-snapshot", snapshotPath,
		"-now-millis", "10000", "-idle-after", "5s",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"recover: recovered 1 card(s); reclaimed 1 lease(s); remaining 2 live lease(s)",
		"recover: reclaimed lease-3 pod=pod-pending card=card-0",
		"recover: live lease-1 pod=pod-idle card=card-0 state=active",
		"recover: live lease-2 pod=pod-live card=card-0 state=active",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s", want, out)
		}
	}

	saved, err := (&lease.Journal{Path: journalPath}).Load()
	if err != nil {
		t.Fatal(err)
	}
	states := make(map[string]model.Lease, len(saved))
	for _, l := range saved {
		states[l.ID] = l
	}
	if states["lease-1"].State != model.LeaseActive {
		t.Fatalf("active lease-1 must not be timer-reclaimed: %+v", states["lease-1"])
	}
	if states["lease-2"].State != model.LeaseActive {
		t.Fatalf("lease-2 after recover = %+v", states["lease-2"])
	}
	if states["lease-3"].State != model.LeaseExpired || states["lease-3"].EndMillis != 10000 {
		t.Fatalf("lease-3 after recover = %+v", states["lease-3"])
	}

	// A second recovery reads the saved post-reclaim state and is idempotent.
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"recover", "-journal", journalPath, "-snapshot", snapshotPath,
		"-now-millis", "10000", "-idle-after", "5s",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("second run code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "reclaimed 0 lease(s); remaining 2 live lease(s)") {
		t.Fatalf("second run stdout = %q", stdout.String())
	}
}

func TestRecoverCommandJSONSummary(t *testing.T) {
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{{
		ID: "lease-7", PodID: "pod-7", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
		MemoryMiB: 1024, Slices: 1,
	}}, recoverSnapshotFixture)
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"recover", "-journal", journalPath, "-snapshot", snapshotPath,
		"-now-millis", "9000", "-idle-after", "5s", "-json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	var summary recoverSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, stdout.String())
	}
	if summary.Cards != 1 || summary.NowMillis != 9000 || summary.IdleAfterMillis != 5000 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(summary.Reclaimed) != 0 || len(summary.Remaining) != 1 || summary.Remaining[0].ID != "lease-7" {
		t.Fatalf("summary leases = %+v", summary)
	}
}

func TestRecoverCommandPreservesJournalEpoch(t *testing.T) {
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
		MemoryMiB: 1024, Slices: 1,
	}}, recoverSnapshotFixture)
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Takeover(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"recover", "-journal", journalPath, "-snapshot", snapshotPath,
		"-now-millis", "9000", "-idle-after", "5s",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	reopened, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Epoch() != 1 {
		t.Fatalf("epoch after recover = %d, want 1", reopened.Epoch())
	}
}

func TestRecoverCommandWatchFlagValidation(t *testing.T) {
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{}, recoverSnapshotFixture)
	var stdout, stderr bytes.Buffer
	baseArgs := []string{"recover", "-journal", journalPath, "-snapshot", snapshotPath}
	if code := Run(append(append([]string{}, baseArgs...), "-watch", "-interval", "0s"), &stdout, &stderr); code != 2 {
		t.Fatalf("watch zero interval code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-watch", "-json", "-interval", "1s"), &stdout, &stderr); code != 2 {
		t.Fatalf("watch json code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-retention", "1s"), &stdout, &stderr); code != 2 {
		t.Fatalf("one-shot retention code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-watch", "-interval", "1s", "-retention", "-1s"), &stdout, &stderr); code != 2 {
		t.Fatalf("negative retention code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-watch", "-interval", "1s", "-retention", "1ns"), &stdout, &stderr); code != 2 {
		t.Fatalf("sub-millisecond retention code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-max-age", "0s"), &stdout, &stderr); code != 2 {
		t.Fatalf("zero max age code = %d, want 2", code)
	}
	if code := Run(append(append([]string{}, baseArgs...), "-max-age", "1ns"), &stdout, &stderr); code != 2 {
		t.Fatalf("sub-millisecond max age code = %d, want 2", code)
	}
}

func TestRecoverCommandRejectsBadInputAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-missing"},
		State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
		MemoryMiB: 1024, Slices: 1,
	}}, recoverSnapshotFixture)
	var stdout, stderr bytes.Buffer
	code := Run([]string{"recover", "-journal", journalPath, "-snapshot", snapshotPath, "-now-millis", "9000"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "missing card") {
		t.Fatalf("missing card code = %d, stderr = %s", code, stderr.String())
	}
	if code := Run([]string{"recover", "-journal", journalPath}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing snapshot flag code = %d, want 2", code)
	}
	if code := Run([]string{"recover", "-journal", journalPath, "-snapshot", snapshotPath, "-idle-after", "-1s"}, &stdout, &stderr); code != 2 {
		t.Fatalf("negative idle-after code = %d, want 2", code)
	}
	if code := Run([]string{"recover", "-journal", journalPath, "-snapshot", filepath.Join(dir, "missing.json")}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing snapshot file code = %d, want 1", code)
	}

	staleSnapshot := filepath.Join(dir, "stale.json")
	if err := os.WriteFile(staleSnapshot, []byte(recoverSnapshotFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"recover", "-journal", journalPath, "-snapshot", staleSnapshot, "-now-millis", "1000"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "stale") {
		t.Fatalf("stale snapshot code = %d, stderr = %s", code, stderr.String())
	}
	if code := Run([]string{"recover", "-journal", journalPath, "-snapshot", snapshotPath, "-now-millis", "100000"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "stale") {
		t.Fatalf("old snapshot code = %d, stderr = %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"recover", "-journal", journalPath, "-snapshot", snapshotPath, "-now-millis", "100000", "-max-age", "120s"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "missing card") {
		t.Fatalf("old snapshot with wider max age code = %d, stderr = %s", code, stderr.String())
	}

	overflowJournal, overflowSnapshot := writeRecoverFixtures(t, []model.Lease{{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
		MemoryMiB: 1024, Slices: 8,
	}}, recoverSnapshotFixture)
	if code := Run([]string{"recover", "-journal", overflowJournal, "-snapshot", overflowSnapshot, "-now-millis", "9000"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "does not fit") {
		t.Fatalf("overflow code = %d, stderr = %s", code, stderr.String())
	}
}

func TestRecoverCommandPersistsActiveTerminalEvidencePolicy(t *testing.T) {
	journalPath, snapshotPath := writeRecoverFixtures(t, []model.Lease{{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-0"},
		State: model.LeaseActive, StartMillis: 500, LastActiveMillis: 8000,
		MemoryMiB: 1024, Slices: 1,
	}}, recoverSnapshotFixture)
	var stdout, stderr bytes.Buffer
	if code := Run([]string{
		"recover", "-journal", journalPath, "-snapshot", snapshotPath,
		"-now-millis", "9000", "-idle-after", "5s",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	reopened, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("recover did not persist the active terminal-evidence policy")
	}
	if _, err := reopened.Complete("lease-1", 10_000); !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		t.Fatalf("Complete without evidence after recover = %v, want ErrTerminalEvidenceRequired", err)
	}
}
