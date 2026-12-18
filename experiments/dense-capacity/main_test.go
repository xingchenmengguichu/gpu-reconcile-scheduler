package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"testing"
)

type result struct {
	cards            int
	hold             int64
	margin           int64
	declaredStarted  int
	declaredFailures int
	gateStarted      int
	gateFailures     int
	onStarted        int
}

// TestFrozenCriteria reads the committed CSV and checks the pre-registered
// criteria and the observed verdicts. A failure means the evidence page or the
// replay changed; rerun the grid before editing this test.
func TestFrozenCriteria(t *testing.T) {
	data, err := os.ReadFile("data/dense-capacity.csv")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != "df9cd530727f7339469e965071ed5847384e670d479a4f4bc913d0c00a2d8ce0" {
		t.Fatalf("CSV SHA-256 = %s; rerun the grid before editing the test", got)
	}
	rows := readResults(t, "data/dense-capacity.csv")
	if len(rows) != 27 {
		t.Fatalf("rows = %d, want 27", len(rows))
	}

	shortfall, h2 := 0, 0
	low, high := make(map[string]int), make(map[string]int)
	for _, row := range rows {
		if row.gateFailures != 0 {
			t.Errorf("gate failures at cards=%d hold=%d margin=%d = %d, want 0", row.cards, row.hold, row.margin, row.gateFailures)
		}
		if row.gateStarted < 4750 {
			shortfall++
		}
		if float64(row.gateStarted) >= 0.95*float64(row.declaredStarted) {
			h2++
		}
		key := fmt.Sprintf("%d/%d", row.cards, row.hold)
		switch row.margin {
		case 64:
			low[key] = row.onStarted
		case 256:
			high[key] = row.onStarted
		}
	}
	if shortfall != 18 {
		t.Errorf("shortfall cells = %d, want the frozen 18 (criterion at least 12)", shortfall)
	}
	if h2 != 12 {
		t.Errorf("H2 cells = %d/27, want the frozen 12 (criterion at least 24)", h2)
	}

	h3a, h3b, maxDiff := 0, 0, 0
	for key, lowStart := range low {
		highStart, ok := high[key]
		if !ok {
			t.Fatalf("no margin-256 row for %s", key)
		}
		diff := lowStart - highStart
		if lowStart > 0 && float64(diff) >= 0.03*float64(lowStart) {
			h3a++
		}
		if lowStart >= highStart {
			h3b++
		}
		if diff > maxDiff {
			maxDiff = diff
		}
	}
	if len(low) != 9 || len(high) != 9 {
		t.Fatalf("pairs low=%d high=%d, want 9", len(low), len(high))
	}
	if h3a != 0 || h3b != 9 || maxDiff != 0 {
		t.Errorf("H3 = %d/9 existence, %d/9 direction, max diff %d; want 0/9, 9/9, 0", h3a, h3b, maxDiff)
	}

	for _, pin := range []result{
		{cards: 10, hold: 512, margin: 64, declaredStarted: 1774, declaredFailures: 34573, gateStarted: 1675, onStarted: 1674},
		{cards: 20, hold: 256, margin: 128, declaredStarted: 3583, declaredFailures: 15002, gateStarted: 3400, onStarted: 3393},
		{cards: 30, hold: 1024, margin: 256, declaredStarted: 5000, declaredFailures: 42338, gateStarted: 4863, onStarted: 4872},
	} {
		got := findResult(t, rows, pin.cards, pin.hold, pin.margin)
		if got.declaredStarted != pin.declaredStarted || got.declaredFailures != pin.declaredFailures ||
			got.gateStarted != pin.gateStarted || got.onStarted != pin.onStarted {
			t.Errorf("cell %d/%d/%d = %+v, want %+v", pin.cards, pin.hold, pin.margin, got, pin)
		}
	}
}

// TestRepeatArtifactMatchesFrozen pins the checked-in second-run CSV to the
// frozen base hash and checks byte equality. It does not rewrite the base file
// or its existing frozen test.
func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	const wantSHA = "df9cd530727f7339469e965071ed5847384e670d479a4f4bc913d0c00a2d8ce0"
	base, err := os.ReadFile("data/dense-capacity.csv")
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile("data/dense-capacity-repeat.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/dense-capacity.csv", base},
		{"data/dense-capacity-repeat.csv", repeat},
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
			declaredStarted:  parseInt(t, record[3]),
			declaredFailures: parseInt(t, record[4]),
			gateStarted:      parseInt(t, record[5]),
			gateFailures:     parseInt(t, record[6]),
			onStarted:        parseInt(t, record[15]),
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
