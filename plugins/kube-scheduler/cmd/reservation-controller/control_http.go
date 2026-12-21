package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const maxControlBodyBytes = 1 << 20

type controlPod struct {
	ID             string `json:"id"`
	PodUID         string `json:"pod_uid,omitempty"`
	Slices         int    `json:"slices"`
	MemoryMiB      int64  `json:"memory_mib"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	DeadlineMillis int64  `json:"deadline_ms,omitempty"`
	Priority       int    `json:"priority,omitempty"`
	Tenant         string `json:"tenant,omitempty"`
	Sensitive      bool   `json:"sensitive,omitempty"`
}

type controlSubmit struct {
	ID                  string                   `json:"id"`
	Contact             string                   `json:"contact"`
	Namespace           string                   `json:"namespace,omitempty"`
	ClaimName           string                   `json:"claim_name,omitempty"`
	PodName             string                   `json:"pod_name,omitempty"`
	Pod                 controlPod               `json:"pod"`
	EarliestStartMillis int64                    `json:"earliest_start_millis,omitempty"`
	DurationMillis      int64                    `json:"duration_millis"`
	TopologyConstraint  topology.Constraint      `json:"topology_constraint,omitempty"`
	PodImage            string                   `json:"pod_image"`
	PodCommand          []string                 `json:"pod_command,omitempty"`
	Tolerations         []reservation.Toleration `json:"tolerations,omitempty"`
}

type controlCancel struct {
	RequestID string `json:"request_id"`
}

// newControlHandler returns an authenticated submit/cancel HTTP surface. An
// empty token disables the control API rather than exposing it unauthenticated.
func newControlHandler(ctrl *Controller, client AdmissionClient, token string) http.Handler {
	if token == "" {
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/submit", func(w http.ResponseWriter, r *http.Request) {
		if !authorizedControlRequest(w, r, token) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var payload controlSubmit
		if !decodeControlJSON(w, r, &payload) {
			return
		}
		req := reservation.Request{
			ID: payload.ID, Contact: payload.Contact, Namespace: payload.Namespace,
			ClaimName: payload.ClaimName, PodName: payload.PodName,
			Pod: model.Pod{
				ID: payload.Pod.ID, PodUID: payload.Pod.PodUID, Slices: payload.Pod.Slices,
				MemoryMiB: payload.Pod.MemoryMiB, DurationMillis: payload.Pod.DurationMillis,
				DeadlineMillis: payload.Pod.DeadlineMillis, Priority: payload.Pod.Priority,
				Tenant: payload.Pod.Tenant, Sensitive: payload.Pod.Sensitive,
			},
			EarliestStartMillis: payload.EarliestStartMillis,
			DurationMillis:      payload.DurationMillis,
			TopologyConstraint:  payload.TopologyConstraint,
			PodImage:            payload.PodImage,
			PodCommand:          append([]string(nil), payload.PodCommand...),
			Tolerations:         append([]reservation.Toleration(nil), payload.Tolerations...),
		}
		if err := ctrl.Submit(req, time.Now().UnixMilli()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeControlJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "request_id": req.ID})
	})
	mux.HandleFunc("/v1/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !authorizedControlRequest(w, r, token) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var payload controlCancel
		if !decodeControlJSON(w, r, &payload) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := ctrl.Cancel(ctx, payload.RequestID, time.Now().UnixMilli(), client); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"cancelled": true, "request_id": payload.RequestID})
	})
	return mux
}

func authorizedControlRequest(w http.ResponseWriter, r *http.Request, token string) bool {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) ||
		subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(header, prefix)), []byte(token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func decodeControlJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		http.Error(w, "invalid JSON body: trailing data", http.StatusBadRequest)
		return false
	}
	return true
}

func writeControlJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
