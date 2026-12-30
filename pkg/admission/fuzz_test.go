package admission

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	fuzzAdmissionNowMillis           int64 = 1500
	fuzzAdmissionCardMemory          int64 = 2048
	maxFuzzAdmissionOperations             = 12
	fuzzAdmissionSequenceHeaderBytes       = 3
)

func fuzzAdmissionCard() model.Card {
	return model.Card{
		ID:                      "card-a",
		Node:                    "node-a",
		Form:                    model.FormTimeSlice,
		SliceCount:              2,
		UsedSlices:              0,
		MemoryMiB:               fuzzAdmissionCardMemory,
		DeclaredFreeMiB:         fuzzAdmissionCardMemory,
		MeasuredFreeMiB:         1664,
		MeasuredUsedMiB:         fuzzAdmissionCardMemory - 1664,
		MeasuredAtMillis:        1000,
		MeasuredSliceKnown:      true,
		MeasuredUsedSlices:      0,
		DeclaredSampledAtMillis: 1000,
	}
}

// fuzzJournalBackend is a minimal linearizable snapshot backend used only by
// fuzz targets. Each fuzz input starts from an empty backend so accumulated
// leases from earlier inputs cannot turn later inputs into no-ops.
type fuzzJournalBackend struct {
	mutex    sync.Mutex
	data     []byte
	exists   bool
	revision int64
}

func (b *fuzzJournalBackend) Load() ([]byte, int64, bool, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return append([]byte(nil), b.data...), b.revision, b.exists, nil
}

func (b *fuzzJournalBackend) CompareAndSwap(expected int64, data []byte) (int64, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	if expected != b.revision {
		return 0, lease.ErrStaleRevision
	}
	b.data = append([]byte(nil), data...)
	b.exists = true
	b.revision++
	return b.revision, nil
}

func (b *fuzzJournalBackend) CheckWritable() error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return nil
}

func (b *fuzzJournalBackend) Term() uint64 {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return 0
}

func newFuzzAdmissionHandler() (*Handler, *lease.Store, *mutableCardSource, error) {
	store, err := lease.OpenActiveStoreWithBackend(&fuzzJournalBackend{})
	if err != nil {
		return nil, nil, nil, err
	}
	source := &mutableCardSource{cards: []model.Card{fuzzAdmissionCard()}}
	handler, err := NewActiveHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000},
		Cards: source,
		Callers: []Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return fuzzAdmissionNowMillis },
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return handler, store, source, nil
}

func fuzzAdmissionRequest(method, path, rawQuery string, body []byte, token string) *http.Request {
	request := &http.Request{
		Method:        method,
		URL:           &url.URL{Path: path, RawQuery: rawQuery},
		Header:        make(http.Header),
		Host:          "admission.test",
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	if method == http.MethodGet || method == http.MethodHead {
		request.Body = http.NoBody
		request.ContentLength = 0
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return request
}

func fuzzAdmissionToken(mode int) string {
	switch mode {
	case 0:
		return "owner-token"
	case 1:
		return "observer-token"
	case 2:
		return "unknown-token"
	default:
		return ""
	}
}

func checkFuzzLeaseInvariants(t *testing.T, snapshot lease.Snapshot, card model.Card) {
	t.Helper()
	seenIDs := make(map[string]bool, len(snapshot.Leases))
	seenPods := make(map[string]bool)
	seenClaims := make(map[string]bool)
	seenDevices := make(map[string]bool)
	seenAllocations := make(map[string]bool)
	liveSlices := 0
	liveMemory := int64(0)
	for _, current := range snapshot.Leases {
		if current.ID == "" || seenIDs[current.ID] {
			t.Fatalf("invalid or duplicate lease id in snapshot: %+v", current)
		}
		seenIDs[current.ID] = true
		if current.StartMillis < 0 || current.LastActiveMillis < current.StartMillis ||
			current.EndMillis < 0 || current.ActivationMillis < 0 || current.PodBoundMillis < 0 ||
			current.ScheduledStartMillis < 0 || current.ScheduledEndMillis < 0 || current.HardEndMillis < 0 {
			t.Fatalf("lease has inconsistent timestamps: %+v", current)
		}
		if current.ActivationMillis > 0 && current.ActivationMillis < current.StartMillis {
			t.Fatalf("lease activates before start: %+v", current)
		}
		if current.PodBoundMillis > 0 && current.PodBoundMillis < current.StartMillis {
			t.Fatalf("lease pod bind precedes start: %+v", current)
		}
		switch current.State {
		case model.LeasePending:
			if current.ActivationMillis != 0 {
				t.Fatalf("pending lease has an activation timestamp: %+v", current)
			}
		case model.LeaseActive:
			if current.PodID == "" {
				t.Fatalf("active lease has no pod: %+v", current)
			}
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			if current.EndMillis < current.StartMillis {
				t.Fatalf("terminal lease ends before start: %+v", current)
			}
			if current.ActivationMillis > 0 && current.EndMillis < current.ActivationMillis {
				t.Fatalf("terminal lease activates after end: %+v", current)
			}
		default:
			t.Fatalf("lease has unknown state %q: %+v", current.State, current)
		}
		switch current.State {
		case model.LeasePending, model.LeaseActive:
			if current.Slices < 0 || current.MemoryMiB < 0 {
				t.Fatalf("live lease has negative resources: %+v", current)
			}
			liveSlices += current.Slices
			liveMemory += current.MemoryMiB
			if current.PodUID != "" {
				if seenPods[current.PodUID] {
					t.Fatalf("duplicate live pod uid %q", current.PodUID)
				}
				seenPods[current.PodUID] = true
			}
			if current.ClaimID != "" {
				if seenClaims[current.ClaimID] {
					t.Fatalf("duplicate live claim id %q", current.ClaimID)
				}
				seenClaims[current.ClaimID] = true
			}
			if current.DeviceID != "" {
				if seenDevices[current.DeviceID] {
					t.Fatalf("duplicate live device id %q", current.DeviceID)
				}
				seenDevices[current.DeviceID] = true
			}
			if current.AllocationID != "" {
				if seenAllocations[current.AllocationID] {
					t.Fatalf("duplicate live allocation id %q", current.AllocationID)
				}
				seenAllocations[current.AllocationID] = true
			}
		}
	}
	if liveSlices > card.SliceCount || liveMemory > card.MemoryMiB {
		t.Fatalf("live leases overcommit capacity: slices=%d memory=%d card=%+v", liveSlices, liveMemory, card)
	}
}

// checkFuzzStoredEvidence verifies that every persisted evidence record belongs
// to a terminal lease, carries both release facts, echoes the lease identity,
// and is ordered inside the lease lifetime.
func checkFuzzStoredEvidence(t *testing.T, store *lease.Store, snapshot lease.Snapshot) {
	t.Helper()
	byID := make(map[string]model.Lease, len(snapshot.Leases))
	for _, current := range snapshot.Leases {
		byID[current.ID] = current
	}
	activePolicy := store.ActivePolicy()
	for leaseID, record := range store.Manager().TerminalEvidenceSnapshot() {
		target, ok := byID[leaseID]
		if !ok {
			t.Fatalf("stored evidence references missing lease %q: %+v", leaseID, record)
		}
		if target.State != model.LeaseReleased && target.State != model.LeaseExpired && target.State != model.LeaseFailed {
			t.Fatalf("stored evidence references live lease %q: %+v", leaseID, target)
		}
		if !record.PodGone || !record.DeviceReleased {
			t.Fatalf("stored evidence for %q is incomplete: %+v", leaseID, record)
		}
		if record.ObservedAtMillis <= 0 {
			t.Fatalf("stored evidence for %q has non-positive observed_at_millis: %+v", leaseID, record)
		}
		lower := target.StartMillis
		if target.ActivationMillis > lower {
			lower = target.ActivationMillis
		}
		if target.PodBoundMillis > lower {
			lower = target.PodBoundMillis
		}
		if record.ObservedAtMillis < lower || record.ObservedAtMillis > target.EndMillis {
			t.Fatalf("stored evidence for %q observed_at_millis %d outside [%d,%d]", leaseID, record.ObservedAtMillis, lower, target.EndMillis)
		}
		if record.LeaseID != "" && record.LeaseID != target.ID {
			t.Fatalf("stored evidence lease id mismatch: %+v target=%+v", record, target)
		}
		if record.PodUID != "" && record.PodUID != target.PodUID {
			t.Fatalf("stored evidence pod uid mismatch: %+v target=%+v", record, target)
		}
		if record.CardID != "" && record.CardID != target.Placement.CardID {
			t.Fatalf("stored evidence card mismatch: %+v target=%+v", record, target)
		}
		if record.Node != "" && record.Node != target.Placement.Node {
			t.Fatalf("stored evidence node mismatch: %+v target=%+v", record, target)
		}
		if record.DeviceID != "" && record.DeviceID != target.DeviceID {
			t.Fatalf("stored evidence device mismatch: %+v target=%+v", record, target)
		}
		if record.PartitionID != "" && record.PartitionID != target.PartitionID {
			t.Fatalf("stored evidence partition mismatch: %+v target=%+v", record, target)
		}
		if record.ClaimUID != "" && record.ClaimUID != target.ClaimUID {
			t.Fatalf("stored evidence claim UID mismatch: %+v target=%+v", record, target)
		}
		if activePolicy {
			if record.LeaseID == "" || record.PodUID == "" || record.CardID == "" ||
				(target.Placement.Node != "" && record.Node == "") ||
				(target.DeviceID != "" && record.DeviceID == "") ||
				(target.PartitionID != "" && record.PartitionID == "") ||
				(target.ClaimUID != "" && record.ClaimUID == "") {
				t.Fatalf("active-policy evidence for %q is missing identity fields: %+v target=%+v", leaseID, record, target)
			}
		}
	}
}

func checkFuzzLeaseViewMatchesStored(t *testing.T, view LeaseView, stored model.Lease) {
	t.Helper()
	if view.ID != stored.ID || view.PodID != stored.PodID || view.PodUID != stored.PodUID ||
		view.PodBoundMillis != stored.PodBoundMillis ||
		view.CardID != stored.Placement.CardID || view.Node != stored.Placement.Node ||
		view.DeviceID != stored.DeviceID || view.PartitionID != stored.PartitionID ||
		view.ClaimID != stored.ClaimID || view.AllocationID != stored.AllocationID ||
		view.ClaimUID != stored.ClaimUID || view.Source != stored.Source ||
		view.ScheduledStartMillis != stored.ScheduledStartMillis ||
		view.ScheduledEndMillis != stored.ScheduledEndMillis ||
		view.HardEndMillis != stored.HardEndMillis ||
		view.State != string(stored.State) || view.DurationMillis != stored.DurationMillis ||
		view.StartMillis != stored.StartMillis || view.ActivationMillis != stored.ActivationMillis ||
		view.EndMillis != stored.EndMillis || view.LastActiveMillis != stored.LastActiveMillis ||
		view.MemoryMiB != stored.MemoryMiB || view.Slices != stored.Slices ||
		view.Tenant != stored.Tenant || view.Sensitive != stored.Sensitive ||
		view.RequestID != stored.RequestID || view.Caller != stored.Caller {
		t.Fatalf("lease view does not match persisted lease: view=%+v stored=%+v", view, stored)
	}
}

func findFuzzLease(leases []model.Lease, leaseID string) (model.Lease, bool) {
	for _, current := range leases {
		if current.ID == leaseID {
			return current, true
		}
	}
	return model.Lease{}, false
}

type fuzzRoute struct {
	method   string
	path     string
	mutating bool
	query    bool
}

var fuzzAdmissionRoutes = []fuzzRoute{
	{method: http.MethodPost, path: "/reserve", mutating: true},
	{method: http.MethodPost, path: "/admit", mutating: true},
	{method: http.MethodPost, path: "/bind", mutating: true},
	{method: http.MethodPost, path: "/activate", mutating: true},
	{method: http.MethodPost, path: "/complete", mutating: true},
	{method: http.MethodPost, path: "/abort", mutating: true},
	{method: http.MethodPost, path: "/unreserve", mutating: true},
	{method: http.MethodPost, path: "/heartbeat", mutating: true},
	{method: http.MethodGet, path: "/status"},
	{method: http.MethodGet, path: "/live-leases", query: true},
	{method: http.MethodPost, path: "/live-leases", mutating: true},
	{method: http.MethodGet, path: "/reserve"},
}

func fuzzSelector(routeIndex, authMode int) byte {
	return byte(routeIndex + authMode*len(fuzzAdmissionRoutes))
}

// fuzzSeedBody encodes one framed request operation. An input is a bounded
// sequence of these operations executed against a fresh handler/store.
func fuzzSeedBody(routeIndex, authMode int, body string) []byte {
	payload := []byte(body)
	encoded := make([]byte, fuzzAdmissionSequenceHeaderBytes+len(payload))
	encoded[0] = fuzzSelector(routeIndex, authMode)
	encoded[1] = byte(len(payload) >> 8)
	encoded[2] = byte(len(payload))
	copy(encoded[fuzzAdmissionSequenceHeaderBytes:], payload)
	return encoded
}

func fuzzSeedSequence(operations ...[]byte) []byte {
	size := 0
	for _, operation := range operations {
		size += len(operation)
	}
	sequence := make([]byte, 0, size)
	for _, operation := range operations {
		sequence = append(sequence, operation...)
	}
	return sequence
}

func FuzzAdmissionHTTP(f *testing.F) {
	validReserve := `{"pod":{"id":"pod-seed","pod_uid":"pod-uid-seed","slices":1,"memory_mib":1536},"card_id":"card-a","node":"node-a","request_id":"seed-reserve"}`
	validActivate := `{"lease_id":"lease-1","request_id":"seed-activate"}`
	validEvidence := `{"lease_id":"lease-1","request_id":"seed-complete","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"pod_gone_at_millis":1500,"device_released_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-seed","card_id":"card-a","node":"node-a"}}`
	seeds := [][]byte{
		fuzzSeedBody(0, 0, validReserve),
		fuzzSeedBody(3, 0, validActivate),
		fuzzSeedBody(4, 1, validEvidence),
		fuzzSeedSequence(
			fuzzSeedBody(0, 0, validReserve),
			fuzzSeedBody(3, 0, validActivate),
			fuzzSeedBody(4, 1, validEvidence),
		),
		fuzzSeedSequence(
			fuzzSeedBody(1, 0, `{"pod":{"id":"pod-admit","pod_uid":"pod-uid-admit","slices":1,"memory_mib":1536},"card_id":"card-a","node":"node-a","request_id":"seed-admit"}`),
			fuzzSeedBody(4, 1, `{"lease_id":"lease-1","request_id":"seed-admit-complete","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"pod_gone_at_millis":1500,"device_released_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-admit","card_id":"card-a","node":"node-a"}}`),
		),
		fuzzSeedSequence(
			fuzzSeedBody(0, 0, validReserve),
			fuzzSeedBody(2, 0, `{"lease_id":"lease-1","pod_uid":"pod-uid-seed","request_id":"seed-bind"}`),
			fuzzSeedBody(7, 0, `{"lease_id":"lease-1","request_id":"seed-heartbeat"}`),
			fuzzSeedBody(8, 0, ``),
			fuzzSeedBody(9, 0, `node=node-a`),
		),
		fuzzSeedBody(0, 0, `{"pod":{"id":"pod-dup","pod_uid":"pod-uid-dup","slices":1,"memory_mib":1024},"pod":{"id":"pod-other","slices":1,"memory_mib":1024},"card_id":"card-a","node":"node-a"}`),
		fuzzSeedBody(0, 0, validReserve+`{"pod":{}}`),
		fuzzSeedBody(0, 0, `{"pod":{"id":"pod-unknown","slices":1,"memory_mib":1024},"card_id":"card-a","node":"node-a","role":"admin"}`),
		fuzzSeedBody(0, 1, validReserve),
		fuzzSeedBody(0, 2, validReserve),
		fuzzSeedBody(0, 3, validReserve),
		fuzzSeedBody(2, 0, `{"lease_id":"lease-1","pod_uid":"pod-uid-seed"}`),
		fuzzSeedBody(4, 1, `{"lease_id":"lease-1","request_id":"seed-malformed","terminal_evidence":{"pod_gone":true,"pod_gone":false,"device_released":true,"observed_at_millis":1500}}`),
		fuzzSeedBody(4, 1, `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":"soon"}}`),
		fuzzSeedBody(9, 0, `node=node-a`),
		fuzzSeedBody(9, 0, `unknown=node-a`),
		fuzzSeedBody(9, 0, `%zz`),
		fuzzSeedBody(10, 0, validReserve),
		fuzzSeedBody(11, 0, ``),
		{0},
		[]byte(`{`),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > maxBodyBytes+1024 {
			return
		}
		handler, store, _, err := newFuzzAdmissionHandler()
		if err != nil {
			t.Fatalf("create fresh fuzz handler: %v", err)
		}
		offset := 0
		operations := 0
		for offset < len(data) && operations < maxFuzzAdmissionOperations {
			if len(data)-offset < fuzzAdmissionSequenceHeaderBytes {
				return
			}
			selector := data[offset]
			length := int(data[offset+1])<<8 | int(data[offset+2])
			offset += fuzzAdmissionSequenceHeaderBytes
			if length > len(data)-offset {
				return
			}
			body := data[offset : offset+length]
			offset += length
			operations++

			route := fuzzAdmissionRoutes[int(selector)%len(fuzzAdmissionRoutes)]
			authMode := (int(selector) / len(fuzzAdmissionRoutes)) % 4
			before, err := store.Snapshot()
			if err != nil {
				t.Fatalf("snapshot before request: %v", err)
			}
			if len(before.Leases) > maxFuzzAdmissionOperations {
				t.Fatalf("fuzz state exceeded bounded lease count: %d", len(before.Leases))
			}
			rawQuery := ""
			requestBody := body
			if route.query {
				rawQuery = string(body)
				requestBody = nil
			}
			request := fuzzAdmissionRequest(route.method, route.path, rawQuery, requestBody, fuzzAdmissionToken(authMode))
			recorder := httptest.NewRecorder()
			handler.Mux().ServeHTTP(recorder, request)
			status := recorder.Code
			switch status {
			case http.StatusOK, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusConflict:
			default:
				t.Fatalf("%s %s status = %d body = %s", route.method, route.path, status, recorder.Body.String())
			}
			after, err := store.Snapshot()
			if err != nil {
				t.Fatalf("snapshot after request: %v", err)
			}
			if len(after.Leases) > maxFuzzAdmissionOperations {
				t.Fatalf("request %s %s exceeded bounded lease count: %d", route.method, route.path, len(after.Leases))
			}
			checkFuzzLeaseInvariants(t, after, fuzzAdmissionCard())
			checkFuzzStoredEvidence(t, store, after)
			if status != http.StatusOK {
				if after.Revision != before.Revision || !reflect.DeepEqual(after.Leases, before.Leases) {
					t.Fatalf("rejected %s %s changed store: revision %d -> %d leases %+v -> %+v",
						route.method, route.path, before.Revision, after.Revision, before.Leases, after.Leases)
				}
				continue
			}
			if !route.mutating {
				if after.Revision != before.Revision || !reflect.DeepEqual(after.Leases, before.Leases) {
					t.Fatalf("read route %s %s mutated store", route.method, route.path)
				}
				switch route.path {
				case "/status":
					var response StatusResponse
					if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
						t.Fatalf("decode status response: %v", err)
					}
					if response.Revision != after.Revision || response.Epoch != after.Epoch {
						t.Fatalf("status response revision/epoch = %d/%d, want %d/%d", response.Revision, response.Epoch, after.Revision, after.Epoch)
					}
					if response.Live+response.Terminal != len(after.Leases) || len(response.Leases) != len(after.Leases) {
						t.Fatalf("status response counts live=%d terminal=%d leases=%d, want %d", response.Live, response.Terminal, len(response.Leases), len(after.Leases))
					}
					for _, view := range response.Leases {
						stored, ok := findFuzzLease(after.Leases, view.ID)
						if !ok {
							t.Fatalf("status response returned unknown lease %q", view.ID)
						}
						checkFuzzLeaseViewMatchesStored(t, view, stored)
					}
				case "/live-leases":
					var response LiveLeasesResponse
					if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
						t.Fatalf("decode live-leases response: %v", err)
					}
					node := ""
					if rawQuery != "" {
						values, err := url.ParseQuery(rawQuery)
						if err != nil {
							t.Fatalf("successful live-leases query %q did not parse: %v", rawQuery, err)
						}
						node = values.Get("node")
					}
					expected := make([]model.Lease, 0, len(after.Leases))
					for _, current := range after.Leases {
						if current.State != model.LeasePending && current.State != model.LeaseActive {
							continue
						}
						if node != "" && current.Placement.Node != node {
							continue
						}
						expected = append(expected, current)
					}
					if len(response.Leases) != len(expected) {
						t.Fatalf("live-leases response count = %d, want %d", len(response.Leases), len(expected))
					}
					for index, view := range response.Leases {
						stored := expected[index]
						if view.ID != stored.ID || view.PodUID != stored.PodUID ||
							view.Node != stored.Placement.Node || view.CardID != stored.Placement.CardID ||
							view.DeviceID != stored.DeviceID || view.PartitionID != stored.PartitionID ||
							view.Source != stored.Source || view.State != string(stored.State) ||
							view.StartMillis != stored.StartMillis || view.ActivationMillis != stored.ActivationMillis ||
							view.Slices != stored.Slices || view.MemoryMiB != stored.MemoryMiB ||
							(view.PodID != "" && view.PodID != stored.PodID) ||
							(view.PodBoundMillis != 0 && view.PodBoundMillis != stored.PodBoundMillis) ||
							(view.ClaimUID != "" && view.ClaimUID != stored.ClaimUID) {
							t.Fatalf("live-leases view does not match persisted lease: view=%+v stored=%+v", view, stored)
						}
					}
				}
				continue
			}
			var response LeaseResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode mutation response %q: %v", recorder.Body.String(), err)
			}
			if response.Lease.ID == "" || response.Lease.State == "" {
				t.Fatalf("successful mutation returned incomplete lease: %+v", response)
			}
			stored, ok := findFuzzLease(after.Leases, response.Lease.ID)
			if !ok {
				t.Fatalf("successful mutation %s %s returned lease %q missing from persisted store", route.method, route.path, response.Lease.ID)
			}
			checkFuzzLeaseViewMatchesStored(t, response.Lease, stored)
			if response.Replayed {
				if after.Revision != before.Revision || !reflect.DeepEqual(after.Leases, before.Leases) {
					t.Fatalf("replayed mutation changed store: revision %d -> %d", before.Revision, after.Revision)
				}
				continue
			}
			if after.Revision != before.Revision+1 {
				t.Fatalf("successful mutation revision = %d, want %d", after.Revision, before.Revision+1)
			}
		}
	})
}

func FuzzAdmissionCallersConfig(f *testing.F) {
	directory, err := os.MkdirTemp("", "admission-callers-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	path := filepath.Join(directory, "callers.json")
	seeds := []string{
		`{"callers":[{"name":"owner","token":"owner-token"},{"name":"observer","token":"observer-token","evidence_observer":true}]}`,
		`{"callers":[{"name":"owner","token":"owner-token"}]}`,
		`{"callers":[{"name":"owner","token":"owner-token","owner":"bogus"}]}`,
		`{"callers":[{"name":"owner","token":"owner-token","role":"admin"}]}`,
		`{"callers":[{"name":"owner","token":"owner-token"},{"name":"owner","token":"other"}]}`,
		`{"callers":[{"name":"owner","token":"same"},{"name":"observer","token":"same","evidence_observer":true}]}`,
		`{"callers":[{"name":"","token":"token"}]}`,
		`{"callers":[]}`,
		`{"callers":[],"callers":[]}`,
		`{"callers":[{"name":"owner","token":"owner-token"}]}{"callers":[]}`,
		`{"callers":[{"name":"owner","token":"owner-token"}],"extra":true}`,
		`{`,
		``,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxBodyBytes+1024 {
			return
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write caller config: %v", err)
		}
		callers, err := LoadCallersFile(path)
		if err != nil {
			return
		}
		if len(callers) == 0 {
			t.Fatal("LoadCallersFile accepted an empty caller list")
		}
		if err := ValidateCallers(callers); err != nil {
			t.Fatalf("LoadCallersFile returned callers that fail ValidateCallers: %v", err)
		}
		names := make(map[string]bool, len(callers))
		tokens := make(map[string]bool, len(callers))
		for _, caller := range callers {
			if names[caller.Name] || tokens[caller.Token] {
				t.Fatalf("duplicate caller name or token returned: %+v", callers)
			}
			names[caller.Name] = true
			tokens[caller.Token] = true
		}
		if err := ValidateActiveCallers(callers); err == nil {
			creators := 0
			observers := 0
			for _, caller := range callers {
				if caller.EvidenceObserver {
					observers++
				} else {
					creators++
				}
			}
			if creators == 0 || observers == 0 {
				t.Fatalf("ValidateActiveCallers accepted creators=%d observers=%d", creators, observers)
			}
		}
	})
}

func TestAdmissionCallerConfigRejectsMalformedInput(t *testing.T) {
	directory := t.TempDir()
	cases := []struct {
		name string
		data string
		want string
	}{
		{name: "duplicate key", data: `{"callers":[{"name":"owner","token":"token"}],"callers":[]}`, want: "duplicate JSON key"},
		{name: "nested duplicate key", data: `{"callers":[{"name":"owner","name":"other","token":"token"}]}`, want: "duplicate JSON key"},
		{name: "trailing value", data: `{"callers":[{"name":"owner","token":"token"}]}{"callers":[]}`, want: "one JSON object"},
		{name: "unknown field", data: `{"callers":[{"name":"owner","token":"token","role":"admin"}]}`, want: "unknown field"},
		{name: "unknown owner role", data: `{"callers":[{"name":"owner","token":"token","owner":"bogus"}]}`, want: "unknown owner"},
		{name: "reserved name", data: `{"callers":[{"name":"default","token":"token"}]}`, want: "reserved"},
		{name: "duplicate name", data: `{"callers":[{"name":"owner","token":"a"},{"name":"owner","token":"b"}]}`, want: "duplicate caller name"},
		{name: "duplicate token", data: `{"callers":[{"name":"a","token":"same"},{"name":"b","token":"same"}]}`, want: "duplicate token"},
		{name: "empty token", data: `{"callers":[{"name":"a","token":""}]}`, want: "empty token"},
		{name: "empty caller list", data: `{"callers":[]}`, want: "at least one caller"},
		{name: "malformed json", data: `{`, want: "decode caller config"},
		{name: "oversized", data: `{"callers":[]}` + strings.Repeat(" ", maxBodyBytes+1), want: "larger than"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(directory, strings.ReplaceAll(testCase.name, " ", "-")+".json")
			if err := os.WriteFile(path, []byte(testCase.data), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			if _, err := LoadCallersFile(path); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("LoadCallersFile error = %v, want substring %q", err, testCase.want)
			}
		})
	}
	if _, err := LoadCallersFile(filepath.Join(directory, "missing.json")); err == nil {
		t.Fatal("LoadCallersFile accepted a missing path")
	}
}

func FuzzAdmissionTerminalEvidence(f *testing.F) {
	validEvidence := `{"lease_id":"lease-1","request_id":"seed-complete","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"pod_gone_at_millis":1500,"device_released_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`
	validAbort := `{"lease_id":"lease-1","request_id":"seed-abort","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"pod_gone_at_millis":1500,"device_released_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`
	seeds := []struct {
		selector byte
		body     string
	}{
		{selector: 0, body: validEvidence},
		{selector: 1, body: validAbort},
		{selector: 2, body: validEvidence},
		{selector: 3, body: validAbort},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":false,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":false,"device_released":true,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1499,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1501,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":0,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":-1,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-other","card_id":"card-a","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-other","node":"node-a"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"lease_id":"lease-1","pod_uid":"pod-uid-evidence-1","card_id":"card-a","node":"node-other"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","request_id":"seed-complete","terminal_evidence":{"pod_gone":true,"pod_gone":false,"device_released":true,"observed_at_millis":1500}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":"soon"}}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{}}{"lease_id":"lease-1"}`},
		{selector: 0, body: `{"lease_id":"lease-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":1500,"extra":true}}`},
		{selector: 0, body: `{`},
		{selector: 0, body: ``},
	}
	for _, seed := range seeds {
		f.Add(append([]byte{seed.selector}, []byte(seed.body)...))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > maxBodyBytes+1024 {
			return
		}
		handler, store, _, err := newFuzzAdmissionHandler()
		if err != nil {
			t.Fatalf("create fresh fuzz handler: %v", err)
		}
		pod := model.Pod{
			ID:        "pod-evidence-1",
			PodUID:    "pod-uid-evidence-1",
			Slices:    1,
			MemoryMiB: 1536,
		}
		created, _, err := store.ReserveWithOptions(
			pod, model.Placement{Node: "node-a", CardID: "card-a"}, fuzzAdmissionCard(),
			fuzzAdmissionNowMillis, lease.CreateOptions{RequestID: "seed-reserve"},
		)
		if err != nil {
			t.Fatalf("reserve fuzz active lease: %v", err)
		}
		active, _, err := store.ActivateWithOptions(created.ID, fuzzAdmissionNowMillis, lease.TransitionOptions{
			RequestID: "seed-activate",
		})
		if err != nil {
			t.Fatalf("activate fuzz active lease: %v", err)
		}
		mode := int(data[0]) % 4
		body := data[1:]
		method := http.MethodPost
		path := "/complete"
		token := "observer-token"
		if mode == 1 || mode == 3 {
			path = "/abort"
		}
		if mode == 2 || mode == 3 {
			token = "owner-token"
		}
		before, err := store.Snapshot()
		if err != nil {
			t.Fatalf("snapshot before evidence request: %v", err)
		}
		request := fuzzAdmissionRequest(method, path, "", body, token)
		recorder := httptest.NewRecorder()
		handler.Mux().ServeHTTP(recorder, request)
		status := recorder.Code
		switch status {
		case http.StatusOK, http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
		default:
			t.Fatalf("%s status = %d body = %s", path, status, recorder.Body.String())
		}
		after, err := store.Snapshot()
		if err != nil {
			t.Fatalf("snapshot after evidence request: %v", err)
		}
		if len(after.Leases) != 1 {
			t.Fatalf("terminal evidence request changed bounded lease count to %d", len(after.Leases))
		}
		checkFuzzLeaseInvariants(t, after, fuzzAdmissionCard())
		checkFuzzStoredEvidence(t, store, after)
		if status != http.StatusOK {
			if after.Revision != before.Revision || !reflect.DeepEqual(after.Leases, before.Leases) {
				t.Fatalf("rejected %s changed store: revision %d -> %d leases %+v -> %+v", path, before.Revision, after.Revision, before.Leases, after.Leases)
			}
			current, ok := findFuzzLease(after.Leases, active.ID)
			if !ok || current.State != model.LeaseActive {
				t.Fatalf("rejected %s mutated active lease: %+v ok=%v", path, current, ok)
			}
			if _, ok := store.TerminalEvidenceFor(active.ID); ok {
				t.Fatalf("rejected %s stored terminal evidence for %s", path, active.ID)
			}
			return
		}
		if token != "observer-token" {
			t.Fatalf("owner token completed terminal evidence: %s", recorder.Body.String())
		}
		var response LeaseResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode terminal response %q: %v", recorder.Body.String(), err)
		}
		wantState := string(model.LeaseReleased)
		if path == "/abort" {
			wantState = string(model.LeaseFailed)
		}
		if response.Lease.ID != active.ID || response.Lease.State != wantState {
			t.Fatalf("terminal response = %+v, want lease %s state %s", response, active.ID, wantState)
		}
		storedLease, ok := findFuzzLease(after.Leases, active.ID)
		if !ok {
			t.Fatalf("terminal response lease %s missing from persisted store", active.ID)
		}
		checkFuzzLeaseViewMatchesStored(t, response.Lease, storedLease)
		if response.Replayed {
			if after.Revision != before.Revision {
				t.Fatalf("replayed terminal transition changed revision %d -> %d", before.Revision, after.Revision)
			}
		} else if after.Revision != before.Revision+1 {
			t.Fatalf("terminal transition revision = %d, want %d", after.Revision, before.Revision+1)
		}
		stored, ok := store.TerminalEvidenceFor(active.ID)
		if !ok || !stored.PodGone || !stored.DeviceReleased {
			t.Fatalf("terminal transition did not store complete evidence: %+v ok=%v", stored, ok)
		}
		if stored.LeaseID != active.ID || stored.PodUID != active.PodUID ||
			stored.CardID != active.Placement.CardID || stored.Node != active.Placement.Node ||
			stored.ObservedBy != "observer" {
			t.Fatalf("stored evidence identity = %+v, active = %+v", stored, active)
		}
		lower := active.StartMillis
		if active.ActivationMillis > lower {
			lower = active.ActivationMillis
		}
		if active.PodBoundMillis > lower {
			lower = active.PodBoundMillis
		}
		if stored.ObservedAtMillis < lower || stored.ObservedAtMillis > fuzzAdmissionNowMillis {
			t.Fatalf("stored evidence observed_at = %d outside [%d,%d]", stored.ObservedAtMillis, lower, fuzzAdmissionNowMillis)
		}
		if stored.PodGoneAtMillis < lower || stored.PodGoneAtMillis > stored.DeviceReleasedAtMillis ||
			stored.DeviceReleasedAtMillis > fuzzAdmissionNowMillis ||
			stored.ObservedAtMillis != stored.DeviceReleasedAtMillis {
			t.Fatalf("stored v2 evidence = %+v, want ordered timestamps and observed_at=device_released_at", stored)
		}
	})
}

func FuzzAdmissionSnapshotParsing(f *testing.F) {
	directory, err := os.MkdirTemp("", "admission-snapshot-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	path := filepath.Join(directory, "snapshot.json")
	source := SnapshotCardSource{Path: path}
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0,"declared_free_mib":2048,"sampled_at_millis":1000}]}`
	seeds := []string{
		valid,
		`{"sampled_at_millis":1000,"sampled_at_millis":2000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`,
		`{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"free_mib":0,"used_mib":0}]}`,
		valid + `{"sampled_at_millis":2000,"cards":[]}`,
		`{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0,"unknown":true}]}`,
		`{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`,
		`{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":2048}]}`,
		`{"sampled_at_millis":1000,"cards":[]}`,
		`{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0},{"id":"card-a","node":"node-b","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`,
		`{`,
		``,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write snapshot: %v", err)
		}
		cards, err := source.Cards(1000)
		if err != nil {
			if cards != nil {
				t.Fatalf("snapshot error returned cards: %+v", cards)
			}
			return
		}
		if len(cards) == 0 {
			t.Fatal("snapshot source returned no cards without error")
		}
		if err := model.ValidateCardIdentities(cards); err != nil {
			t.Fatalf("snapshot source returned invalid identities: %v", err)
		}
		seen := make(map[string]bool, len(cards))
		for _, card := range cards {
			if card.ID == "" || card.Node == "" || seen[card.ID] {
				t.Fatalf("invalid snapshot card: %+v", card)
			}
			seen[card.ID] = true
			if card.SliceCount < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount ||
				card.MemoryMiB <= 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
				card.DeclaredFreeMiB < 0 || card.MeasuredAtMillis < 0 || card.DeclaredSampledAtMillis < 0 {
				t.Fatalf("snapshot card has invalid capacity or timestamps: %+v", card)
			}
			if !card.Stale {
				if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
					t.Fatalf("fresh snapshot card has inconsistent measured memory split: %+v", card)
				}
				if !model.ValidMemorySplit(card.MemoryMiB, card.DeclaredFreeMiB, 0) {
					t.Fatalf("fresh snapshot card has invalid declared free memory: %+v", card)
				}
			}
			if _, ok := findCard(cards, card.Node, card.ID); !ok {
				t.Fatalf("card %q node %q cannot be resolved", card.ID, card.Node)
			}
		}
	})
}

func TestAdmissionSnapshotParsingStrictJSON(t *testing.T) {
	directory := t.TempDir()
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"free_mib":2048,"used_mib":0,"declared_free_mib":2048,"sampled_at_millis":1000}]}`
	cases := []struct {
		name string
		data string
		want string
	}{
		{name: "duplicate top-level field", data: `{"sampled_at_millis":1000,"sampled_at_millis":2000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`, want: "duplicate JSON key"},
		{name: "duplicate card field", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"memory_mib":2048,"free_mib":2048,"free_mib":0,"used_mib":0}]}`, want: "duplicate JSON key"},
		{name: "trailing value", data: valid + `{"sampled_at_millis":2000,"cards":[]}`, want: "one JSON object"},
		{name: "unknown field", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0,"unknown":true}]}`, want: "unknown field"},
		{name: "missing node", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`, want: "node is required"},
		{name: "duplicate card id", data: `{"sampled_at_millis":1000,"cards":[{"id":"card-a","node":"node-a","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0},{"id":"card-a","node":"node-b","slice_count":2,"memory_mib":2048,"free_mib":2048,"used_mib":0}]}`, want: "duplicate card id"},
		{name: "no cards", data: `{"sampled_at_millis":1000,"cards":[]}`, want: "no cards"},
		{name: "malformed json", data: `{`, want: "telemetry"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(directory, strings.ReplaceAll(testCase.name, " ", "-")+".json")
			if err := os.WriteFile(path, []byte(testCase.data), 0o600); err != nil {
				t.Fatalf("write snapshot fixture: %v", err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read snapshot fixture: %v", err)
			}
			cards, err := (SnapshotCardSource{Path: path}).Cards(1000)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("SnapshotCardSource.Cards error = %v, want substring %q", err, testCase.want)
			}
			if cards != nil {
				t.Fatalf("SnapshotCardSource.Cards returned cards on error: %+v", cards)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("SnapshotCardSource.Cards modified snapshot file: err=%v", err)
			}
		})
	}
}
