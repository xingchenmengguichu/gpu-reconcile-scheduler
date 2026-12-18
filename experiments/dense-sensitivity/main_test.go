package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
)

type result struct {
	cards            int
	hold             int64
	margin           int64
	declaredFailures int
	gateStarted      int
	gateFailures     int
	onStarted        int
	sliceDelta       float64
	memDelta         float64
}

// TestFrozenCriteria reads the committed CSV and checks the pre-registered
// criteria and the observed verdicts. A failure means the evidence page or the
// replay changed; rerun the grid before editing this test.
func TestFrozenCriteria(t *testing.T) {
	data, err := os.ReadFile("data/dense-sensitivity.csv")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != "4757aef7c35007c7d0aaca39bd4ca3ace296bd6b530c4837f2d74d4e1bfa9941" {
		t.Fatalf("CSV SHA-256 = %s; rerun the grid before editing the test", got)
	}
	rows := readResults(t, "data/dense-sensitivity.csv")
	if len(rows) != 27 {
		t.Fatalf("rows = %d, want 27", len(rows))
	}

	// V0: the center cell reproduces the published dense page.
	center := findResult(t, rows, 80, 512, 128)
	if center.declaredFailures != 8690 || center.gateFailures != 0 || center.onStarted != 5000 {
		t.Errorf("center cell = %+v, want declared failures 8690, gate failures 0, scored starts 5000", center)
	}

	// H1: the gate removes declared-only startup failures.
	h1a, zeroCells := 0, 0
	for _, row := range rows {
		if row.declaredFailures > row.gateFailures {
			h1a++
		}
		if row.declaredFailures == 0 {
			zeroCells++
			if row.cards != 120 || (row.hold != 256 && row.hold != 512) {
				t.Errorf("unexpected declared-only zero at cards=%d hold=%d margin=%d", row.cards, row.hold, row.margin)
			}
		}
		if row.gateStarted != 5000 || row.gateFailures != 0 {
			t.Errorf("gate cell cards=%d hold=%d margin=%d started=%d failures=%d, want 5000/0", row.cards, row.hold, row.margin, row.gateStarted, row.gateFailures)
		}
	}
	if h1a != 21 || zeroCells != 6 {
		t.Errorf("H1a = %d/27 with %d zero cells, want the frozen result 21/27 and 6; the criterion is 24/27", h1a, zeroCells)
	}

	// H2: Packing changes peak slice fill only marginally.
	h2a := 0
	minDelta, maxDelta := rows[0].sliceDelta, rows[0].sliceDelta
	minMem, maxMem := rows[0].memDelta, rows[0].memDelta
	for _, row := range rows {
		if row.sliceDelta >= -1 && row.sliceDelta <= 1 {
			h2a++
		}
		if row.sliceDelta < minDelta {
			minDelta = row.sliceDelta
		}
		if row.sliceDelta > maxDelta {
			maxDelta = row.sliceDelta
		}
		if row.memDelta < minMem {
			minMem = row.memDelta
		}
		if row.memDelta > maxMem {
			maxMem = row.memDelta
		}
	}
	if h2a != 27 {
		t.Errorf("H2a = %d/27, want 27", h2a)
	}
	if minDelta != -0.625 || maxDelta != 0.312 {
		t.Errorf("slice delta range = [%v, %v], want the frozen [-0.625, 0.312]", minDelta, maxDelta)
	}
	if minMem != -0.234 || maxMem != 0.391 {
		t.Errorf("memory delta range = [%v, %v], want the frozen [-0.234, 0.391]", minMem, maxMem)
	}
	if maxDelta > 2 {
		t.Errorf("H2b failed: max slice delta = %v", maxDelta)
	}

	// H3: a larger margin does not cost many starts.
	for _, row := range rows {
		if row.onStarted != 5000 {
			t.Errorf("scored starts cards=%d hold=%d margin=%d = %d, want 5000", row.cards, row.hold, row.margin, row.onStarted)
		}
	}
	for _, cards := range []int{40, 80, 120} {
		for _, hold := range []int64{256, 512, 1024} {
			low := findResult(t, rows, cards, hold, 64)
			high := findResult(t, rows, cards, hold, 256)
			if low.onStarted-high.onStarted > 250 {
				t.Errorf("H3a failed at cards=%d hold=%d: %d - %d > 250", cards, hold, low.onStarted, high.onStarted)
			}
			if low.onStarted < high.onStarted {
				t.Errorf("H3b failed at cards=%d hold=%d: %d < %d", cards, hold, low.onStarted, high.onStarted)
			}
		}
	}
}

// TestRepeatArtifactMatchesFrozen pins the checked-in second-run CSV to the
// frozen base hash and checks byte equality. It does not rewrite the base file
// or its existing frozen test.
func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	const wantSHA = "4757aef7c35007c7d0aaca39bd4ca3ace296bd6b530c4837f2d74d4e1bfa9941"
	base, err := os.ReadFile("data/dense-sensitivity.csv")
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile("data/dense-sensitivity-repeat.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/dense-sensitivity.csv", base},
		{"data/dense-sensitivity-repeat.csv", repeat},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != wantSHA {
			t.Fatalf("%s SHA-256 = %s; want %s", file.path, got, wantSHA)
		}
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("frozen CSV and repeat CSV differ")
	}
}

func readResults(t *testing.T, path string) []result {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) < 2 {
		t.Fatal("CSV has no data rows")
	}
	rows := make([]result, 0, len(records)-1)
	for _, record := range records[1:] {
		if len(record) != 25 {
			t.Fatalf("row has %d columns, want 25: %v", len(record), record)
		}
		rows = append(rows, result{
			cards:            parseInt(t, record[0]),
			hold:             parseInt64(t, record[1]),
			margin:           parseInt64(t, record[2]),
			declaredFailures: parseInt(t, record[4]),
			gateStarted:      parseInt(t, record[5]),
			gateFailures:     parseInt(t, record[6]),
			onStarted:        parseInt(t, record[15]),
			sliceDelta:       parseFloat(t, record[23]),
			memDelta:         parseFloat(t, record[24]),
		})
	}
	return rows
}

func findResult(t *testing.T, rows []result, cards int, hold, margin int64) result {
	t.Helper()
	for _, row := range rows {
		if row.cards == cards && row.hold == hold && row.margin == margin {
			return row
		}
	}
	t.Fatalf("no cell cards=%d hold=%d margin=%d", cards, hold, margin)
	return result{}
}

func parseInt(t *testing.T, value string) int {
	t.Helper()
	parsed, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func parseInt64(t *testing.T, value string) int64 {
	t.Helper()
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func parseFloat(t *testing.T, value string) float64 {
	t.Helper()
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
