package upstreamcomparison

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ScoreMetrics is the protocol metric set computed from one raw event log.
// p95DecisionLatency is in milliseconds and idleOccupancy is in card-seconds.
type ScoreMetrics struct {
	PlacementRate      float64 `json:"placementRate"`
	StartupFailures    int     `json:"startupFailures"`
	Completion         int     `json:"completion"`
	DeadlineMisses     int     `json:"deadlineMisses"`
	P95DecisionLatency float64 `json:"p95DecisionLatency"`
	IdleOccupancy      float64 `json:"idleOccupancy"`
}

const scoreHeader = "timestamp_ms,event,pod_id,latency_ms,idle_ms"

var scoreEvents = map[string]bool{
	"offered":         true,
	"bound":           true,
	"startup_failed":  true,
	"completed":       true,
	"deadline_missed": true,
	"decision":        true,
	"idle":            true,
}

type podState struct {
	offered        bool
	bound          bool
	startupFailed  bool
	completed      bool
	deadlineMissed bool
}

// ScoreLog parses a strict raw event CSV and computes the six protocol
// metrics. Rows must be in non-decreasing timestamp order. Pod events
// (offered, bound, startup_failed, completed, deadline_missed) require a
// pod_id and empty numeric fields; decision requires latency_ms and an empty
// pod_id/idle_ms; idle requires idle_ms and empty pod_id/latency_ms.
//
// deadlineMisses counts offered pods without a completed event, including
// pods that failed startup, explicitly logged deadline_missed, or were never
// bound. Each pod contributes at most once. p95DecisionLatency uses the
// nearest-rank method over decision latency_ms values.
func ScoreLog(reader io.Reader) (ScoreMetrics, error) {
	decoder := csv.NewReader(reader)
	decoder.FieldsPerRecord = -1
	header, err := decoder.Read()
	if err != nil {
		if err == io.EOF {
			return ScoreMetrics{}, fmt.Errorf("upstream score: empty log")
		}
		return ScoreMetrics{}, fmt.Errorf("upstream score: read header: %w", err)
	}
	if strings.Join(header, ",") != scoreHeader {
		return ScoreMetrics{}, fmt.Errorf("upstream score: header must be %q, got %q", scoreHeader, strings.Join(header, ","))
	}

	pods := make(map[string]*podState)
	latencies := make([]int64, 0)
	var idleMillis int64
	previousTimestamp := int64(-1)
	rowNumber := 1
	for {
		record, err := decoder.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %w", rowNumber+1, err)
		}
		rowNumber++
		if len(record) != 5 {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: expected 5 columns, got %d", rowNumber, len(record))
		}
		timestamp, err := parseScoreInt(record[0], "timestamp_ms")
		if err != nil {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %w", rowNumber, err)
		}
		if timestamp < 0 {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: timestamp_ms must be >= 0", rowNumber)
		}
		if timestamp < previousTimestamp {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: timestamp_ms went backwards", rowNumber)
		}
		previousTimestamp = timestamp
		event := strings.TrimSpace(record[1])
		if !scoreEvents[event] {
			return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: unknown event %q", rowNumber, event)
		}
		podID := strings.TrimSpace(record[2])
		latencyRaw := strings.TrimSpace(record[3])
		idleRaw := strings.TrimSpace(record[4])
		switch event {
		case "decision":
			if podID != "" || idleRaw != "" {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: decision requires empty pod_id and idle_ms", rowNumber)
			}
			latency, err := parseScoreInt(latencyRaw, "latency_ms")
			if err != nil {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %w", rowNumber, err)
			}
			if latency < 0 {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: latency_ms must be >= 0", rowNumber)
			}
			latencies = append(latencies, latency)
		case "idle":
			if podID != "" || latencyRaw != "" {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: idle requires empty pod_id and latency_ms", rowNumber)
			}
			idle, err := parseScoreInt(idleRaw, "idle_ms")
			if err != nil {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %w", rowNumber, err)
			}
			if idle < 0 {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: idle_ms must be >= 0", rowNumber)
			}
			if idle > math.MaxInt64-idleMillis {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: idle_ms total overflows", rowNumber)
			}
			idleMillis += idle
		default:
			if podID == "" {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %s requires pod_id", rowNumber, event)
			}
			if latencyRaw != "" || idleRaw != "" {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %s requires empty latency_ms and idle_ms", rowNumber, event)
			}
			state, ok := pods[podID]
			if !ok {
				state = &podState{}
				pods[podID] = state
			}
			if err := applyPodEvent(state, podID, event); err != nil {
				return ScoreMetrics{}, fmt.Errorf("upstream score: row %d: %w", rowNumber, err)
			}
		}
	}
	if len(pods) == 0 {
		return ScoreMetrics{}, fmt.Errorf("upstream score: no pod events")
	}
	if len(latencies) == 0 {
		return ScoreMetrics{}, fmt.Errorf("upstream score: no decision events")
	}
	offered := 0
	bound := 0
	startupFailures := 0
	completion := 0
	deadlineMisses := 0
	for _, state := range pods {
		if !state.offered {
			continue
		}
		offered++
		if state.bound {
			bound++
		}
		if state.startupFailed {
			startupFailures++
		}
		if state.completed {
			completion++
		} else {
			deadlineMisses++
		}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	index := int(math.Ceil(0.95*float64(len(latencies)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(latencies) {
		index = len(latencies) - 1
	}
	return ScoreMetrics{
		PlacementRate:      float64(bound) / float64(offered),
		StartupFailures:    startupFailures,
		Completion:         completion,
		DeadlineMisses:     deadlineMisses,
		P95DecisionLatency: float64(latencies[index]),
		IdleOccupancy:      float64(idleMillis) / 1000,
	}, nil
}

func applyPodEvent(state *podState, podID, event string) error {
	switch event {
	case "offered":
		if state.offered {
			return fmt.Errorf("pod %q has duplicate offered event", podID)
		}
		state.offered = true
	case "bound":
		if !state.offered {
			return fmt.Errorf("pod %q bound before offered", podID)
		}
		if state.bound {
			return fmt.Errorf("pod %q has duplicate bound event", podID)
		}
		if state.completed || state.deadlineMissed {
			return fmt.Errorf("pod %q bound after a terminal event", podID)
		}
		state.bound = true
	case "startup_failed":
		if !state.offered || !state.bound {
			return fmt.Errorf("pod %q startup_failed before offered and bound", podID)
		}
		if state.startupFailed {
			return fmt.Errorf("pod %q has duplicate startup_failed event", podID)
		}
		if state.completed || state.deadlineMissed {
			return fmt.Errorf("pod %q startup_failed after a terminal event", podID)
		}
		state.startupFailed = true
	case "completed":
		if !state.offered || !state.bound {
			return fmt.Errorf("pod %q completed before offered and bound", podID)
		}
		if state.completed {
			return fmt.Errorf("pod %q has duplicate completed event", podID)
		}
		if state.startupFailed {
			return fmt.Errorf("pod %q completed after startup_failed", podID)
		}
		if state.deadlineMissed {
			return fmt.Errorf("pod %q completed after deadline_missed", podID)
		}
		state.completed = true
	case "deadline_missed":
		if !state.offered {
			return fmt.Errorf("pod %q deadline_missed before offered", podID)
		}
		if state.completed {
			return fmt.Errorf("pod %q deadline_missed after completed", podID)
		}
		if state.deadlineMissed {
			return fmt.Errorf("pod %q has duplicate deadline_missed event", podID)
		}
		state.deadlineMissed = true
	}
	return nil
}

func parseScoreInt(raw, field string) (int64, error) {
	if raw == "" {
		return 0, fmt.Errorf("%s is required", field)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not an integer", field, raw)
	}
	return value, nil
}

// ScoreLogFile reads and scores one raw event CSV file.
func ScoreLogFile(path string) (ScoreMetrics, error) {
	if strings.TrimSpace(path) == "" {
		return ScoreMetrics{}, fmt.Errorf("upstream score: log path is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return ScoreMetrics{}, fmt.Errorf("upstream score: open %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	return ScoreLog(file)
}

// MarshalScore renders metrics as indented JSON with a trailing newline.
func MarshalScore(metrics ScoreMetrics) ([]byte, error) {
	data, err := json.MarshalIndent(metrics, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
