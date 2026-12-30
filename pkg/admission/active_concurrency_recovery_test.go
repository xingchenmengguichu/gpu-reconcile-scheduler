package admission

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const activeLoopbackNowMillis int64 = 10_000

func activeLoopbackPod(index int, podUID string, memoryMiB int64) protocol.Pod {
	return protocol.Pod{
		ID:        fmt.Sprintf("pod-loopback-%d", index),
		PodUID:    podUID,
		Slices:    1,
		MemoryMiB: memoryMiB,
	}
}

func activeLoopbackPodUID(index int) string {
	return fmt.Sprintf("pod-uid-loopback-%d", index)
}

func writeActiveLoopbackSnapshot(t *testing.T, path string, snapshotSampledAt, cardSampledAt, freeMiB, usedMiB, declaredFreeMiB int64) {
	t.Helper()
	card := map[string]any{
		"id":                "card-a",
		"node":              "node-a",
		"slice_count":       2,
		"used_slices":       0,
		"memory_mib":        2048,
		"free_mib":          freeMiB,
		"used_mib":          usedMiB,
		"declared_free_mib": declaredFreeMiB,
	}
	if cardSampledAt > 0 {
		card["sampled_at_millis"] = cardSampledAt
	}
	snapshot := map[string]any{"cards": []map[string]any{card}}
	if snapshotSampledAt > 0 {
		snapshot["sampled_at_millis"] = snapshotSampledAt
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
}

func writeActiveLoopbackFreshSnapshot(t *testing.T, path string, sampledAt int64) {
	t.Helper()
	writeActiveLoopbackSnapshot(t, path, sampledAt, sampledAt, 2048, 0, 2048)
}

func writeActiveLoopbackStaleFlagSnapshot(t *testing.T, path string, sampledAt int64) {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"sampled_at_millis": sampledAt,
		"cards": []map[string]any{{
			"id":                "card-a",
			"node":              "node-a",
			"slice_count":       2,
			"used_slices":       0,
			"memory_mib":        2048,
			"free_mib":          2048,
			"used_mib":          2048,
			"sampled_at_millis": sampledAt,
		}},
	})
	if err != nil {
		t.Fatalf("marshal stale flag snapshot: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write stale flag snapshot: %v", err)
	}
}

func startActiveLoopback(t *testing.T, journalPath, snapshotPath string, nowMillis, marginMiB int64) (*lease.Store, *httptest.Server, *http.Client) {
	t.Helper()
	store, err := lease.OpenActiveStore(journalPath)
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: marginMiB, MaxAgeMillis: 1000},
		Cards:                SnapshotCardSource{Path: snapshotPath},
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return nowMillis },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	server := httptest.NewServer(handler.Mux())
	client := server.Client()
	client.Timeout = 15 * time.Second
	return store, server, client
}

func stopActiveLoopback(server *httptest.Server, client *http.Client) {
	if client != nil {
		client.CloseIdleConnections()
	}
	if server != nil {
		server.Close()
	}
}

type loopbackRequest struct {
	method string
	url    string
	body   []byte
	token  string
}

type loopbackResult struct {
	index  int
	status int
	body   []byte
	err    error
}

func runLoopbackConcurrent(client *http.Client, requests []loopbackRequest) []loopbackResult {
	results := make([]loopbackResult, len(requests))
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	for index := range requests {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			<-start
			result := loopbackResult{index: index}
			request, err := http.NewRequest(requests[index].method, requests[index].url, bytes.NewReader(requests[index].body))
			if err != nil {
				result.err = err
				results[index] = result
				return
			}
			if requests[index].token != "" {
				request.Header.Set("Authorization", "Bearer "+requests[index].token)
			}
			response, err := client.Do(request)
			if err != nil {
				result.err = err
				results[index] = result
				return
			}
			data, readErr := io.ReadAll(response.Body)
			closeErr := response.Body.Close()
			result.status = response.StatusCode
			result.body = data
			if readErr != nil {
				result.err = readErr
			} else {
				result.err = closeErr
			}
			results[index] = result
		}(index)
	}
	close(start)
	waitGroup.Wait()
	return results
}

func requireLoopbackResults(t *testing.T, results []loopbackResult) {
	t.Helper()
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("request %d failed: %v", result.index, result.err)
		}
	}
}

func loopbackLeaseRequest(t *testing.T, method, baseURL, path string, body any, token string) loopbackRequest {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return loopbackRequest{method: method, url: baseURL + path, body: data, token: token}
}

func loopbackDo(t *testing.T, client *http.Client, request loopbackRequest) (int, []byte) {
	t.Helper()
	results := runLoopbackConcurrent(client, []loopbackRequest{request})
	requireLoopbackResults(t, results)
	return results[0].status, results[0].body
}

func decodeLoopbackLeaseResponse(t *testing.T, status int, body []byte) LeaseResponse {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("request status = %d body = %s, want 200", status, body)
	}
	var response LeaseResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode lease response %q: %v", body, err)
	}
	return response
}

func assertActiveLoopbackSnapshot(t *testing.T, store *lease.Store, card model.Card) lease.Snapshot {
	t.Helper()
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatalf("snapshot store: %v", err)
	}
	checkFuzzLeaseInvariants(t, snapshot, card)
	for _, current := range snapshot.Leases {
		if current.Placement.CardID != card.ID || current.Placement.Node != card.Node {
			t.Fatalf("lease placement = %+v, want card %s node %s", current.Placement, card.ID, card.Node)
		}
	}
	return snapshot
}

func TestActiveLoopbackConcurrentCapacityAndReplay(t *testing.T) {
	for _, route := range []string{"/reserve", "/admit"} {
		t.Run(route, func(t *testing.T) {
			directory := t.TempDir()
			journalPath := filepath.Join(directory, "leases.json")
			snapshotPath := filepath.Join(directory, "snapshot.json")
			writeActiveLoopbackFreshSnapshot(t, snapshotPath, activeLoopbackNowMillis)
			store, server, client := startActiveLoopback(t, journalPath, snapshotPath, activeLoopbackNowMillis, 0)
			defer stopActiveLoopback(server, client)
			initialRevision := store.Revision()
			cards, err := (SnapshotCardSource{Path: snapshotPath}).Cards(activeLoopbackNowMillis)
			if err != nil || len(cards) != 1 {
				t.Fatalf("load loopback card = %+v err=%v", cards, err)
			}
			card := cards[0]

			const workers = 10
			createRequests := make([]loopbackRequest, 0, workers)
			for index := 0; index < workers; index++ {
				podUID := ""
				if route == "/admit" {
					podUID = activeLoopbackPodUID(index)
				}
				createRequests = append(createRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, route, AdmitRequest{
					Pod:       activeLoopbackPod(index, podUID, 1024),
					CardID:    "card-a",
					Node:      "node-a",
					RequestID: fmt.Sprintf("create-batch-%d", index),
				}, "owner-token"))
			}
			results := runLoopbackConcurrent(client, createRequests)
			requireLoopbackResults(t, results)
			winners := make([]LeaseResponse, 0, 2)
			conflicts := 0
			for _, result := range results {
				switch result.status {
				case http.StatusOK:
					response := decodeLoopbackLeaseResponse(t, result.status, result.body)
					if response.Replayed {
						t.Fatalf("concurrent create %d unexpectedly replayed", result.index)
					}
					wantState := string(model.LeasePending)
					if route == "/admit" {
						wantState = string(model.LeaseActive)
					}
					if response.Lease.State != wantState {
						t.Fatalf("created lease = %+v, want state %s", response.Lease, wantState)
					}
					winners = append(winners, response)
				case http.StatusConflict:
					conflicts++
				default:
					t.Fatalf("create %d status = %d body = %s", result.index, result.status, result.body)
				}
			}
			if len(winners) != 2 || conflicts != workers-2 {
				t.Fatalf("concurrent creates: winners=%d conflicts=%d, want 2 and %d", len(winners), conflicts, workers-2)
			}
			if store.Revision() != initialRevision+2 {
				t.Fatalf("revision after concurrent creates = %d, want %d", store.Revision(), initialRevision+2)
			}
			snapshot := assertActiveLoopbackSnapshot(t, store, card)
			if len(snapshot.Leases) != 2 {
				t.Fatalf("leases after concurrent creates = %+v, want two", snapshot.Leases)
			}

			if route == "/reserve" {
				bindRequests := make([]loopbackRequest, 0, len(winners))
				for index, winner := range winners {
					bindRequests = append(bindRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/bind", BindRequest{
						LeaseID:   winner.Lease.ID,
						PodUID:    fmt.Sprintf("pod-uid-bound-%d", index),
						ClaimID:   fmt.Sprintf("ns/claim-bound-%d", index),
						ClaimUID:  fmt.Sprintf("claim-uid-bound-%d", index),
						RequestID: fmt.Sprintf("bind-winner-%d", index),
					}, "owner-token"))
				}
				bindResults := runLoopbackConcurrent(client, bindRequests)
				requireLoopbackResults(t, bindResults)
				for _, result := range bindResults {
					response := decodeLoopbackLeaseResponse(t, result.status, result.body)
					if response.Lease.State != string(model.LeasePending) || response.Lease.PodUID == "" {
						t.Fatalf("bind response = %+v, want bound pending", response.Lease)
					}
				}
				if store.Revision() != initialRevision+4 {
					t.Fatalf("revision after concurrent binds = %d, want %d", store.Revision(), initialRevision+4)
				}

				activateRequests := make([]loopbackRequest, 0, len(winners))
				for index, winner := range winners {
					activateRequests = append(activateRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/activate", LeaseIDRequest{
						LeaseID:   winner.Lease.ID,
						RequestID: fmt.Sprintf("activate-winner-%d", index),
					}, "owner-token"))
				}
				activateResults := runLoopbackConcurrent(client, activateRequests)
				requireLoopbackResults(t, activateResults)
				for _, result := range activateResults {
					response := decodeLoopbackLeaseResponse(t, result.status, result.body)
					if response.Lease.State != string(model.LeaseActive) {
						t.Fatalf("activate response = %+v, want active", response.Lease)
					}
				}
				if store.Revision() != initialRevision+6 {
					t.Fatalf("revision after concurrent activations = %d, want %d", store.Revision(), initialRevision+6)
				}
			}

			liveRevision := store.Revision()
			extraRequests := make([]loopbackRequest, 0, 4)
			for index := 0; index < 4; index++ {
				extraRequests = append(extraRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, route, AdmitRequest{
					Pod:       activeLoopbackPod(100+index, activeLoopbackPodUID(100+index), 1024),
					CardID:    "card-a",
					Node:      "node-a",
					RequestID: fmt.Sprintf("extra-create-%d", index),
				}, "owner-token"))
			}
			extraResults := runLoopbackConcurrent(client, extraRequests)
			requireLoopbackResults(t, extraResults)
			for _, result := range extraResults {
				if result.status != http.StatusConflict {
					t.Fatalf("over-capacity create = %d %s, want 409", result.status, result.body)
				}
			}
			if store.Revision() != liveRevision {
				t.Fatalf("rejected over-capacity creates changed revision to %d, want %d", store.Revision(), liveRevision)
			}

			evidenceFor := func(leaseID string) lease.TerminalEvidence {
				current, ok := store.Manager().Get(leaseID)
				if !ok {
					t.Fatalf("lease %s missing before completion", leaseID)
				}
				return lease.TerminalEvidence{
					PodGone:                true,
					DeviceReleased:         true,
					ObservedAtMillis:       activeLoopbackNowMillis,
					PodGoneAtMillis:        activeLoopbackNowMillis,
					DeviceReleasedAtMillis: activeLoopbackNowMillis,
					LeaseID:                leaseID,
					PodUID:                 current.PodUID,
					CardID:                 current.Placement.CardID,
					Node:                   current.Placement.Node,
					DeviceID:               current.DeviceID,
					PartitionID:            current.PartitionID,
					ClaimUID:               current.ClaimUID,
				}
			}

			completionRevision := store.Revision()
			replayLeaseID := winners[0].Lease.ID
			replayEvidence := evidenceFor(replayLeaseID)
			sameIDRequests := make([]loopbackRequest, 0, 6)
			for index := 0; index < 6; index++ {
				sameIDRequests = append(sameIDRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/complete", LeaseIDRequest{
					LeaseID: replayLeaseID, RequestID: "complete-same-request", TerminalEvidence: &replayEvidence,
				}, "observer-token"))
			}
			sameIDResults := runLoopbackConcurrent(client, sameIDRequests)
			requireLoopbackResults(t, sameIDResults)
			nonReplayed := 0
			for _, result := range sameIDResults {
				response := decodeLoopbackLeaseResponse(t, result.status, result.body)
				if response.Lease.ID != replayLeaseID || response.Lease.State != string(model.LeaseReleased) {
					t.Fatalf("same-request complete response = %+v", response)
				}
				if !response.Replayed {
					nonReplayed++
				}
			}
			if nonReplayed != 1 {
				t.Fatalf("same-request completions non-replayed=%d, want 1", nonReplayed)
			}
			if store.Revision() != completionRevision+1 {
				t.Fatalf("revision after idempotent completions = %d, want %d", store.Revision(), completionRevision+1)
			}

			raceLeaseID := winners[1].Lease.ID
			raceEvidence := evidenceFor(raceLeaseID)
			differentIDRequests := make([]loopbackRequest, 0, 6)
			for index := 0; index < 6; index++ {
				differentIDRequests = append(differentIDRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/complete", LeaseIDRequest{
					LeaseID: raceLeaseID, RequestID: fmt.Sprintf("complete-race-%d", index), TerminalEvidence: &raceEvidence,
				}, "observer-token"))
			}
			differentIDResults := runLoopbackConcurrent(client, differentIDRequests)
			requireLoopbackResults(t, differentIDResults)
			successes := 0
			conflicts = 0
			for _, result := range differentIDResults {
				switch result.status {
				case http.StatusOK:
					response := decodeLoopbackLeaseResponse(t, result.status, result.body)
					if response.Replayed || response.Lease.State != string(model.LeaseReleased) {
						t.Fatalf("racing complete response = %+v", response)
					}
					successes++
				case http.StatusConflict:
					conflicts++
				default:
					t.Fatalf("racing complete status = %d body = %s", result.status, result.body)
				}
			}
			if successes != 1 || conflicts != len(differentIDRequests)-1 {
				t.Fatalf("racing completions successes=%d conflicts=%d, want 1 and %d", successes, conflicts, len(differentIDRequests)-1)
			}
			if store.Revision() != completionRevision+2 {
				t.Fatalf("revision after racing completions = %d, want %d", store.Revision(), completionRevision+2)
			}
			snapshot = assertActiveLoopbackSnapshot(t, store, card)
			if len(snapshot.Leases) != 2 {
				t.Fatalf("leases after completions = %+v, want two terminal leases", snapshot.Leases)
			}
			for _, current := range snapshot.Leases {
				if current.State != model.LeaseReleased || current.EndMillis != activeLoopbackNowMillis {
					t.Fatalf("lease after completion = %+v, want released at %d", current, activeLoopbackNowMillis)
				}
				stored, ok := store.TerminalEvidenceFor(current.ID)
				if !ok || !stored.PodGone || !stored.DeviceReleased || stored.ObservedBy != "observer" {
					t.Fatalf("stored evidence for %s = %+v ok=%v", current.ID, stored, ok)
				}
			}
			effective := lease.EffectiveCard(card, snapshot.Leases)
			if effective.UsedSlices != 0 || effective.MeasuredFreeMiB != 2048 || effective.DeclaredFreeMiB != 2048 {
				t.Fatalf("effective card after completions = %+v, want full capacity returned once", effective)
			}

			reuseRevision := store.Revision()
			reusePodUID := "pod-uid-reuse"
			if route == "/reserve" {
				reusePodUID = ""
			}
			reuseRequests := make([]loopbackRequest, 0, 8)
			for index := 0; index < 8; index++ {
				reuseRequests = append(reuseRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, route, AdmitRequest{
					Pod:       activeLoopbackPod(200, reusePodUID, 1024),
					CardID:    "card-a",
					Node:      "node-a",
					RequestID: "reuse-after-return",
				}, "owner-token"))
			}
			reuseResults := runLoopbackConcurrent(client, reuseRequests)
			requireLoopbackResults(t, reuseResults)
			reusedLeaseID := ""
			replayedCount := 0
			for _, result := range reuseResults {
				response := decodeLoopbackLeaseResponse(t, result.status, result.body)
				if reusedLeaseID == "" {
					reusedLeaseID = response.Lease.ID
				}
				if response.Lease.ID != reusedLeaseID {
					t.Fatalf("repeated create returned different lease id %q, want %q", response.Lease.ID, reusedLeaseID)
				}
				if response.Replayed {
					replayedCount++
				}
			}
			if replayedCount != len(reuseRequests)-1 {
				t.Fatalf("repeated create replays = %d, want %d", replayedCount, len(reuseRequests)-1)
			}
			if store.Revision() != reuseRevision+1 {
				t.Fatalf("revision after repeated create = %d, want %d", store.Revision(), reuseRevision+1)
			}
			liveSnapshot := assertActiveLoopbackSnapshot(t, store, card)
			liveCount := 0
			for _, current := range liveSnapshot.Leases {
				if current.State == model.LeasePending || current.State == model.LeaseActive {
					liveCount++
				}
			}
			if liveCount != 1 {
				t.Fatalf("live leases after repeated create = %d, want 1", liveCount)
			}

			fillRequests := make([]loopbackRequest, 0, 2)
			for index := 0; index < 2; index++ {
				podUID := ""
				if route == "/admit" {
					podUID = activeLoopbackPodUID(201 + index)
				}
				fillRequests = append(fillRequests, loopbackLeaseRequest(t, http.MethodPost, server.URL, route, AdmitRequest{
					Pod:       activeLoopbackPod(201+index, podUID, 1024),
					CardID:    "card-a",
					Node:      "node-a",
					RequestID: fmt.Sprintf("fill-after-return-%d", index),
				}, "owner-token"))
			}
			fillResults := runLoopbackConcurrent(client, fillRequests)
			requireLoopbackResults(t, fillResults)
			fillSuccesses := 0
			fillConflicts := 0
			for _, result := range fillResults {
				switch result.status {
				case http.StatusOK:
					response := decodeLoopbackLeaseResponse(t, result.status, result.body)
					if response.Replayed {
						t.Fatal("concurrent distinct creates replayed each other")
					}
					fillSuccesses++
				case http.StatusConflict:
					fillConflicts++
				default:
					t.Fatalf("fill create status = %d body = %s", result.status, result.body)
				}
			}
			if fillSuccesses != 1 || fillConflicts != 1 {
				t.Fatalf("fill creates successes=%d conflicts=%d, want 1/1", fillSuccesses, fillConflicts)
			}
			finalSnapshot := assertActiveLoopbackSnapshot(t, store, card)
			liveCount = 0
			for _, current := range finalSnapshot.Leases {
				if current.State == model.LeasePending || current.State == model.LeaseActive {
					liveCount++
				}
			}
			if liveCount != 2 {
				t.Fatalf("live leases after refill = %d, want 2", liveCount)
			}
		})
	}
}

func TestActiveLoopbackRecoveryBackupRestoreAndEvidence(t *testing.T) {
	directory := t.TempDir()
	journalPath := filepath.Join(directory, "leases.json")
	snapshotPath := filepath.Join(directory, "snapshot.json")
	writeActiveLoopbackFreshSnapshot(t, snapshotPath, activeLoopbackNowMillis)
	store, server, client := startActiveLoopback(t, journalPath, snapshotPath, activeLoopbackNowMillis, 128)
	defer stopActiveLoopback(server, client)

	reservedRecorder := loopbackLeaseRequest(t, http.MethodPost, server.URL, "/reserve", AdmitRequest{
		Pod:       activeLoopbackPod(1, "pod-uid-recover", 1536),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-recover",
	}, "owner-token")
	status, body := loopbackDo(t, client, reservedRecorder)
	reserved := decodeLoopbackLeaseResponse(t, status, body)
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved recovery lease = %+v, want pending", reserved.Lease)
	}
	status, body = loopbackDo(t, client, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-recover",
	}, "owner-token"))
	activated := decodeLoopbackLeaseResponse(t, status, body)
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activated recovery lease = %+v, want active", activated.Lease)
	}
	leaseID := activated.Lease.ID
	activeRevision := store.Revision()

	status, body = loopbackDo(t, client, loopbackRequest{method: http.MethodGet, url: server.URL + "/status", token: "owner-token"})
	if status != http.StatusOK {
		t.Fatalf("status before crash = %d %s", status, body)
	}
	var statusBefore StatusResponse
	if err := json.Unmarshal(body, &statusBefore); err != nil {
		t.Fatalf("decode status before crash: %v", err)
	}
	if statusBefore.Live != 1 || statusBefore.Terminal != 0 || len(statusBefore.Leases) != 1 ||
		statusBefore.Leases[0].ID != leaseID || statusBefore.Leases[0].State != string(model.LeaseActive) ||
		statusBefore.Leases[0].PodUID != "pod-uid-recover" {
		t.Fatalf("status before crash = %+v", statusBefore)
	}

	// Simulate a crash: stop serving without any graceful lease cleanup, then
	// back up the journal and restore it to a fresh path before reopening.
	stopActiveLoopback(server, client)

	backupDirectory := filepath.Join(directory, "backup")
	manifest, err := CreateBackup(BackupOptions{
		JournalPath: journalPath,
		OutputDir:   backupDirectory,
		NowMillis:   20_000,
	})
	if err != nil {
		t.Fatalf("CreateBackup active journal: %v", err)
	}
	restoredJournal := filepath.Join(directory, "restored", "leases.json")
	if _, err := RestoreBackup(RestoreOptions{
		InputDir:    backupDirectory,
		JournalPath: restoredJournal,
		Force:       true,
	}); err != nil {
		t.Fatalf("RestoreBackup active journal: %v", err)
	}
	if manifest.JournalRevision != activeRevision {
		t.Fatalf("backup manifest revision = %d, want %d", manifest.JournalRevision, activeRevision)
	}

	// The restored handler advertises a full-free snapshot at a later clock.
	// The live lease must still be overlaid and must not depend on idle reclaim.
	const recoveredNowMillis int64 = 20_000
	writeActiveLoopbackFreshSnapshot(t, snapshotPath, recoveredNowMillis)
	recoveredStore, recoveredServer, recoveredClient := startActiveLoopback(t, restoredJournal, snapshotPath, recoveredNowMillis, 128)
	defer stopActiveLoopback(recoveredServer, recoveredClient)

	status, body = loopbackDo(t, recoveredClient, loopbackRequest{method: http.MethodGet, url: recoveredServer.URL + "/status", token: "owner-token"})
	if status != http.StatusOK {
		t.Fatalf("status after restore = %d %s", status, body)
	}
	var statusAfter StatusResponse
	if err := json.Unmarshal(body, &statusAfter); err != nil {
		t.Fatalf("decode status after restore: %v", err)
	}
	if statusAfter.Live != 1 || len(statusAfter.Leases) != 1 || statusAfter.Leases[0].ID != leaseID ||
		statusAfter.Leases[0].State != string(model.LeaseActive) || statusAfter.Leases[0].EndMillis != 0 ||
		statusAfter.Leases[0].PodUID != "pod-uid-recover" {
		t.Fatalf("status after restore = %+v", statusAfter)
	}
	status, body = loopbackDo(t, recoveredClient, loopbackRequest{method: http.MethodGet, url: recoveredServer.URL + "/live-leases", token: "owner-token"})
	if status != http.StatusOK {
		t.Fatalf("live-leases after restore = %d %s", status, body)
	}
	var liveLeases LiveLeasesResponse
	if err := json.Unmarshal(body, &liveLeases); err != nil {
		t.Fatalf("decode live-leases after restore: %v", err)
	}
	if len(liveLeases.Leases) != 1 || liveLeases.Leases[0].ID != leaseID || liveLeases.Leases[0].State != string(model.LeaseActive) {
		t.Fatalf("live-leases after restore = %+v", liveLeases)
	}

	restoredRevision := recoveredStore.Revision()
	status, body = loopbackDo(t, recoveredClient, loopbackLeaseRequest(t, http.MethodPost, recoveredServer.URL, "/reserve", AdmitRequest{
		Pod:       activeLoopbackPod(2, "pod-uid-recover-blocked", 1536),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-recover-blocked",
	}, "owner-token"))
	if status != http.StatusConflict {
		t.Fatalf("reserve while recovered lease active = %d %s, want 409", status, body)
	}
	if recoveredStore.Revision() != restoredRevision {
		t.Fatalf("rejected recovered reserve changed revision to %d, want %d", recoveredStore.Revision(), restoredRevision)
	}
	reclaimed, err := recoveredStore.Reclaim(recoveredNowMillis+1_000_000, 1)
	if err != nil || len(reclaimed) != 0 {
		t.Fatalf("reclaim after restore = %+v err=%v, want none", reclaimed, err)
	}
	current, ok := recoveredStore.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
		t.Fatalf("active lease after reclaim = %+v ok=%v", current, ok)
	}
	if recoveredStore.Revision() != restoredRevision {
		t.Fatalf("reclaim after restore changed revision to %d, want %d", recoveredStore.Revision(), restoredRevision)
	}

	status, body = loopbackDo(t, recoveredClient, loopbackLeaseRequest(t, http.MethodPost, recoveredServer.URL, "/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-recover-no-evidence",
	}, "owner-token"))
	if status != http.StatusConflict {
		t.Fatalf("complete recovered lease without evidence = %d %s, want 409", status, body)
	}
	var errorBody ErrorResponse
	if err := json.Unmarshal(body, &errorBody); err != nil || errorBody.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("complete without evidence body = %s, want code %s", body, ErrorCodeTerminalEvidenceRequired)
	}
	if recoveredStore.Revision() != restoredRevision {
		t.Fatalf("rejected recovery completion changed revision to %d, want %d", recoveredStore.Revision(), restoredRevision)
	}

	evidence := lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       recoveredNowMillis,
		PodGoneAtMillis:        recoveredNowMillis,
		DeviceReleasedAtMillis: recoveredNowMillis,
		LeaseID:                leaseID,
		PodUID:                 "pod-uid-recover",
		CardID:                 "card-a",
		Node:                   "node-a",
	}
	status, body = loopbackDo(t, recoveredClient, loopbackLeaseRequest(t, http.MethodPost, recoveredServer.URL, "/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-recover-observer", TerminalEvidence: &evidence,
	}, "observer-token"))
	completed := decodeLoopbackLeaseResponse(t, status, body)
	if completed.Lease.State != string(model.LeaseReleased) || completed.Lease.EndMillis != recoveredNowMillis {
		t.Fatalf("completed recovered lease = %+v", completed.Lease)
	}
	if recoveredStore.Revision() != restoredRevision+1 {
		t.Fatalf("completion revision = %d, want %d", recoveredStore.Revision(), restoredRevision+1)
	}
	stored, ok := recoveredStore.TerminalEvidenceFor(leaseID)
	if !ok || !stored.PodGone || !stored.DeviceReleased || stored.ObservedBy != "observer" || stored.ObservedAtMillis != recoveredNowMillis {
		t.Fatalf("stored recovered evidence = %+v ok=%v", stored, ok)
	}

	stopActiveLoopback(recoveredServer, recoveredClient)

	// A second restart keeps the terminal evidence and returns capacity once.
	reopenedStore, err := lease.OpenActiveStore(restoredJournal)
	if err != nil {
		t.Fatalf("reopen restored journal: %v", err)
	}
	restoredLease, ok := reopenedStore.Manager().Get(leaseID)
	if !ok || restoredLease.State != model.LeaseReleased || restoredLease.EndMillis != recoveredNowMillis {
		t.Fatalf("reopened terminal lease = %+v ok=%v", restoredLease, ok)
	}
	reopenedEvidence, ok := reopenedStore.TerminalEvidenceFor(leaseID)
	if !ok || reopenedEvidence != stored {
		t.Fatalf("reopened evidence = %+v ok=%v, want %+v", reopenedEvidence, ok, stored)
	}
	nextPod := model.Pod{ID: "pod-recover-next", PodUID: "pod-uid-recover-next", Slices: 1, MemoryMiB: 1536}
	next, err := reopenedStore.Admit(nextPod, model.Placement{Node: "node-a", CardID: "card-a"}, model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
	}, recoveredNowMillis+1000)
	if err != nil {
		t.Fatalf("admit after recovered capacity return: %v", err)
	}
	nextPod.ID = "pod-recover-third"
	nextPod.PodUID = "pod-uid-recover-third"
	if _, err := reopenedStore.Admit(nextPod, model.Placement{Node: "node-a", CardID: "card-a"}, model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
	}, recoveredNowMillis+2000); err == nil {
		t.Fatalf("admit beyond returned capacity succeeded after lease %s", next.ID)
	}
}

func TestActiveLoopbackStaleAndFutureTelemetryRejected(t *testing.T) {
	directory := t.TempDir()
	journalPath := filepath.Join(directory, "leases.json")
	snapshotPath := filepath.Join(directory, "snapshot.json")
	writeActiveLoopbackFreshSnapshot(t, snapshotPath, activeLoopbackNowMillis)
	store, server, client := startActiveLoopback(t, journalPath, snapshotPath, activeLoopbackNowMillis, 128)
	defer stopActiveLoopback(server, client)

	status, body := loopbackDo(t, client, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/reserve", AdmitRequest{
		Pod:       activeLoopbackPod(1, "pod-uid-telemetry", 1536),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-telemetry",
	}, "owner-token"))
	reserved := decodeLoopbackLeaseResponse(t, status, body)
	pendingRevision := store.Revision()

	staleCases := []struct {
		name              string
		snapshotSampledAt int64
		cardSampledAt     int64
	}{
		{name: "old sample", snapshotSampledAt: activeLoopbackNowMillis - 2000, cardSampledAt: activeLoopbackNowMillis - 2000},
		{name: "future sample", snapshotSampledAt: activeLoopbackNowMillis + 1, cardSampledAt: activeLoopbackNowMillis + 1},
		{name: "missing sample", snapshotSampledAt: 0, cardSampledAt: 0},
		{name: "stale flag split", snapshotSampledAt: activeLoopbackNowMillis, cardSampledAt: activeLoopbackNowMillis},
	}
	for _, testCase := range staleCases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.name == "stale flag split" {
				writeActiveLoopbackStaleFlagSnapshot(t, snapshotPath, testCase.snapshotSampledAt)
			} else {
				writeActiveLoopbackSnapshot(t, snapshotPath, testCase.snapshotSampledAt, testCase.cardSampledAt, 2048, 0, 2048)
			}
			status, body := loopbackDo(t, client, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/activate", LeaseIDRequest{
				LeaseID: reserved.Lease.ID, RequestID: "activate-rejected-" + strings.ReplaceAll(testCase.name, " ", "-"),
			}, "owner-token"))
			if status != http.StatusConflict {
				t.Fatalf("activate with %s = %d %s, want 409", testCase.name, status, body)
			}
			var errorBody ErrorResponse
			if err := json.Unmarshal(body, &errorBody); err != nil || errorBody.Code != ErrorCodeActivationRejected {
				t.Fatalf("activate with %s body = %s, want code %s", testCase.name, body, ErrorCodeActivationRejected)
			}
			if store.Revision() != pendingRevision {
				t.Fatalf("rejected activation with %s changed revision to %d, want %d", testCase.name, store.Revision(), pendingRevision)
			}
			current, ok := store.Manager().Get(reserved.Lease.ID)
			if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
				t.Fatalf("lease after rejected activation = %+v ok=%v", current, ok)
			}
		})
	}

	writeActiveLoopbackFreshSnapshot(t, snapshotPath, activeLoopbackNowMillis)
	status, body = loopbackDo(t, client, loopbackLeaseRequest(t, http.MethodPost, server.URL, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-fresh",
	}, "owner-token"))
	activated := decodeLoopbackLeaseResponse(t, status, body)
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activate after fresh snapshot = %+v, want active", activated.Lease)
	}

	reserveCases := []struct {
		name              string
		snapshotSampledAt int64
		cardSampledAt     int64
		freeMiB           int64
		usedMiB           int64
		declaredFreeMiB   int64
	}{
		{name: "old sample", snapshotSampledAt: activeLoopbackNowMillis - 2000, cardSampledAt: activeLoopbackNowMillis - 2000, freeMiB: 2048, usedMiB: 0, declaredFreeMiB: 2048},
		{name: "future sample", snapshotSampledAt: activeLoopbackNowMillis + 1, cardSampledAt: activeLoopbackNowMillis + 1, freeMiB: 2048, usedMiB: 0, declaredFreeMiB: 2048},
		{name: "missing sample", snapshotSampledAt: 0, cardSampledAt: 0, freeMiB: 2048, usedMiB: 0, declaredFreeMiB: 2048},
		{name: "stale flag", snapshotSampledAt: activeLoopbackNowMillis, cardSampledAt: activeLoopbackNowMillis, freeMiB: 0, usedMiB: 0, declaredFreeMiB: 0},
	}
	for index, testCase := range reserveCases {
		t.Run("reserve_"+strings.ReplaceAll(testCase.name, " ", "-"), func(t *testing.T) {
			if testCase.name == "stale flag" {
				writeActiveLoopbackStaleFlagSnapshot(t, snapshotPath, testCase.snapshotSampledAt)
			} else {
				writeActiveLoopbackSnapshot(t, snapshotPath, testCase.snapshotSampledAt, testCase.cardSampledAt, testCase.freeMiB, testCase.usedMiB, testCase.declaredFreeMiB)
			}
			// Fresh store per case keeps the capacity empty and isolates rejection.
			caseJournal := filepath.Join(directory, fmt.Sprintf("reserve-%d.json", index))
			caseStore, caseServer, caseClient := startActiveLoopback(t, caseJournal, snapshotPath, activeLoopbackNowMillis, 128)
			defer stopActiveLoopback(caseServer, caseClient)
			revision := caseStore.Revision()
			status, body := loopbackDo(t, caseClient, loopbackLeaseRequest(t, http.MethodPost, caseServer.URL, "/reserve", AdmitRequest{
				Pod:       activeLoopbackPod(10+index, "pod-uid-rejected-"+fmt.Sprint(index), 1536),
				CardID:    "card-a",
				Node:      "node-a",
				RequestID: "reserve-rejected-" + fmt.Sprint(index),
			}, "owner-token"))
			if status != http.StatusConflict {
				t.Fatalf("reserve with %s = %d %s, want 409", testCase.name, status, body)
			}
			var errorBody ErrorResponse
			if err := json.Unmarshal(body, &errorBody); err != nil || !strings.Contains(errorBody.Error, "stale_telemetry") {
				t.Fatalf("reserve with %s body = %s, want stale_telemetry", testCase.name, body)
			}
			if caseStore.Revision() != revision || len(caseStore.Manager().List()) != 0 {
				t.Fatalf("reserve with %s mutated store: revision=%d leases=%d", testCase.name, caseStore.Revision(), len(caseStore.Manager().List()))
			}
		})
	}
}
