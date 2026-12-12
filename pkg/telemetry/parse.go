package telemetry

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Parse converts nvidia-smi CSV rows into a snapshot. The input is the output
// of:
//
//	nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free \
//	  --format=csv,noheader,nounits
//
// The card ID is derived from the GPU index; it is not stable across GPU
// reordering or MIG mode changes.
func Parse(output, node, form string, sliceCount int) (Snapshot, error) {
	return ParseAt(output, node, form, sliceCount, time.Now().UnixMilli())
}

// ParseAt is Parse with an injected clock.
func ParseAt(output, node, form string, sliceCount int, nowMillis int64) (Snapshot, error) {
	if form == "" {
		form = "timeslice"
	}
	if sliceCount <= 0 {
		sliceCount = 4
	}
	snapshot := Snapshot{SampledAtMillis: nowMillis}
	seen := make(map[int]struct{})
	for i, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 4 {
			return Snapshot{}, fmt.Errorf("telemetry: row %d has %d fields, want 4", i+1, len(fields))
		}
		index, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			return Snapshot{}, fmt.Errorf("telemetry: row %d index: %w", i+1, err)
		}
		if index < 0 {
			return Snapshot{}, fmt.Errorf("telemetry: row %d has a negative index", i+1)
		}
		if _, duplicate := seen[index]; duplicate {
			return Snapshot{}, fmt.Errorf("telemetry: duplicate GPU index %d", index)
		}
		seen[index] = struct{}{}
		total, err := parseMiB(fields[1])
		if err != nil {
			return Snapshot{}, fmt.Errorf("telemetry: row %d total: %w", i+1, err)
		}
		used, err := parseMiB(fields[2])
		if err != nil {
			return Snapshot{}, fmt.Errorf("telemetry: row %d used: %w", i+1, err)
		}
		free, err := parseMiB(fields[3])
		if err != nil {
			return Snapshot{}, fmt.Errorf("telemetry: row %d free: %w", i+1, err)
		}
		snapshot.Cards = append(snapshot.Cards, Card{
			ID:              fmt.Sprintf("card-%d", index),
			Node:            node,
			Form:            form,
			SliceCount:      sliceCount,
			MemoryMiB:       total,
			UsedMiB:         used,
			FreeMiB:         free,
			SampledAtMillis: nowMillis,
		})
	}
	if len(snapshot.Cards) == 0 {
		return Snapshot{}, fmt.Errorf("telemetry: nvidia-smi returned no GPUs")
	}
	return snapshot, nil
}

func parseMiB(value string) (int64, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimSuffix(value, "MiB")
	value = strings.TrimSpace(value)
	return strconv.ParseInt(value, 10, 64)
}
