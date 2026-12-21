package telemetry

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Parse converts nvidia-smi CSV rows into a snapshot. The input is the output
// of:
//
//	nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free \
//	  --format=csv,noheader,nounits
//
// Optional 6-column rows may append uuid,pci.bus_id to carry stable device
// identity; 4-column legacy rows remain unchanged. The card ID is
// "<node>/card-<index>" so the same GPU index on different nodes cannot
// collide when snapshots are merged. It is not stable across GPU reordering or
// MIG mode changes; the optional identity fields are additive and never rewrite
// the ID.
//
// Parse stamps every card with time.Now() at parse time. A caller that reads or
// replays input of unknown age must capture the sample time before reading and
// call ParseAt so delayed input cannot appear fresh.
func Parse(output, node, form string, sliceCount int) (Snapshot, error) {
	return ParseAt(output, node, form, sliceCount, time.Now().UnixMilli())
}

// ParseAt is Parse with an injected clock.
func ParseAt(output, node, form string, sliceCount int, nowMillis int64) (Snapshot, error) {
	node = strings.TrimSpace(node)
	if err := validateSnapshotNode(node); err != nil {
		return Snapshot{}, fmt.Errorf("telemetry: %w", err)
	}
	if form == "" {
		form = string(model.FormTimeSlice)
	}
	switch model.Form(form) {
	case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
	default:
		return Snapshot{}, fmt.Errorf("telemetry: unknown form %q", form)
	}
	if sliceCount <= 0 {
		return Snapshot{}, fmt.Errorf("telemetry: slice count must be > 0")
	}
	if nowMillis <= 0 {
		return Snapshot{}, fmt.Errorf("telemetry: sample timestamp must be > 0")
	}
	snapshot := Snapshot{SampledAtMillis: nowMillis}
	seen := make(map[int]struct{})
	for i, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 4 && len(fields) != 6 {
			return Snapshot{}, fmt.Errorf("telemetry: row %d has %d fields, want 4 or 6", i+1, len(fields))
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
		var uuid, pciAddress string
		if len(fields) == 6 {
			uuid = strings.TrimSpace(fields[4])
			pciAddress = strings.TrimSpace(fields[5])
			if uuid == "" {
				return Snapshot{}, fmt.Errorf("telemetry: row %d has an empty uuid", i+1)
			}
			if pciAddress == "" {
				return Snapshot{}, fmt.Errorf("telemetry: row %d has an empty pci address", i+1)
			}
			if err := model.ValidateCardUUID(uuid); err != nil {
				return Snapshot{}, fmt.Errorf("telemetry: row %d: %w", i+1, err)
			}
			if err := model.ValidateCardPCIAddress(pciAddress); err != nil {
				return Snapshot{}, fmt.Errorf("telemetry: row %d: %w", i+1, err)
			}
		}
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
		if total <= 0 || used < 0 || free < 0 {
			return Snapshot{}, fmt.Errorf("telemetry: row %d has invalid memory values total=%d used=%d free=%d", i+1, total, used, free)
		}
		if !model.ValidMemorySplit(total, free, used) {
			return Snapshot{}, fmt.Errorf("telemetry: row %d memory split is inconsistent: total=%d used=%d free=%d", i+1, total, used, free)
		}
		snapshot.Cards = append(snapshot.Cards, Card{
			ID:              fmt.Sprintf("%s/card-%d", node, index),
			Node:            node,
			UUID:            uuid,
			PCIAddress:      pciAddress,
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
	if err := validateSnapshotCardIdentities(snapshot.Cards); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func parseMiB(value string) (int64, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimSuffix(value, "MiB")
	value = strings.TrimSpace(value)
	return strconv.ParseInt(value, 10, 64)
}
