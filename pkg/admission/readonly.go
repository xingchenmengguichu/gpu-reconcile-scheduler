package admission

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	// defaultEventsLimit is the number of recent audit events returned when the
	// limit query parameter is absent.
	defaultEventsLimit = 50
	// maxEventsLimit bounds one GET /events response and its audit-log read.
	maxEventsLimit = 200
	// catalogClusterName labels the admission's single cluster in the
	// read-only catalog projection.
	catalogClusterName = "local"
)

// CardView is one trusted card snapshot entry returned by GET /cards. It never
// carries tenant, caller, or lease-owner metadata; live_leases is the current
// pending or active lease count on the card from the store snapshot.
type CardView struct {
	ID                      string `json:"id"`
	Node                    string `json:"node"`
	Zone                    string `json:"zone,omitempty"`
	UUID                    string `json:"uuid"`
	PCIAddress              string `json:"pci_address"`
	Form                    string `json:"form"`
	SliceCount              int    `json:"slice_count"`
	UsedSlices              int    `json:"used_slices"`
	MemoryMiB               int64  `json:"memory_mib"`
	DeclaredFreeMiB         int64  `json:"declared_free_mib"`
	MeasuredFreeMiB         int64  `json:"measured_free_mib"`
	MeasuredUsedMiB         int64  `json:"measured_used_mib"`
	MeasuredAtMillis        int64  `json:"measured_at_millis"`
	Stale                   bool   `json:"stale"`
	DeclaredSource          string `json:"declared_source"`
	DeclaredSampledAtMillis int64  `json:"declared_sampled_at_millis"`
	LiveLeases              int    `json:"live_leases"`
}

// CardsResponse is the GET /cards response wrapper.
type CardsResponse struct {
	Cards []CardView `json:"cards"`
}

// EventsResponse is the GET /events response wrapper. Events contains the most
// recent audit tail in ascending sequence order.
type EventsResponse struct {
	Events []AuditEvent `json:"events"`
}

// CatalogResponse is the GET /catalog response wrapper. Catalog is a read-only
// declared/measured/lease reconciliation projection; it never mutates leases
// or admission state.
type CatalogResponse struct {
	Catalog catalog.Snapshot `json:"catalog"`
}

// cardsView serves GET /cards from the trusted CardSource and the store
// snapshot. Only full-visibility identities may read the complete inventory;
// a tenant-scoped caller receives 403 because the response is not tenant
// filtered.
func (h *Handler) cardsView(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	identity := identityFrom(r)
	if len(identity.Tenants) > 0 {
		writeError(w, http.StatusForbidden, fmt.Sprintf("caller %q is not allowed to read all cards", identity.Name))
		return
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "cards does not accept a request body")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "cards does not accept query parameters")
		return
	}
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if h.cards == nil {
		writeError(w, http.StatusServiceUnavailable, "admission: trusted card source is unavailable")
		return
	}
	cards, err := h.cards.Cards(now)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "admission: card source: "+err.Error())
		return
	}
	snap, err := h.store.Snapshot()
	if err != nil {
		h.writeLeaseError(w, "cards", err)
		return
	}
	liveByCard := make(map[string]int)
	for _, current := range snap.Leases {
		if current.State != model.LeasePending && current.State != model.LeaseActive {
			continue
		}
		liveByCard[current.Placement.CardID]++
	}
	views := make([]CardView, 0, len(cards))
	for _, card := range cards {
		views = append(views, toCardView(card, liveByCard[card.ID], h.nodeZones[card.Node]))
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Node == views[j].Node {
			return views[i].ID < views[j].ID
		}
		return views[i].Node < views[j].Node
	})
	writeJSON(w, http.StatusOK, CardsResponse{Cards: views})
}

func toCardView(card model.Card, liveLeases int, zone string) CardView {
	return CardView{
		ID:                      card.ID,
		Node:                    card.Node,
		Zone:                    zone,
		UUID:                    card.UUID,
		PCIAddress:              card.PCIAddress,
		Form:                    string(card.Form),
		SliceCount:              card.SliceCount,
		UsedSlices:              card.UsedSlices,
		MemoryMiB:               card.MemoryMiB,
		DeclaredFreeMiB:         card.DeclaredFreeMiB,
		MeasuredFreeMiB:         card.MeasuredFreeMiB,
		MeasuredUsedMiB:         card.MeasuredUsedMiB,
		MeasuredAtMillis:        card.MeasuredAtMillis,
		Stale:                   card.Stale,
		DeclaredSource:          card.DeclaredSource,
		DeclaredSampledAtMillis: card.DeclaredSampledAtMillis,
		LiveLeases:              liveLeases,
	}
}

// catalogView serves GET /catalog from the trusted card source, the current
// store lease snapshot, and the configured gate freshness. Only
// full-visibility identities may read the complete catalog; a tenant-scoped
// caller receives 403 because the response is not tenant filtered.
func (h *Handler) catalogView(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	identity := identityFrom(r)
	if len(identity.Tenants) > 0 {
		writeError(w, http.StatusForbidden, fmt.Sprintf("caller %q is not allowed to read the catalog", identity.Name))
		return
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "catalog does not accept a request body")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "catalog does not accept query parameters")
		return
	}
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if h.cards == nil {
		writeError(w, http.StatusServiceUnavailable, "admission: trusted card source is unavailable")
		return
	}
	if h.gate.MaxAgeMillis <= 0 {
		writeError(w, http.StatusServiceUnavailable, "admission: catalog reconciliation requires a positive gate max age")
		return
	}
	cards, err := h.cards.Cards(now)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "admission: card source: "+err.Error())
		return
	}
	snap, err := h.store.Snapshot()
	if err != nil {
		h.writeLeaseError(w, "catalog", err)
		return
	}
	declared, measured, leases := catalogSamples(cards, snap.Leases, h.nodeZones)
	result, err := catalog.Reconcile(catalog.Config{
		NowMillis:            now,
		MaxAgeMillis:         h.gate.MaxAgeMillis,
		DeclaredMaxAgeMillis: h.gate.DeclaredMaxAgeMillis,
	}, declared, measured, leases)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "admission: catalog reconciliation: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, CatalogResponse{Catalog: result})
}

func catalogSamples(cards []model.Card, leases []model.Lease, zones map[string]string) ([]catalog.DeclaredSample, []catalog.MeasuredSample, []catalog.LeaseSample) {
	declared := make([]catalog.DeclaredSample, 0, len(cards))
	measured := make([]catalog.MeasuredSample, 0, len(cards))
	for _, card := range cards {
		zone := zones[card.Node]
		freeSlices := 0
		if card.MeasuredSliceKnown {
			freeSlices = card.SliceCount - card.MeasuredUsedSlices
		}
		measured = append(measured, catalog.MeasuredSample{
			Cluster: catalogClusterName, Node: card.Node, Zone: zone, CardID: card.ID,
			UUID: card.UUID, PCIAddress: card.PCIAddress, Form: string(card.Form),
			SliceCount: card.SliceCount, MemoryMiB: card.MemoryMiB,
			FreeSlices: freeSlices, UsedSlices: card.MeasuredUsedSlices, SliceKnown: card.MeasuredSliceKnown,
			FreeMemoryMiB: card.MeasuredFreeMiB, UsedMemoryMiB: card.MeasuredUsedMiB,
			SampledAtMillis: card.MeasuredAtMillis,
		})
		if card.DeclaredKnown {
			declared = append(declared, catalog.DeclaredSample{
				Cluster: catalogClusterName, Node: card.Node, Zone: zone, CardID: card.ID,
				UUID: card.UUID, PCIAddress: card.PCIAddress, Form: string(card.Form),
				SliceCount: card.SliceCount, MemoryMiB: card.MemoryMiB,
				FreeSlices: card.FreeSlices(), FreeMemoryMiB: card.DeclaredFreeMiB,
				SampledAtMillis: card.DeclaredSampledAtMillis,
				Epoch:           uint64(card.AllocatorEpoch), Sequence: uint64(card.AllocatorSequence),
				Static: card.DeclaredSource == model.DeclaredSourceStaticCapacity,
			})
		}
	}
	live := make([]catalog.LeaseSample, 0, len(leases))
	for _, current := range leases {
		if current.State != model.LeasePending && current.State != model.LeaseActive {
			continue
		}
		if current.Slices == 0 && current.MemoryMiB == 0 {
			continue
		}
		live = append(live, catalog.LeaseSample{
			ID: current.ID, Cluster: catalogClusterName,
			Node: current.Placement.Node, CardID: current.Placement.CardID,
			Slices: current.Slices, MemoryMiB: current.MemoryMiB,
		})
	}
	return declared, measured, live
}

// eventsView serves GET /events?limit=N from the optional audit log. A disabled
// audit log returns an empty array rather than an error. Only full-visibility
// identities may read the audit tail; a tenant-scoped caller receives 403
// because audit events are not tenant filtered.
func (h *Handler) eventsView(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	identity := identityFrom(r)
	if len(identity.Tenants) > 0 {
		writeError(w, http.StatusForbidden, fmt.Sprintf("caller %q is not allowed to read all audit events", identity.Name))
		return
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "events does not accept a request body")
		return
	}
	limit, err := parseEventsQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.audit == nil {
		writeJSON(w, http.StatusOK, EventsResponse{Events: []AuditEvent{}})
		return
	}
	events, err := h.audit.Tail(limit)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "admission: audit log unavailable: "+err.Error())
		return
	}
	if events == nil {
		events = []AuditEvent{}
	}
	writeJSON(w, http.StatusOK, EventsResponse{Events: events})
}

func parseEventsQuery(rawQuery string) (int, error) {
	if rawQuery == "" {
		return defaultEventsLimit, nil
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return 0, fmt.Errorf("invalid query: %w", err)
	}
	for key, entries := range values {
		if key != "limit" {
			return 0, fmt.Errorf("unknown query parameter %q", key)
		}
		if len(entries) != 1 {
			return 0, fmt.Errorf("query parameter %q must be specified once", key)
		}
	}
	entries, ok := values["limit"]
	if !ok {
		return defaultEventsLimit, nil
	}
	raw := entries[0]
	if raw == "" {
		return 0, fmt.Errorf("limit must not be empty")
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}
	if limit < 1 || limit > maxEventsLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxEventsLimit)
	}
	return limit, nil
}
