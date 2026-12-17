package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
)

type cellMetrics struct {
	seeds, trials, unsafe, band, safe, falseAdmit, falseReject, marginViolation, accepted, h2Violations int
}

func TestFrozenCriteria(t *testing.T) {
	path := "data/telemetry-noise.csv"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != "3d95ce62071f526b7d746c46b4716900b22d80664e3e0b003d00a9409e8e98ca" {
		t.Fatalf("CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	repeat, err := os.ReadFile("data/telemetry-noise-repeat.csv")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(repeat) {
		t.Fatal("H5 failed: telemetry-noise.csv and telemetry-noise-repeat.csv differ")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 76 {
		t.Fatalf("rows = %d, want 76 including header", len(records))
	}
	if len(records[0]) != 14 || records[0][0] != "sigma_mib" || records[0][12] != "h2_violations" || records[0][13] != "accept_rate" {
		t.Fatalf("header = %v", records[0])
	}
	type key struct{ sigma, margin, age string }
	rows := make(map[key]cellMetrics, 75)
	h2Total := 0
	for _, rec := range records[1:] {
		if len(rec) != 14 {
			t.Fatalf("row %v has %d columns", rec, len(rec))
		}
		nums := make([]int, 10)
		for i := 0; i < 10; i++ {
			n, err := strconv.Atoi(rec[i+3])
			if err != nil {
				t.Fatalf("row %v: %v", rec, err)
			}
			nums[i] = n
		}
		m := cellMetrics{
			seeds: nums[0], trials: nums[1], unsafe: nums[2], band: nums[3], safe: nums[4],
			falseAdmit: nums[5], falseReject: nums[6], marginViolation: nums[7], accepted: nums[8], h2Violations: nums[9],
		}
		k := key{sigma: rec[0], margin: rec[1], age: rec[2]}
		rows[k] = m
		if m.seeds != 20 || m.trials != 200000 {
			t.Fatalf("cell %v seeds/trials = %d/%d", k, m.seeds, m.trials)
		}
		if m.unsafe+m.band+m.safe != m.trials {
			t.Fatalf("cell %v regions do not sum to trials", k)
		}
		if m.h2Violations != 0 {
			t.Fatalf("H2 failed: cell %v has %d persisted violations", k, m.h2Violations)
		}
		h2Total += m.h2Violations
	}
	if h2Total != 0 {
		t.Fatalf("H2 failed: total persisted h2_violations = %d", h2Total)
	}

	for _, margin := range []string{"0", "64", "128", "256", "512"} {
		m := rows[key{"0", margin, "fresh"}]
		if m.falseAdmit != 0 || m.falseReject != 0 || m.marginViolation != 0 {
			t.Fatalf("H1 failed at margin %s: %+v", margin, m)
		}
	}
	m := rows[key{"64", "128", "fresh"}]
	if float64(m.falseAdmit)/float64(m.unsafe) > 0.01 {
		t.Fatalf("H3 false admit = %d/%d", m.falseAdmit, m.unsafe)
	}
	if float64(m.falseReject)/float64(m.safe) > 0.05 {
		t.Fatalf("H3 false reject = %d/%d", m.falseReject, m.safe)
	}
	if m.falseAdmit != 22 || m.falseReject != 1208 || m.marginViolation != 1146 || m.accepted != 87399 {
		t.Fatalf("pinned 64/128/fresh cell = %+v", m)
	}
	m = rows[key{"128", "128", "fresh"}]
	if m.falseAdmit != 479 || m.falseReject != 2359 || m.marginViolation != 1961 || m.accepted != 87664 {
		t.Fatalf("pinned 128/128/fresh cell = %+v", m)
	}
	for _, age := range []string{"expired", "flagged"} {
		for _, sigma := range []string{"0", "16", "32", "64", "128"} {
			for _, margin := range []string{"0", "64", "128", "256", "512"} {
				if accepted := rows[key{sigma, margin, age}].accepted; accepted != 0 {
					t.Fatalf("H4 stale admit at sigma=%s margin=%s age=%s: %d", sigma, margin, age, accepted)
				}
			}
		}
	}
	for _, sigma := range []string{"0", "16", "32", "64", "128"} {
		for _, age := range []string{"fresh", "expired", "flagged"} {
			prev := -1
			for _, margin := range []string{"0", "64", "128", "256", "512"} {
				accepted := rows[key{sigma, margin, age}].accepted
				if prev >= 0 && accepted > prev {
					t.Fatalf("H2 failed at sigma=%s age=%s margin=%s: %d > %d", sigma, age, margin, accepted, prev)
				}
				prev = accepted
			}
		}
	}
}

func TestValidateRun(t *testing.T) {
	for _, valid := range []int{1, 2} {
		if err := validateRun(valid); err != nil {
			t.Fatalf("validateRun(%d) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []int{0, -1, 3} {
		if err := validateRun(invalid); err == nil {
			t.Fatalf("validateRun(%d) accepted", invalid)
		}
	}
}
