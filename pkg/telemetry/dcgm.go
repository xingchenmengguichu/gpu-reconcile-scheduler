package telemetry

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	dcgmFBMetricTotal = "DCGM_FI_DEV_FB_TOTAL"
	dcgmFBMetricFree  = "DCGM_FI_DEV_FB_FREE"
	dcgmFBMetricUsed  = "DCGM_FI_DEV_FB_USED"
)

// DCGMAdapter converts a Prometheus text fixture containing the three
// DCGM framebuffer metrics into a snapshot. It is an offline fixture/source
// adapter for local tests, not a live DCGM/Prometheus scraper.
//
// Each sample must carry a `node` label and either a `gpu` index label or a
// `uuid` label. Byte values are converted to MiB with half-up integer rounding.
// Other metrics in the input are ignored so a fixture can include a realistic
// scrape subset without failing.
type DCGMAdapter struct {
	Node         string
	Form         string
	SliceCount   int
	NowMillis    int64
	MaxAgeMillis int64
	// FallbackSampleMillis is used only when neither an explicit sample
	// timestamp nor a Prometheus line timestamp is present. It lets a live HTTP
	// source stamp the pre-request capture time without changing the contract
	// that an offline Parse with no timestamp fails closed.
	FallbackSampleMillis int64
}

// Parse parses input, optionally taking an explicit sample timestamp in Unix
// milliseconds. A per-line Prometheus timestamp, when present, must agree
// across the selected metrics; if no line timestamp is present, sampledAtMillis
// is required. The result is validated through ParseSnapshot so freshness and
// memory semantics match file snapshots.
func (a DCGMAdapter) Parse(input string, sampledAtMillis int64) ([]model.Card, Snapshot, error) {
	node := strings.TrimSpace(a.Node)
	if node == "" || strings.Contains(node, "/") {
		return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM node %q is invalid", a.Node)
	}
	if a.SliceCount <= 0 {
		return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM slice count must be > 0")
	}
	form := a.Form
	if form == "" {
		form = string(model.FormTimeSlice)
	}
	type cardAccum struct {
		values     map[string]int64
		uuid       string
		pciAddress string
	}
	cards := make(map[string]*cardAccum)
	var lineTimestamp int64

	for lineNo, raw := range strings.Split(input, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		metric, rest, err := splitMetricName(line)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
		}
		if metric != dcgmFBMetricTotal && metric != dcgmFBMetricFree && metric != dcgmFBMetricUsed {
			continue
		}
		labels, value, timestamp, err := parseSampleRest(rest)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
		}
		if timestamp != 0 {
			if lineTimestamp == 0 {
				lineTimestamp = timestamp
			} else if lineTimestamp != timestamp {
				return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d mixes sample timestamps %d and %d", lineNo+1, lineTimestamp, timestamp)
			}
		}
		nodeLabel := strings.TrimSpace(labels["node"])
		if nodeLabel == "" {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d has no node label", lineNo+1)
		}
		if nodeLabel != node {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d belongs to unknown node %q, want %q", lineNo+1, nodeLabel, node)
		}
		uuidLabel := strings.TrimSpace(labels["uuid"])
		if uuidLabel != "" {
			if err := model.ValidateCardUUID(uuidLabel); err != nil {
				return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
			}
		}
		pciBus := strings.TrimSpace(labels["pci_bus_id"])
		pciAddress := strings.TrimSpace(labels["pci_address"])
		if pciBus != "" && pciAddress != "" && pciBus != pciAddress {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d has conflicting pci_bus_id and pci_address labels", lineNo+1)
		}
		if pciBus == "" {
			pciBus = pciAddress
		}
		if pciBus != "" {
			if err := model.ValidateCardPCIAddress(pciBus); err != nil {
				return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
			}
		}
		key := uuidLabel
		if key == "" {
			key = strings.TrimSpace(labels["gpu"])
		}
		if key == "" {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d has neither gpu nor uuid label", lineNo+1)
		}
		id, err := dcgmCardID(node, key)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
		}
		bytes, err := parseDCGMBytes(value)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM line %d: %w", lineNo+1, err)
		}
		card := cards[id]
		if card == nil {
			card = &cardAccum{values: make(map[string]int64, 3)}
			cards[id] = card
		}
		if uuidLabel != "" {
			if card.uuid != "" && card.uuid != uuidLabel {
				return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q has conflicting uuid labels %q and %q", id, card.uuid, uuidLabel)
			}
			card.uuid = uuidLabel
		}
		if pciBus != "" {
			if card.pciAddress != "" && card.pciAddress != pciBus {
				return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q has conflicting pci labels %q and %q", id, card.pciAddress, pciBus)
			}
			card.pciAddress = pciBus
		}
		if _, exists := card.values[metric]; exists {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q has duplicate %s metric", id, metric)
		}
		card.values[metric] = bytes
	}
	if len(cards) == 0 {
		return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM input has no cards")
	}
	timestamp := sampledAtMillis
	if lineTimestamp != 0 {
		if timestamp != 0 && timestamp != lineTimestamp {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM sample timestamp %d conflicts with requested %d", lineTimestamp, timestamp)
		}
		timestamp = lineTimestamp
	} else if timestamp == 0 && a.FallbackSampleMillis > 0 {
		timestamp = a.FallbackSampleMillis
	}
	if timestamp <= 0 {
		return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM sample timestamp must be > 0")
	}
	ids := make([]string, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	snapshot := Snapshot{SampledAtMillis: timestamp, Cards: make([]Card, 0, len(ids))}
	for _, id := range ids {
		values := cards[id].values
		totalBytes, okTotal := values[dcgmFBMetricTotal]
		freeBytes, okFree := values[dcgmFBMetricFree]
		usedBytes, okUsed := values[dcgmFBMetricUsed]
		if !okTotal || !okFree || !okUsed {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q is missing total/free/used metrics", id)
		}
		totalMiB, err := bytesToMiB(totalBytes)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q total: %w", id, err)
		}
		freeMiB, err := bytesToMiB(freeBytes)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q free: %w", id, err)
		}
		usedMiB, err := bytesToMiB(usedBytes)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: DCGM card %q used: %w", id, err)
		}
		snapshot.Cards = append(snapshot.Cards, Card{
			ID: id, Node: node, UUID: cards[id].uuid, PCIAddress: cards[id].pciAddress,
			Form: form, SliceCount: a.SliceCount,
			MemoryMiB: totalMiB, FreeMiB: freeMiB, UsedMiB: usedMiB,
			SampledAtMillis: timestamp,
		})
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: encode DCGM snapshot: %w", err)
	}
	return ParseSnapshot(data, a.NowMillis, a.MaxAgeMillis)
}

func splitMetricName(line string) (metric, rest string, err error) {
	end := strings.IndexAny(line, "{ \t")
	if end < 0 {
		return "", "", fmt.Errorf("missing metric value")
	}
	metric = strings.TrimSpace(line[:end])
	if metric == "" {
		return "", "", fmt.Errorf("missing metric name")
	}
	return metric, strings.TrimSpace(line[end:]), nil
}

func parseSampleRest(rest string) (map[string]string, string, int64, error) {
	labels := make(map[string]string)
	if strings.HasPrefix(rest, "{") {
		end := -1
		inQuote := false
		escaped := false
		for i := 1; i < len(rest); i++ {
			ch := rest[i]
			if inQuote {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					inQuote = false
				}
				continue
			}
			if ch == '"' {
				inQuote = true
				continue
			}
			if ch == '}' {
				end = i
				break
			}
		}
		if end < 0 {
			return nil, "", 0, fmt.Errorf("unterminated label set")
		}
		if err := parseLabels(rest[1:end], labels); err != nil {
			return nil, "", 0, err
		}
		rest = strings.TrimSpace(rest[end+1:])
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 || len(fields) > 2 {
		return nil, "", 0, fmt.Errorf("expected value and optional timestamp, got %q", rest)
	}
	var timestamp int64
	if len(fields) == 2 {
		parsed, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || parsed <= 0 {
			return nil, "", 0, fmt.Errorf("invalid sample timestamp %q", fields[1])
		}
		timestamp = parsed
	}
	return labels, fields[0], timestamp, nil
}

func parseLabels(raw string, labels map[string]string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	start := 0
	inQuote := false
	escaped := false
	parts := make([]string, 0, 4)
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if inQuote {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuote = true
		case ',':
			parts = append(parts, raw[start:i])
			start = i + 1
		}
	}
	parts = append(parts, raw[start:])
	for _, part := range parts {
		part = strings.TrimSpace(part)
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			return fmt.Errorf("malformed label %q", part)
		}
		key := strings.TrimSpace(part[:eq])
		quoted := strings.TrimSpace(part[eq+1:])
		if key == "" || len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
			return fmt.Errorf("malformed label %q", part)
		}
		value, err := strconv.Unquote(quoted)
		if err != nil {
			return fmt.Errorf("malformed label value in %q: %w", part, err)
		}
		if _, duplicate := labels[key]; duplicate {
			return fmt.Errorf("duplicate label %q", key)
		}
		labels[key] = value
	}
	return nil
}

func dcgmCardID(node, key string) (string, error) {
	if key == "" || strings.ContainsAny(key, "/ \t\r\n") {
		return "", fmt.Errorf("invalid card key %q", key)
	}
	if index, err := strconv.Atoi(key); err == nil {
		if index < 0 {
			return "", fmt.Errorf("negative gpu index %d", index)
		}
		return fmt.Sprintf("%s/card-%d", node, index), nil
	}
	return node + "/" + key, nil
}

func parseDCGMBytes(raw string) (int64, error) {
	if raw == "" || strings.ContainsAny(raw, ".eE") {
		return 0, fmt.Errorf("byte value %q must be an integer", raw)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("byte value %q: %w", raw, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("byte value %q must be >= 0", raw)
	}
	return value, nil
}

func bytesToMiB(bytes int64) (int64, error) {
	if bytes < 0 {
		return 0, fmt.Errorf("byte value %d must be >= 0", bytes)
	}
	const mib = int64(1 << 20)
	quotient := bytes / mib
	if bytes%mib >= mib/2 {
		quotient++
	}
	return quotient, nil
}
