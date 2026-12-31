// Command fake-admission is a minimal in-memory admission stand-in for the
// multi-card kind e2e run. It implements only the lease endpoints the
// multi-card gate controller calls: /reserve-selection, /bind, /activate,
// /abort, /status, /healthz, and /readyz. It selects the first free synthetic
// device and enforces one live lease per card. It is a test fixture, not a
// replacement for the single-writer admission service.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type leaseView struct {
	ID               string `json:"id"`
	PodID            string `json:"pod_id"`
	PodUID           string `json:"pod_uid,omitempty"`
	PodBoundMillis   int64  `json:"pod_bound_millis,omitempty"`
	CardID           string `json:"card_id"`
	Node             string `json:"node"`
	DeviceID         string `json:"device_id,omitempty"`
	PartitionID      string `json:"partition_id,omitempty"`
	ClaimID          string `json:"claim_id,omitempty"`
	AllocationID     string `json:"allocation_id,omitempty"`
	ClaimUID         string `json:"claim_uid,omitempty"`
	Source           string `json:"source,omitempty"`
	State            string `json:"state"`
	DurationMillis   int64  `json:"duration_millis,omitempty"`
	StartMillis      int64  `json:"start_millis"`
	ActivationMillis int64  `json:"activation_millis,omitempty"`
	EndMillis        int64  `json:"end_millis"`
	LastActiveMillis int64  `json:"last_active_millis"`
	MemoryMiB        int64  `json:"memory_mib"`
	Slices           int    `json:"slices"`
	Tenant           string `json:"tenant"`
	Sensitive        bool   `json:"sensitive"`
	RequestID        string `json:"request_id,omitempty"`
}

type leaseResponse struct {
	Lease    leaseView `json:"lease"`
	Replayed bool      `json:"replayed,omitempty"`
}

type statusResponse struct {
	Epoch    uint64      `json:"epoch"`
	Revision uint64      `json:"revision"`
	Live     int         `json:"live"`
	Terminal int         `json:"terminal"`
	Leases   []leaseView `json:"leases"`
}

type selectionRequest struct {
	Pod struct {
		ID        string `json:"id"`
		Slices    int    `json:"slices"`
		MemoryMiB int64  `json:"memory_mib"`
	} `json:"pod"`
	ClaimID      string `json:"claim_id"`
	AllocationID string `json:"allocation_id"`
	RequestID    string `json:"request_id"`
	Source       string `json:"source"`
}

type bindRequest struct {
	LeaseID   string `json:"lease_id"`
	ClaimID   string `json:"claim_id,omitempty"`
	ClaimUID  string `json:"claim_uid,omitempty"`
	PodUID    string `json:"pod_uid,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type leaseIDRequest struct {
	LeaseID   string `json:"lease_id"`
	RequestID string `json:"request_id,omitempty"`
}

type server struct {
	mu          sync.Mutex
	node        string
	devices     []string
	leases      map[string]*leaseView
	order       []string
	byRequest   map[string]string
	byAlloc     map[string]string
	bindHistory map[string]bindRequest
	revision    uint64
	nextID      int
	now         func() time.Time
}

func newServer(node string, devices []string) *server {
	return &server{
		node: node, devices: devices, leases: map[string]*leaseView{},
		byRequest: map[string]string{}, byAlloc: map[string]string{},
		bindHistory: map[string]bindRequest{}, now: time.Now,
	}
}

func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz", "/readyz":
		w.WriteHeader(http.StatusOK)
	case "/reserve-selection":
		s.reserveSelection(w, r)
	case "/bind":
		s.bind(w, r)
	case "/activate":
		s.transition(w, r, "active")
	case "/abort":
		s.transition(w, r, "failed")
	case "/status":
		s.status(w, r)
	default:
		writeError(w, http.StatusNotFound, "unknown path")
	}
}

func decodeStrict(r *http.Request, out any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(out)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	code := ""
	if strings.Contains(message, "card_occupied") {
		code = "card_occupied"
	}
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func (s *server) liveCountLocked() int {
	live := 0
	for _, lease := range s.leases {
		if lease.State == "pending" || lease.State == "active" {
			live++
		}
	}
	return live
}

func (s *server) reserveSelection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request selectionRequest
	if err := decodeStrict(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "decode selection request: "+err.Error())
		return
	}
	if request.Pod.ID == "" || request.ClaimID == "" || request.AllocationID == "" || request.RequestID == "" || request.Source == "" {
		writeError(w, http.StatusBadRequest, "selection request is missing required fields")
		return
	}
	if request.Pod.Slices < 0 || request.Pod.MemoryMiB < 0 {
		writeError(w, http.StatusBadRequest, "selection request has negative resources")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.byRequest[request.RequestID]; ok {
		writeJSON(w, http.StatusOK, leaseResponse{Lease: *s.leases[id], Replayed: true})
		return
	}
	if id, ok := s.byAlloc[request.AllocationID]; ok {
		writeJSON(w, http.StatusOK, leaseResponse{Lease: *s.leases[id], Replayed: true})
		return
	}
	occupied := map[string]bool{}
	for _, lease := range s.leases {
		if lease.State == "pending" || lease.State == "active" {
			occupied[lease.CardID] = true
		}
	}
	var device string
	for _, candidate := range s.devices {
		if !occupied[candidate] {
			device = candidate
			break
		}
	}
	if device == "" {
		writeError(w, http.StatusConflict, "card_occupied: no free synthetic card")
		return
	}
	s.nextID++
	now := s.now().UnixMilli()
	lease := &leaseView{
		ID: fmt.Sprintf("lease-%d", s.nextID), PodID: request.Pod.ID,
		CardID: device, Node: s.node, DeviceID: s.node + "/" + device,
		ClaimID: request.ClaimID, AllocationID: request.AllocationID, Source: request.Source,
		State: "pending", StartMillis: now, LastActiveMillis: now,
		MemoryMiB: request.Pod.MemoryMiB, Slices: request.Pod.Slices, RequestID: request.RequestID,
	}
	s.leases[lease.ID] = lease
	s.order = append(s.order, lease.ID)
	s.byRequest[request.RequestID] = lease.ID
	s.byAlloc[request.AllocationID] = lease.ID
	s.revision++
	log.Printf("selection lease=%s pod=%s card=%s device=%s claim=%s", lease.ID, lease.PodID, lease.CardID, lease.DeviceID, lease.ClaimID)
	writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease})
}

func (s *server) bind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request bindRequest
	if err := decodeStrict(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "decode bind request: "+err.Error())
		return
	}
	if request.LeaseID == "" || (request.ClaimID == "" && request.ClaimUID == "" && request.PodUID == "") {
		writeError(w, http.StatusBadRequest, "bind request is missing identity fields")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lease, ok := s.leases[request.LeaseID]
	if !ok {
		writeError(w, http.StatusNotFound, "lease not found")
		return
	}
	if lease.State != "pending" && lease.State != "active" {
		writeError(w, http.StatusConflict, "lease is terminal")
		return
	}
	if request.RequestID != "" {
		if previous, seen := s.bindHistory[request.RequestID]; seen {
			if previous != request {
				writeError(w, http.StatusConflict, "request_id was already used for a different binding")
				return
			}
			writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease, Replayed: true})
			return
		}
	}
	if request.ClaimID != "" && lease.ClaimID != "" && lease.ClaimID != request.ClaimID {
		writeError(w, http.StatusConflict, "lease claim id differs")
		return
	}
	if request.ClaimUID != "" {
		if lease.ClaimUID != "" && lease.ClaimUID != request.ClaimUID {
			writeError(w, http.StatusConflict, "lease claim UID differs")
			return
		}
		lease.ClaimUID = request.ClaimUID
	}
	if request.ClaimID != "" {
		lease.ClaimID = request.ClaimID
	}
	if request.PodUID != "" {
		if lease.PodUID != "" && lease.PodUID != request.PodUID {
			writeError(w, http.StatusConflict, "lease pod UID differs")
			return
		}
		if lease.PodUID == "" {
			lease.PodBoundMillis = s.now().UnixMilli()
		}
		lease.PodUID = request.PodUID
	}
	if request.RequestID != "" {
		s.bindHistory[request.RequestID] = request
	}
	s.revision++
	writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease})
}

func (s *server) transition(w http.ResponseWriter, r *http.Request, target string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request leaseIDRequest
	if err := decodeStrict(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "decode transition request: "+err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lease, ok := s.leases[request.LeaseID]
	if !ok {
		writeError(w, http.StatusNotFound, "lease not found")
		return
	}
	if target == "active" {
		if lease.State == "active" {
			writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease, Replayed: true})
			return
		}
		if lease.State != "pending" {
			writeError(w, http.StatusConflict, "lease is not pending")
			return
		}
		lease.State = "active"
		lease.ActivationMillis = s.now().UnixMilli()
		lease.LastActiveMillis = lease.ActivationMillis
	} else {
		if lease.State == "failed" || lease.State == "released" {
			writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease, Replayed: true})
			return
		}
		now := s.now().UnixMilli()
		lease.State = "failed"
		lease.EndMillis = now
		lease.LastActiveMillis = now
	}
	s.revision++
	log.Printf("transition lease=%s state=%s", lease.ID, lease.State)
	writeJSON(w, http.StatusOK, leaseResponse{Lease: *lease})
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	leases := make([]leaseView, 0, len(s.order))
	for _, id := range s.order {
		leases = append(leases, *s.leases[id])
	}
	live := s.liveCountLocked()
	writeJSON(w, http.StatusOK, statusResponse{
		Revision: s.revision, Live: live, Terminal: len(leases) - live, Leases: leases,
	})
}

func main() {
	listen := flag.String("listen", ":8080", "listen address")
	node := flag.String("node", "", "synthetic node name")
	devices := flag.String("devices", "gpu-0,gpu-1", "comma-separated synthetic device names")
	flag.Parse()
	if strings.TrimSpace(*node) == "" {
		fmt.Fprintln(os.Stderr, "fake-admission: -node is required")
		os.Exit(2)
	}
	var parsed []string
	for _, device := range strings.Split(*devices, ",") {
		device = strings.TrimSpace(device)
		if device != "" {
			parsed = append(parsed, device)
		}
	}
	if len(parsed) == 0 {
		fmt.Fprintln(os.Stderr, "fake-admission: -devices is empty")
		os.Exit(2)
	}
	handler := newServer(strings.TrimSpace(*node), parsed)
	httpServer := &http.Server{Addr: *listen, Handler: http.HandlerFunc(handler.handle), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("fake-admission listening on %s node=%s devices=%v", *listen, strings.TrimSpace(*node), parsed)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
