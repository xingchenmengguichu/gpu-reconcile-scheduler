package extender

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const maxInventoryBytes = 4 << 20

// Inventory is the optional UID-to-card view used to evaluate meta victims.
// A scheduler that sends only victim UIDs cannot be evaluated against a card
// without an external inventory; without one, the node is passed through.
type Inventory struct {
	SampledAtMillis int64          `json:"sampled_at_millis"`
	Pods            []InventoryPod `json:"pods"`
}

// InventoryPod is one live pod placement.
type InventoryPod struct {
	UID       string `json:"uid"`
	Card      string `json:"card"`
	Slices    int    `json:"slices"`
	MemoryMiB int64  `json:"memory_mib"`
}

type inventoryEntry struct {
	cardID string
	pod    model.Pod
}

func loadInventory(path string, nowMillis, maxAgeMillis int64) (map[string]inventoryEntry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("extender: no pod inventory configured")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxInventoryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInventoryBytes {
		return nil, fmt.Errorf("extender: pod inventory exceeds %d bytes", maxInventoryBytes)
	}
	var inventory Inventory
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&inventory); err != nil {
		return nil, fmt.Errorf("extender: pod inventory: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("extender: pod inventory must contain one JSON object")
		}
		return nil, fmt.Errorf("extender: pod inventory: %w", err)
	}
	if inventory.SampledAtMillis <= 0 {
		return nil, fmt.Errorf("extender: pod inventory has no sample timestamp")
	}
	if nowMillis > 0 && inventory.SampledAtMillis > nowMillis {
		return nil, fmt.Errorf("extender: pod inventory is from the future")
	}
	if maxAgeMillis > 0 && nowMillis-inventory.SampledAtMillis > maxAgeMillis {
		return nil, fmt.Errorf("extender: pod inventory is stale")
	}
	entries := make(map[string]inventoryEntry, len(inventory.Pods))
	for i, pod := range inventory.Pods {
		uid := strings.TrimSpace(pod.UID)
		card := strings.TrimSpace(pod.Card)
		if uid == "" || card == "" {
			return nil, fmt.Errorf("extender: inventory pod %d has an empty uid or card", i)
		}
		if pod.Slices < 0 || pod.MemoryMiB < 0 {
			return nil, fmt.Errorf("extender: inventory pod %q has a negative resource", uid)
		}
		if _, duplicate := entries[uid]; duplicate {
			return nil, fmt.Errorf("extender: duplicate inventory uid %q", uid)
		}
		entries[uid] = inventoryEntry{
			cardID: card,
			pod:    model.Pod{ID: uid, Slices: pod.Slices, MemoryMiB: pod.MemoryMiB},
		}
	}
	return entries, nil
}
