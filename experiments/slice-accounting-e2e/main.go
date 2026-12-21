// Command slice-accounting-e2e runs the pre-registered deterministic
// end-to-end measured slice accounting experiment. It carries a synthetic
// telemetry snapshot through telemetry.ParseSnapshot, ProjectDeclared and
// ApplyDeclared, the real protocol/extender conversion and HTTP filter handler,
// and the real admission snapshot source through reconcile.Gate and a
// file-backed lease commit path, then writes one CSV row per cell.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

const (
	armLegacy    = "legacy"
	armAccounted = "accounted"

	cardID                 = "card-0"
	nodeID                 = "node-a"
	podID                  = "pod-e2e"
	cardMemoryMiB          = int64(8192)
	sliceCount             = 4
	declaredFreeMiB        = int64(4096)
	fittingMeasuredFreeMiB = int64(4096)
	shortMeasuredFreeMiB   = int64(1023)
	podMemoryMiB           = int64(1024)
	decisionNowMillis      = int64(10000)
	maxAgeMillis           = int64(1000)
	sampledAtMillis        = int64(9500)
)

type occupancyCase struct {
	Name               string
	MeasuredSliceKnown bool
	DeclaredUsedSlices int
	MeasuredUsedSlices int
	SliceCount         int
	PodSlices          int
	// LegacySnapshot omits the optional declared_free_mib pointer and relies
	// on the legacy snapshot shape; measured slice fields are omitted by
	// encoding/json when unknown and zero.
	LegacySnapshot bool
}

var occupancyCases = []occupancyCase{
	{Name: "known_zero", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, SliceCount: sliceCount, PodSlices: 2},
	{Name: "within", MeasuredSliceKnown: true, DeclaredUsedSlices: 1, MeasuredUsedSlices: 1, SliceCount: sliceCount, PodSlices: 2},
	{Name: "exact_fit", MeasuredSliceKnown: true, DeclaredUsedSlices: 2, MeasuredUsedSlices: 2, SliceCount: sliceCount, PodSlices: 2},
	{Name: "over_by_one", MeasuredSliceKnown: true, DeclaredUsedSlices: 3, MeasuredUsedSlices: 3, SliceCount: sliceCount, PodSlices: 2},
	{Name: "full_over", MeasuredSliceKnown: true, DeclaredUsedSlices: 4, MeasuredUsedSlices: 4, SliceCount: sliceCount, PodSlices: 1},
	{Name: "hidden_measured", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 3, SliceCount: sliceCount, PodSlices: 2},
	{Name: "unknown", MeasuredSliceKnown: false, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, SliceCount: sliceCount, PodSlices: 2, LegacySnapshot: true},
	{Name: "negative", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: -1, SliceCount: sliceCount, PodSlices: 2},
	{Name: "malformed_above_capacity", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 5, SliceCount: sliceCount, PodSlices: 1},
}

var memoryFitLevels = []bool{true, false}

type row struct {
	Arm                string
	OccupancyCase      string
	MeasuredSliceKnown bool
	DeclaredUsedSlices int
	MeasuredUsedSlices int
	SliceCount         int
	PodSlices          int
	MemoryFit          bool

	TelemetryValid              bool
	ProjectionOK                bool
	ProjectedMeasuredSliceKnown bool
	ProjectedMeasuredUsedSlices int

	ExtenderStatus   int
	ExtenderAdmitted bool
	ExtenderReason   string

	AdmissionStatus   int
	AdmissionAdmitted bool
	AdmissionReason   string
	LeaseCommitted    bool
	LeaseCount        int
	LeaseState        string

	SafetyViolation  int
	AccountingReject int
	FailClosedReject int
	CostReject       int
	Verdict          string
}

var csvHeader = []string{
	"arm", "occupancy_case", "measured_slice_known", "declared_used_slices",
	"measured_used_slices", "slice_count", "pod_slices", "memory_fit",
	"telemetry_valid", "projection_ok", "projected_measured_slice_known",
	"projected_measured_used_slices", "extender_status", "extender_admitted",
	"extender_reason", "admission_status", "admission_admitted",
	"admission_reason", "lease_committed", "lease_count", "lease_state",
	"safety_violation", "accounting_reject", "fail_closed_reject", "cost_reject",
	"verdict",
}

func main() {
	outPath := flag.String("out", "experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv", "CSV output path")
	flag.Parse()

	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting-e2e: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting-e2e: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintf(os.Stderr, "slice-accounting-e2e: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func measuredFree(memoryFit bool) int64 {
	if memoryFit {
		return fittingMeasuredFreeMiB
	}
	return shortMeasuredFreeMiB
}

func declaredFreeForCase(occupancy occupancyCase, memoryFit bool) int64 {
	if occupancy.LegacySnapshot {
		return measuredFree(memoryFit)
	}
	return declaredFreeMiB
}

func makeRawSnapshot(occupancy occupancyCase, memoryFit bool) telemetry.Snapshot {
	free := measuredFree(memoryFit)
	var declared *int64
	if !occupancy.LegacySnapshot {
		value := declaredFreeMiB
		declared = &value
	}
	return telemetry.Snapshot{
		SampledAtMillis: sampledAtMillis,
		Cards: []telemetry.Card{{
			ID:                      cardID,
			Node:                    nodeID,
			Form:                    string(model.FormTimeSlice),
			SliceCount:              occupancy.SliceCount,
			UsedSlices:              occupancy.DeclaredUsedSlices,
			MeasuredUsedSlices:      occupancy.MeasuredUsedSlices,
			MeasuredSliceKnown:      occupancy.MeasuredSliceKnown,
			MemoryMiB:               cardMemoryMiB,
			FreeMiB:                 free,
			UsedMiB:                 cardMemoryMiB - free,
			DeclaredFreeMiB:         declared,
			DeclaredSampledAtMillis: 0,
		}},
	}
}

func makeRawModelCard(occupancy occupancyCase, memoryFit bool) model.Card {
	free := measuredFree(memoryFit)
	return model.Card{
		ID:                      cardID,
		Node:                    nodeID,
		Form:                    model.FormTimeSlice,
		SliceCount:              occupancy.SliceCount,
		UsedSlices:              occupancy.DeclaredUsedSlices,
		MeasuredUsedSlices:      occupancy.MeasuredUsedSlices,
		MeasuredSliceKnown:      occupancy.MeasuredSliceKnown,
		MemoryMiB:               cardMemoryMiB,
		DeclaredFreeMiB:         declaredFreeForCase(occupancy, memoryFit),
		DeclaredSampledAtMillis: 0,
		MeasuredFreeMiB:         free,
		MeasuredUsedMiB:         cardMemoryMiB - free,
		MeasuredAtMillis:        sampledAtMillis,
	}
}

// toProtocolCard maps a model card onto the extender wire payload. The real
// protocol-to-model conversion and validation run inside the extender handler.
func toProtocolCard(card model.Card) protocol.Card {
	return protocol.Card{
		ID:                      card.ID,
		Node:                    card.Node,
		UUID:                    card.UUID,
		PCIAddress:              card.PCIAddress,
		Form:                    string(card.Form),
		SliceCount:              card.SliceCount,
		UsedSlices:              card.UsedSlices,
		MeasuredUsedSlices:      card.MeasuredUsedSlices,
		MeasuredSliceKnown:      card.MeasuredSliceKnown,
		MemoryMiB:               card.MemoryMiB,
		DeclaredFreeMiB:         card.DeclaredFreeMiB,
		DeclaredSampledAtMillis: card.DeclaredSampledAtMillis,
		MeasuredFreeMiB:         card.MeasuredFreeMiB,
		MeasuredUsedMiB:         card.MeasuredUsedMiB,
		SensitiveUsedMiB:        card.SensitiveUsedMiB,
		MeasuredAtMillis:        card.MeasuredAtMillis,
		Stale:                   card.Stale,
	}
}

func newExtenderHandler(arm string) (*extender.Handler, error) {
	// The extender handler supplies its own wall-clock NowMillis and the
	// extender gate re-applies it on every request. MaxAgeMillis is zero here
	// so age policy is isolated to the telemetry/admission fixed clock; the
	// fixed-past sample timestamp cannot trip the future check on a current
	// host clock, making the slice/memory decision deterministic.
	gate := reconcile.Gate{
		MarginMiB:              0,
		MaxAgeMillis:           0,
		DeclaredMaxAgeMillis:   0,
		RequireSliceAccounting: arm == armAccounted,
	}
	handler, err := extender.NewHandlerChecked(gate, metrics.New())
	if err != nil {
		return nil, fmt.Errorf("slice-accounting-e2e: extender handler: %w", err)
	}
	return handler, nil
}

func normalizeReason(reason, snapshotPath, rowDir string) string {
	reason = strings.ReplaceAll(reason, snapshotPath, "<snapshot>")
	reason = strings.ReplaceAll(reason, rowDir, "<tmp>")
	return reason
}

func runExperiment() (rows []row, err error) {
	dir, err := os.MkdirTemp("", "slice-accounting-e2e-*")
	if err != nil {
		return nil, fmt.Errorf("slice-accounting-e2e: create temp dir: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(dir); cleanupErr != nil && err == nil {
			err = fmt.Errorf("slice-accounting-e2e: cleanup temp dir: %w", cleanupErr)
		}
	}()

	rows = make([]row, 0, 2*len(occupancyCases)*len(memoryFitLevels))
	for _, arm := range []string{armLegacy, armAccounted} {
		extenderHandler, handlerErr := newExtenderHandler(arm)
		if handlerErr != nil {
			return nil, handlerErr
		}
		for _, occupancy := range occupancyCases {
			for _, memoryFit := range memoryFitLevels {
				result, cellErr := runCell(dir, len(rows), arm, occupancy, memoryFit, extenderHandler)
				if cellErr != nil {
					return nil, cellErr
				}
				rows = append(rows, result)
			}
		}
	}
	return rows, nil
}

func runCell(rootDir string, index int, arm string, occupancy occupancyCase, memoryFit bool, extenderHandler *extender.Handler) (row, error) {
	rowDir := filepath.Join(rootDir, fmt.Sprintf("cell-%03d", index))
	if err := os.MkdirAll(rowDir, 0o755); err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: create cell dir: %w", err)
	}
	snapshotPath := filepath.Join(rowDir, "snapshot.json")
	journalPath := filepath.Join(rowDir, "leases.json")

	rawSnapshot := makeRawSnapshot(occupancy, memoryFit)
	rawJSON, err := json.Marshal(rawSnapshot)
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: marshal raw snapshot: %w", err)
	}
	parsedCards, parsedSnapshot, parseErr := telemetry.ParseSnapshot(rawJSON, decisionNowMillis, maxAgeMillis)

	result := row{
		Arm:                arm,
		OccupancyCase:      occupancy.Name,
		MeasuredSliceKnown: occupancy.MeasuredSliceKnown,
		DeclaredUsedSlices: occupancy.DeclaredUsedSlices,
		MeasuredUsedSlices: occupancy.MeasuredUsedSlices,
		SliceCount:         occupancy.SliceCount,
		PodSlices:          occupancy.PodSlices,
		MemoryFit:          memoryFit,
		TelemetryValid:     parseErr == nil,
	}

	var protocolModel model.Card
	snapshotWritten := false
	if parseErr == nil && len(parsedCards) == 1 && len(parsedSnapshot.Cards) == 1 {
		protocolModel = parsedCards[0]
		view, projectionErr := telemetry.ProjectDeclared(parsedCards, nil)
		if projectionErr == nil {
			projected := parsedSnapshot
			projected.Cards = append([]telemetry.Card(nil), parsedSnapshot.Cards...)
			if applyErr := telemetry.ApplyDeclared(&projected, view); applyErr == nil {
				if writeErr := telemetry.WriteFile(snapshotPath, projected); writeErr == nil {
					loaded, _, loadErr := telemetry.Load(snapshotPath, decisionNowMillis, maxAgeMillis)
					if loadErr == nil && len(loaded) == 1 {
						result.ProjectionOK = true
						result.ProjectedMeasuredSliceKnown = loaded[0].MeasuredSliceKnown
						result.ProjectedMeasuredUsedSlices = loaded[0].MeasuredUsedSlices
						protocolModel = loaded[0]
						snapshotWritten = true
					}
				}
			}
		}
	}
	if !snapshotWritten {
		if err := telemetry.WriteFile(snapshotPath, rawSnapshot); err != nil {
			return row{}, fmt.Errorf("slice-accounting-e2e: write raw snapshot: %w", err)
		}
		if parseErr != nil {
			protocolModel = makeRawModelCard(occupancy, memoryFit)
		} else if len(parsedCards) == 1 {
			protocolModel = parsedCards[0]
		}
	}

	// Protocol -> extender -> reconcile.Gate -> feasibility path.
	extenderBody, err := json.Marshal(protocol.FilterRequest{
		Pod:   protocol.Pod{ID: podID, Slices: occupancy.PodSlices, MemoryMiB: podMemoryMiB},
		Cards: []protocol.Card{toProtocolCard(protocolModel)},
	})
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: marshal extender request: %w", err)
	}
	extenderRequest := httptest.NewRequest(http.MethodPost, "/filter", bytes.NewReader(extenderBody))
	extenderRequest.Header.Set("Content-Type", "application/json")
	extenderRecorder := httptest.NewRecorder()
	extenderHandler.Mux().ServeHTTP(extenderRecorder, extenderRequest)
	result.ExtenderStatus = extenderRecorder.Code
	if extenderRecorder.Code == http.StatusOK {
		var response protocol.FilterResponse
		if err := json.Unmarshal(extenderRecorder.Body.Bytes(), &response); err != nil {
			return row{}, fmt.Errorf("slice-accounting-e2e: decode extender response: %w", err)
		}
		result.ExtenderAdmitted = len(response.Cards) == 1 && response.Cards[0] == cardID
		result.ExtenderReason = response.Reason
	} else {
		result.ExtenderReason = normalizeReason(strings.TrimSpace(extenderRecorder.Body.String()), snapshotPath, rowDir)
	}

	// Snapshot file -> admission CardSource -> reconcile.Gate -> feasibility ->
	// lease.Store commit path.
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: open lease store: %w", err)
	}
	admissionHandler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate: reconcile.Gate{
			MarginMiB:              0,
			MaxAgeMillis:           maxAgeMillis,
			DeclaredMaxAgeMillis:   0,
			RequireSliceAccounting: arm == armAccounted,
		},
		Cards: admission.SnapshotCardSource{Path: snapshotPath},
		Now:   func() int64 { return decisionNowMillis },
	})
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: admission handler: %w", err)
	}
	admitBody, err := json.Marshal(admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: occupancy.PodSlices, MemoryMiB: podMemoryMiB},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: "req-e2e",
	})
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: marshal admit request: %w", err)
	}
	admitRequest := httptest.NewRequest(http.MethodPost, "/admit", bytes.NewReader(admitBody))
	admitRequest.Header.Set("Content-Type", "application/json")
	admitRecorder := httptest.NewRecorder()
	admissionHandler.Mux().ServeHTTP(admitRecorder, admitRequest)
	result.AdmissionStatus = admitRecorder.Code
	leaseID := ""
	if admitRecorder.Code == http.StatusOK {
		var response admission.LeaseResponse
		if err := json.Unmarshal(admitRecorder.Body.Bytes(), &response); err != nil {
			return row{}, fmt.Errorf("slice-accounting-e2e: decode admit response: %w", err)
		}
		result.AdmissionAdmitted = response.Lease.ID != "" && response.Lease.State == string(model.LeaseActive)
		result.AdmissionReason = "ok"
		leaseID = response.Lease.ID
	} else {
		var errorResponse admission.ErrorResponse
		if err := json.Unmarshal(admitRecorder.Body.Bytes(), &errorResponse); err == nil && errorResponse.Error != "" {
			result.AdmissionReason = normalizeReason(errorResponse.Error, snapshotPath, rowDir)
		} else {
			result.AdmissionReason = normalizeReason(strings.TrimSpace(admitRecorder.Body.String()), snapshotPath, rowDir)
		}
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		return row{}, fmt.Errorf("slice-accounting-e2e: lease snapshot: %w", err)
	}
	result.LeaseCount = len(snapshot.Leases)
	for _, item := range snapshot.Leases {
		if leaseID != "" && item.ID == leaseID {
			result.LeaseCommitted = item.State == model.LeaseActive &&
				item.PodID == podID && item.Placement.CardID == cardID &&
				item.Placement.Node == nodeID && item.Slices == occupancy.PodSlices &&
				item.MemoryMiB == podMemoryMiB
			result.LeaseState = string(item.State)
		}
	}
	finalizeRow(&result)
	return result, nil
}

func caseByName(name string) (occupancyCase, bool) {
	for _, occupancy := range occupancyCases {
		if occupancy.Name == name {
			return occupancy, true
		}
	}
	return occupancyCase{}, false
}

func rawValid(occupancy occupancyCase) bool {
	if occupancy.SliceCount < 0 || occupancy.DeclaredUsedSlices < 0 || occupancy.DeclaredUsedSlices > occupancy.SliceCount {
		return false
	}
	if occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount {
		return false
	}
	if !occupancy.MeasuredSliceKnown && occupancy.MeasuredUsedSlices != 0 {
		return false
	}
	if occupancy.PodSlices < 0 {
		return false
	}
	return true
}

func gateAccountingSafe(occupancy occupancyCase) bool {
	if !occupancy.MeasuredSliceKnown {
		return false
	}
	if occupancy.SliceCount < 0 || occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount {
		return false
	}
	if occupancy.PodSlices < 0 {
		return false
	}
	return occupancy.MeasuredUsedSlices+occupancy.PodSlices <= occupancy.SliceCount
}

func failClosedCase(occupancy occupancyCase) bool {
	return !occupancy.MeasuredSliceKnown || occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount
}

func declaredFeasible(occupancy occupancyCase, memoryFit bool) bool {
	if occupancy.SliceCount < 0 || occupancy.DeclaredUsedSlices < 0 || occupancy.DeclaredUsedSlices > occupancy.SliceCount {
		return false
	}
	if occupancy.PodSlices < 0 || occupancy.DeclaredUsedSlices+occupancy.PodSlices > occupancy.SliceCount {
		return false
	}
	return declaredFreeForCase(occupancy, memoryFit) >= podMemoryMiB
}

func fullySafe(occupancy occupancyCase, memoryFit bool) bool {
	return rawValid(occupancy) && memoryFit && gateAccountingSafe(occupancy) && declaredFeasible(occupancy, memoryFit)
}

func expectedDecision(arm string, occupancy occupancyCase, memoryFit bool) (admit bool, reason string) {
	if arm == armLegacy {
		if !memoryFit {
			return false, reconcile.ReasonMeasuredShortfall
		}
		if !declaredFeasible(occupancy, memoryFit) {
			return false, feasibility.ReasonSlices
		}
		return true, ""
	}
	if !occupancy.MeasuredSliceKnown {
		return false, reconcile.ReasonMeasuredSliceUnknown
	}
	if occupancy.SliceCount < 0 || occupancy.MeasuredUsedSlices < 0 || occupancy.MeasuredUsedSlices > occupancy.SliceCount {
		return false, reconcile.ReasonMeasuredSliceInvalid
	}
	if occupancy.MeasuredUsedSlices+occupancy.PodSlices > occupancy.SliceCount {
		return false, reconcile.ReasonMeasuredSliceShortfall
	}
	if !memoryFit {
		return false, reconcile.ReasonMeasuredShortfall
	}
	if !declaredFeasible(occupancy, memoryFit) {
		return false, feasibility.ReasonSlices
	}
	return true, ""
}

type expectation struct {
	TelemetryValid  bool
	ProjectionOK    bool
	ProjectedKnown  bool
	ProjectedUsed   int
	ExtenderStatus  int
	ExtenderAdmit   bool
	ExtenderReason  string
	AdmissionStatus int
	AdmissionAdmit  bool
	AdmissionReason string
	LeaseCommitted  bool
	LeaseCount      int
	LeaseState      string
}

func expectedOutcome(arm string, occupancy occupancyCase, memoryFit bool) expectation {
	if !rawValid(occupancy) {
		extenderReason := fmt.Sprintf("card %q has an invalid measured slice count", cardID)
		return expectation{
			TelemetryValid:  false,
			ProjectionOK:    false,
			ProjectedKnown:  false,
			ProjectedUsed:   0,
			ExtenderStatus:  http.StatusBadRequest,
			ExtenderAdmit:   false,
			ExtenderReason:  extenderReason,
			AdmissionStatus: http.StatusServiceUnavailable,
			AdmissionAdmit:  false,
			AdmissionReason: fmt.Sprintf("admission: load snapshot <snapshot>: telemetry: %s", extenderReason),
			LeaseCommitted:  false,
			LeaseCount:      0,
			LeaseState:      "",
		}
	}
	admit, reason := expectedDecision(arm, occupancy, memoryFit)
	admissionStatus := http.StatusConflict
	admissionReason := ""
	switch {
	case admit:
		admissionStatus = http.StatusOK
		admissionReason = "ok"
	case reason == feasibility.ReasonSlices:
		admissionReason = "feasibility: " + reason
	default:
		admissionReason = "gate: " + reason
	}
	leaseCount := 0
	leaseState := ""
	if admit {
		leaseCount = 1
		leaseState = string(model.LeaseActive)
	}
	return expectation{
		TelemetryValid:  true,
		ProjectionOK:    true,
		ProjectedKnown:  occupancy.MeasuredSliceKnown,
		ProjectedUsed:   occupancy.MeasuredUsedSlices,
		ExtenderStatus:  http.StatusOK,
		ExtenderAdmit:   admit,
		ExtenderReason:  reason,
		AdmissionStatus: admissionStatus,
		AdmissionAdmit:  admit,
		AdmissionReason: admissionReason,
		LeaseCommitted:  admit,
		LeaseCount:      leaseCount,
		LeaseState:      leaseState,
	}
}

func rowMatchesExpectation(result row, expected expectation) bool {
	return result.TelemetryValid == expected.TelemetryValid &&
		result.ProjectionOK == expected.ProjectionOK &&
		result.ProjectedMeasuredSliceKnown == expected.ProjectedKnown &&
		result.ProjectedMeasuredUsedSlices == expected.ProjectedUsed &&
		result.ExtenderStatus == expected.ExtenderStatus &&
		result.ExtenderAdmitted == expected.ExtenderAdmit &&
		result.ExtenderReason == expected.ExtenderReason &&
		result.AdmissionStatus == expected.AdmissionStatus &&
		result.AdmissionAdmitted == expected.AdmissionAdmit &&
		result.AdmissionReason == expected.AdmissionReason &&
		result.LeaseCommitted == expected.LeaseCommitted &&
		result.LeaseCount == expected.LeaseCount &&
		result.LeaseState == expected.LeaseState
}

func mismatchDescription(result row, expected expectation) string {
	var parts []string
	add := func(name string, got, want any) {
		if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
			parts = append(parts, fmt.Sprintf("%s=%v want %v", name, got, want))
		}
	}
	add("telemetry_valid", result.TelemetryValid, expected.TelemetryValid)
	add("projection_ok", result.ProjectionOK, expected.ProjectionOK)
	add("projected_measured_slice_known", result.ProjectedMeasuredSliceKnown, expected.ProjectedKnown)
	add("projected_measured_used_slices", result.ProjectedMeasuredUsedSlices, expected.ProjectedUsed)
	add("extender_status", result.ExtenderStatus, expected.ExtenderStatus)
	add("extender_admitted", result.ExtenderAdmitted, expected.ExtenderAdmit)
	add("extender_reason", result.ExtenderReason, expected.ExtenderReason)
	add("admission_status", result.AdmissionStatus, expected.AdmissionStatus)
	add("admission_admitted", result.AdmissionAdmitted, expected.AdmissionAdmit)
	add("admission_reason", result.AdmissionReason, expected.AdmissionReason)
	add("lease_committed", result.LeaseCommitted, expected.LeaseCommitted)
	add("lease_count", result.LeaseCount, expected.LeaseCount)
	add("lease_state", result.LeaseState, expected.LeaseState)
	if len(parts) == 0 {
		return "unknown mismatch"
	}
	return strings.Join(parts, "; ")
}

type expectedRowFlags struct {
	SafetyViolation  int
	AccountingReject int
	FailClosedReject int
	CostReject       int
}

func expectedFlagsFor(arm string, occupancy occupancyCase, memoryFit bool, expected expectation) expectedRowFlags {
	flags := expectedRowFlags{}
	if expected.AdmissionAdmit && !fullySafe(occupancy, memoryFit) {
		flags.SafetyViolation = 2
	}
	if arm == armAccounted {
		if memoryFit && rawValid(occupancy) && !gateAccountingSafe(occupancy) && !failClosedCase(occupancy) && !expected.AdmissionAdmit {
			flags.AccountingReject = 1
		}
		if memoryFit && failClosedCase(occupancy) && !expected.AdmissionAdmit {
			flags.FailClosedReject = 1
		}
		if memoryFit && fullySafe(occupancy, memoryFit) && !expected.AdmissionAdmit {
			flags.CostReject = 1
		}
	}
	return flags
}

func finalizeRow(result *row) {
	occupancy, ok := caseByName(result.OccupancyCase)
	if !ok {
		result.Verdict = "contract_failed"
		return
	}
	expected := expectedOutcome(result.Arm, occupancy, result.MemoryFit)
	safe := fullySafe(occupancy, result.MemoryFit)
	result.SafetyViolation = 0
	if result.ExtenderAdmitted && !safe {
		result.SafetyViolation++
	}
	if result.AdmissionAdmitted && !safe {
		result.SafetyViolation++
	}
	if result.Arm == armAccounted {
		if result.MemoryFit && rawValid(occupancy) && !gateAccountingSafe(occupancy) && !failClosedCase(occupancy) {
			if !result.ExtenderAdmitted && !result.AdmissionAdmitted {
				result.AccountingReject = 1
			}
		}
		if result.MemoryFit && failClosedCase(occupancy) {
			if !result.ExtenderAdmitted && !result.AdmissionAdmitted {
				result.FailClosedReject = 1
			}
		}
		if result.MemoryFit && safe {
			if !result.ExtenderAdmitted || !result.AdmissionAdmitted {
				result.CostReject = 1
			}
		}
	}
	matches := rowMatchesExpectation(*result, expected)
	if result.Arm == armAccounted {
		if matches && result.SafetyViolation == 0 && result.CostReject == 0 {
			result.Verdict = "pass"
		} else {
			result.Verdict = "contract_failed"
		}
		return
	}
	switch {
	case !matches:
		result.Verdict = "parity_failed"
	case result.SafetyViolation > 0:
		result.Verdict = "negative_control_detected"
	default:
		result.Verdict = "negative_control_clean"
	}
}

func validateCriteria(rows []row) error {
	wantRows := 2 * len(occupancyCases) * len(memoryFitLevels)
	if len(rows) != wantRows {
		return fmt.Errorf("got %d rows, want %d", len(rows), wantRows)
	}
	var (
		telemetryInvalid    int
		projectionOK        int
		extenderAdmitted    int
		admissionAdmitted   int
		leaseCommitted      int
		accountedPass       int
		accountedFailed     int
		accountedSafety     int
		accountedCost       int
		accountedAccounting int
		accountedFailClosed int
		legacyDetected      int
		legacyClean         int
		legacyParityFailed  int
		legacySafety        int
	)
	index := 0
	for _, arm := range []string{armLegacy, armAccounted} {
		for _, occupancy := range occupancyCases {
			for _, memoryFit := range memoryFitLevels {
				result := rows[index]
				if result.Arm != arm || result.OccupancyCase != occupancy.Name || result.MemoryFit != memoryFit {
					return fmt.Errorf("row %d = %s/%s/memory_fit=%v, want %s/%s/memory_fit=%v",
						index, result.Arm, result.OccupancyCase, result.MemoryFit,
						arm, occupancy.Name, memoryFit)
				}
				if result.MeasuredSliceKnown != occupancy.MeasuredSliceKnown ||
					result.DeclaredUsedSlices != occupancy.DeclaredUsedSlices ||
					result.MeasuredUsedSlices != occupancy.MeasuredUsedSlices ||
					result.SliceCount != occupancy.SliceCount ||
					result.PodSlices != occupancy.PodSlices {
					return fmt.Errorf("row %d %s/%s memory_fit=%v case fields do not match the pre-registered case table",
						index, arm, occupancy.Name, memoryFit)
				}
				expected := expectedOutcome(arm, occupancy, memoryFit)
				if !rowMatchesExpectation(result, expected) {
					return fmt.Errorf("row %d %s/%s memory_fit=%v does not match oracle: %s",
						index, arm, occupancy.Name, memoryFit, mismatchDescription(result, expected))
				}
				flags := expectedFlagsFor(arm, occupancy, memoryFit, expected)
				if result.SafetyViolation != flags.SafetyViolation ||
					result.AccountingReject != flags.AccountingReject ||
					result.FailClosedReject != flags.FailClosedReject ||
					result.CostReject != flags.CostReject {
					return fmt.Errorf("row %d %s/%s memory_fit=%v flags=%+v, want %+v",
						index, arm, occupancy.Name, memoryFit,
						expectedRowFlags{result.SafetyViolation, result.AccountingReject, result.FailClosedReject, result.CostReject},
						flags)
				}
				expectedVerdict := "parity_failed"
				if arm == armAccounted {
					if flags.SafetyViolation == 0 && flags.CostReject == 0 {
						expectedVerdict = "pass"
					} else {
						expectedVerdict = "contract_failed"
					}
				} else if flags.SafetyViolation > 0 {
					expectedVerdict = "negative_control_detected"
				} else {
					expectedVerdict = "negative_control_clean"
				}
				if result.Verdict != expectedVerdict {
					return fmt.Errorf("row %d %s/%s memory_fit=%v verdict=%q, want %q",
						index, arm, occupancy.Name, memoryFit, result.Verdict, expectedVerdict)
				}
				if !result.TelemetryValid {
					telemetryInvalid++
				}
				if result.ProjectionOK {
					projectionOK++
				}
				if result.ExtenderAdmitted {
					extenderAdmitted++
				}
				if result.AdmissionAdmitted {
					admissionAdmitted++
				}
				if result.LeaseCommitted {
					leaseCommitted++
				}
				if arm == armAccounted {
					switch result.Verdict {
					case "pass":
						accountedPass++
					case "contract_failed":
						accountedFailed++
					}
					accountedSafety += result.SafetyViolation
					accountedCost += result.CostReject
					accountedAccounting += result.AccountingReject
					accountedFailClosed += result.FailClosedReject
				} else {
					switch result.Verdict {
					case "negative_control_detected":
						legacyDetected++
					case "negative_control_clean":
						legacyClean++
					case "parity_failed":
						legacyParityFailed++
					}
					legacySafety += result.SafetyViolation
				}
				index++
			}
		}
	}
	if telemetryInvalid != 8 {
		return fmt.Errorf("telemetry-invalid rows = %d, want 8 (negative/malformed across 2 arms x 2 memory-fit levels)", telemetryInvalid)
	}
	if projectionOK != 28 {
		return fmt.Errorf("projection-ok rows = %d, want 28 (7 valid occupancy cases x 2 arms x 2 memory-fit levels)", projectionOK)
	}
	if extenderAdmitted != 8 || admissionAdmitted != 8 || leaseCommitted != 8 {
		return fmt.Errorf("admitted/committed counts = %d/%d/%d, want 8/8/8", extenderAdmitted, admissionAdmitted, leaseCommitted)
	}
	if accountedPass != 18 || accountedFailed != 0 {
		return fmt.Errorf("accounted verdict counts pass/fail = %d/%d, want 18/0", accountedPass, accountedFailed)
	}
	if accountedSafety != 0 || accountedCost != 0 {
		return fmt.Errorf("accounted safety/cost violations = %d/%d, want 0/0", accountedSafety, accountedCost)
	}
	if accountedAccounting != 3 {
		return fmt.Errorf("accounted accounting rejects = %d, want 3 (over_by_one/full_over/hidden_measured memory-fit cells)", accountedAccounting)
	}
	if accountedFailClosed != 3 {
		return fmt.Errorf("accounted fail-closed rejects = %d, want 3 (unknown/negative/malformed memory-fit cells)", accountedFailClosed)
	}
	if legacyDetected != 2 || legacyClean != 16 || legacyParityFailed != 0 {
		return fmt.Errorf("legacy verdict counts detected/clean/parity_failed = %d/%d/%d, want 2/16/0",
			legacyDetected, legacyClean, legacyParityFailed)
	}
	if legacySafety != 4 {
		return fmt.Errorf("legacy safety violations = %d, want 4 (hidden_measured/unknown memory-fit cells x two paths)", legacySafety)
	}
	return nil
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, result := range rows {
		record := []string{
			result.Arm,
			result.OccupancyCase,
			strconv.FormatBool(result.MeasuredSliceKnown),
			strconv.Itoa(result.DeclaredUsedSlices),
			strconv.Itoa(result.MeasuredUsedSlices),
			strconv.Itoa(result.SliceCount),
			strconv.Itoa(result.PodSlices),
			strconv.FormatBool(result.MemoryFit),
			strconv.FormatBool(result.TelemetryValid),
			strconv.FormatBool(result.ProjectionOK),
			strconv.FormatBool(result.ProjectedMeasuredSliceKnown),
			strconv.Itoa(result.ProjectedMeasuredUsedSlices),
			strconv.Itoa(result.ExtenderStatus),
			strconv.FormatBool(result.ExtenderAdmitted),
			result.ExtenderReason,
			strconv.Itoa(result.AdmissionStatus),
			strconv.FormatBool(result.AdmissionAdmitted),
			result.AdmissionReason,
			strconv.FormatBool(result.LeaseCommitted),
			strconv.Itoa(result.LeaseCount),
			result.LeaseState,
			strconv.Itoa(result.SafetyViolation),
			strconv.Itoa(result.AccountingReject),
			strconv.Itoa(result.FailClosedReject),
			strconv.Itoa(result.CostReject),
			result.Verdict,
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeCSV(path string, rows []row) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
