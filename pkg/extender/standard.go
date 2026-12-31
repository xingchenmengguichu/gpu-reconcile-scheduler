package extender

// This file implements the standard kube-scheduler extender wire protocol. The
// card-based protocol in server.go remains available; upstream schedulers use
// the /extender prefix so both surfaces can coexist.
//
// The wire types deliberately do not import k8s.io/api. Only the fields this
// extender needs are decoded, and unknown fields are ignored, so a scheduler
// upgrade that adds fields does not break the service. Field names follow the
// upstream structs, which have no JSON tags: Pod, Nodes, NodeNames, Error.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

// MaxExtenderPriority is the upper bound of the kube-scheduler extender score
// range. The internal score is 0..100; it is mapped linearly to 0..10 so an
// extender cannot dominate framework plugins by an order of magnitude.
const MaxExtenderPriority int64 = 10

// maxStandardBodyBytes leaves room for full Node objects. A large cluster
// should set nodeCacheCapable: true so the scheduler sends NodeNames only.
const maxStandardBodyBytes = 4 << 20

// maxRequestedSlices bounds the int64-to-int conversion. It is far above any
// real device or pod request and keeps a malformed annotation from wrapping.
const maxRequestedSlices int64 = 1 << 20

// Annotations accepted on a pod. They are the stable integration contract for
// schedulers that cannot express slice or memory requests as extended
// resources.
const (
	AnnotationSlices    = "gpu-reconcile/slices"
	AnnotationMemoryMiB = "gpu-reconcile/memory-mib"
	AnnotationSensitive = "gpu-reconcile/sensitive"
	AnnotationCard      = "gpu-reconcile/card"
	AnnotationTenant    = "gpu-reconcile/tenant"
	// AnnotationMode marks a Pod enrolled by the opt-in multi-card DRA webhook.
	// Pods carrying ModeMultiCardDRA go through the measured gate, feasibility,
	// and strict-lease path even though they also declare resource claims.
	AnnotationMode   = "gpu-reconcile/mode"
	ModeMultiCardDRA = "multicard-dra"
	// AnnotationLeaseCardID and AnnotationLeaseNode are optional lease hints
	// written by the gate controller on enrolled multi-card DRA Pods. When
	// present, strict lease mode requires them to match the live lease.
	AnnotationLeaseCardID = "gpu-reconcile/lease-card-id"
	AnnotationLeaseNode   = "gpu-reconcile/lease-node"
	resourceGPU           = "nvidia.com/gpu"
	resourceGPUMemoryMiB  = "nvidia.com/gpumem"
)

// ExtenderArgs matches k8s.io/kube-scheduler/extender/v1.ExtenderArgs.
type ExtenderArgs struct {
	Pod       *ExtenderPod      `json:"Pod"`
	Nodes     *ExtenderNodeList `json:"Nodes"`
	NodeNames *[]string         `json:"NodeNames"`
}

// ExtenderFilterResult matches the upstream result type. NodeNames is set when
// the request used NodeNames; Nodes is set when the request carried full node
// objects.
type ExtenderFilterResult struct {
	Nodes                      *ExtenderNodeList `json:"Nodes,omitempty"`
	NodeNames                  *[]string         `json:"NodeNames,omitempty"`
	FailedNodes                map[string]string `json:"FailedNodes,omitempty"`
	FailedAndUnresolvableNodes map[string]string `json:"FailedAndUnresolvableNodes,omitempty"`
	Error                      string            `json:"Error,omitempty"`
}

// HostPriority is one entry of the prioritize response. The upstream response
// type is a JSON array, not an object.
type HostPriority struct {
	Host  string `json:"Host"`
	Score int64  `json:"Score"`
}

// HostPriorityList is the upstream prioritize response body.
type HostPriorityList []HostPriority

// ExtenderPreemptionArgs matches the upstream preemption request. A scheduler
// fills exactly one of the two victim maps depending on nodeCacheCapable.
type ExtenderPreemptionArgs struct {
	Pod                   *ExtenderPod            `json:"Pod"`
	NodeNameToVictims     map[string]*Victims     `json:"NodeNameToVictims"`
	NodeNameToMetaVictims map[string]*MetaVictims `json:"NodeNameToMetaVictims"`
}

// ExtenderPreemptionResult matches the upstream preemption response. Reason is
// an optional fail-closed diagnostic that upstream schedulers ignore as an
// unknown field; an empty victim map already removes every node.
type ExtenderPreemptionResult struct {
	NodeNameToMetaVictims map[string]*MetaVictims `json:"NodeNameToMetaVictims"`
	Reason                string                  `json:"reason,omitempty"`
}

// Victims carries full victim pods.
type Victims struct {
	Pods             []*ExtenderPod `json:"Pods"`
	NumPDBViolations int64          `json:"NumPDBViolations"`
}

// MetaPod carries only a victim UID.
type MetaPod struct {
	UID string `json:"UID"`
}

// MetaVictims carries meta victims.
type MetaVictims struct {
	Pods             []*MetaPod `json:"Pods"`
	NumPDBViolations int64      `json:"NumPDBViolations"`
}

// ExtenderContainer is the subset of corev1.Container this extender reads.
type ExtenderContainer struct {
	RestartPolicy string `json:"restartPolicy,omitempty"`
	Resources     struct {
		Requests map[string]json.RawMessage `json:"requests"`
		Claims   []json.RawMessage          `json:"claims"`
	} `json:"resources"`
}

// ExtenderPod is the subset of corev1.Pod this extender reads.
type ExtenderPod struct {
	Metadata struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		UID         string            `json:"uid"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Priority       *int32                     `json:"priority"`
		Containers     []ExtenderContainer        `json:"containers"`
		InitContainers []ExtenderContainer        `json:"initContainers"`
		Overhead       map[string]json.RawMessage `json:"overhead"`
		ResourceClaims []json.RawMessage          `json:"resourceClaims"`
	} `json:"spec"`
}

// ExtenderNodeList is a node list with opaque node objects. Filtering only
// reads metadata.name and re-emits the original object.
type ExtenderNodeList struct {
	Items []json.RawMessage `json:"items"`
}

// ready reports whether the configured telemetry source can serve decisions.
// The card API works without a snapshot, so an unconfigured standard path
// stays ready unless -require-telemetry makes the missing source a readiness
// failure. A configured snapshot is read through the same ownership-filtered
// catalog the decision paths use: at least one eligible card must be fresh
// under the gate's current staleness predicate, otherwise every GPU filter
// request would reject all cards as stale or report no cards even though the
// file parses.
func (h *Handler) ready(w http.ResponseWriter, _ *http.Request) {
	if _, reason := h.standardReadiness(h.nowMillis()); reason != "" {
		http.Error(w, reason, http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// standardReadiness is the single readiness decision shared by /readyz and
// the admin overview. It resolves the configured telemetry source through the
// same ownership-filtered catalog and handler clock the standard decision
// paths use, and returns the parsed catalog plus the first not-ready reason
// (empty when ready). The catalog is nil when no source is configured or the
// source cannot be read, and non-nil after a successful parse even when every
// card is stale or filtered out.
func (h *Handler) standardReadiness(nowMillis int64) (map[string][]model.Card, string) {
	if h.snapshotPath == "" && h.snapshotDir == "" {
		if h.requireTelemetry {
			return nil, "no telemetry source configured"
		}
		return nil, ""
	}
	if h.snapshotPath != "" && h.snapshotDir != "" {
		return nil, "telemetry snapshot and directory are both configured"
	}
	cards, err := h.standardCatalog()
	if err != nil {
		return nil, err.Error()
	}
	gate, err := h.gateForState(h.store.Snapshot(), nowMillis)
	if err != nil {
		return cards, err.Error()
	}
	eligible := 0
	for _, nodeCards := range cards {
		for _, card := range nodeCards {
			eligible++
			if !cardStaleForGate(card, gate) {
				return cards, ""
			}
		}
	}
	if eligible == 0 {
		return cards, "telemetry snapshot has no eligible lease cards after ownership filtering"
	}
	return cards, "telemetry snapshot is stale"
}

func (h *Handler) standardFilter(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStandardBodyBytes)
	var args ExtenderArgs
	if err := decodeStandardExtenderBody(r.Body, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	names, raw, err := standardNodeSet(&args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil {
		if errors.Is(err, errUnmanagedPod) {
			// DRA-claim pods are outside the lease/card extender path. Pass all
			// nodes through so the scheduler's DRA path can handle them.
			writeStandardFilter(w, &args, names, raw, nil)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The extender governs GPU placement only. A pod without a GPU or GPU
	// memory request is admitted everywhere so enabling the extender does not
	// change CPU-only scheduling.
	if pod.Slices == 0 && pod.MemoryMiB == 0 {
		writeStandardFilter(w, &args, names, raw, nil)
		return
	}
	cards, err := h.standardCatalog()
	if err != nil {
		// The standard protocol reports a catalog failure with HTTP 200 and an
		// Error field; count it as an error even though the status is 200.
		h.registry.Add("extender_errors_total", metrics.Labels{"method": "standard_filter"}, 1)
		writeJSON(w, ExtenderFilterResult{Error: err.Error()})
		return
	}
	gate, err := h.gateForState(h.store.Snapshot(), h.nowMillis())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	// Publish one complete card view for the dashboards. The card-based path
	// does the same from the request cards; the standard path only has the
	// snapshot, so every card in it is reported.
	staleSeries := make([]metrics.Series, 0, len(cards))
	gapSeries := make([]metrics.Series, 0, len(cards))
	admitted := make([]string, 0, len(names))
	failed := make(map[string]string)
	for _, nodeCards := range cards {
		for _, card := range nodeCards {
			stale := 0.0
			if cardStaleForGate(card, gate) {
				stale = 1
			}
			labels := metrics.Labels{"node": card.Node, "card": card.ID}
			staleSeries = append(staleSeries, metrics.Series{Labels: labels, Value: stale})
			gapSeries = append(gapSeries, metrics.Series{Labels: labels, Value: float64(card.GapMiB())})
		}
	}
	h.registry.ReplaceGauge("directory_stale_cards", staleSeries)
	h.registry.ReplaceGauge("reconcile_gap_mib", gapSeries)
	leases, err := h.liveLeaseSnapshot(r.Context())
	if err != nil {
		h.registry.Add("extender_errors_total", metrics.Labels{"method": "standard_filter"}, 1)
		failed := make(map[string]string, len(names))
		for _, name := range names {
			failed[name] = ReasonLeaseUnavailable
		}
		writeStandardFilter(w, &args, []string{}, raw, failed)
		return
	}
	leasesByNode := groupLiveLeasesByNode(leases)
	leaseIdentity := podLeaseIdentityFrom(args.Pod)
	effectiveCards := effectiveLeaseCatalog(cards, leases, pod.PodUID)
	for _, name := range names {
		nodeCards := effectiveCards[name]
		if len(nodeCards) == 0 {
			failed[name] = "no_cards"
			continue
		}
		if h.requireLease {
			if matched, reason := matchingPodLease(leasesByNode[name], leaseIdentity, name); !matched {
				failed[name] = reason
				continue
			}
		}
		reason := ""
		ok := false
		for _, card := range nodeCards {
			if declaredReason := h.strictDeclaredReason(card); declaredReason != "" {
				reason = betterReason(reason, declaredReason)
				continue
			}
			decision := gate.Check(pod, card)
			h.registry.Add("reconcile_decisions_total", metrics.Labels{
				"decision": decisionName(decision.Admit),
				"reason":   decision.Reason,
				"node":     card.Node,
				"card":     card.ID,
			}, 1)
			if !decision.Admit {
				reason = betterReason(reason, decision.Reason)
				continue
			}
			fit := h.checker.Check(pod, card)
			if !fit.Admit {
				h.registry.Add("feasibility_rejections_total", metrics.Labels{
					"reason": fit.Reason,
					"node":   card.Node,
					"card":   card.ID,
				}, 1)
				reason = betterReason(reason, fit.Reason)
				continue
			}
			ok = true
		}
		if ok {
			admitted = append(admitted, name)
			continue
		}
		if reason == "" {
			reason = "no_cards"
		}
		failed[name] = reason
	}
	writeStandardFilter(w, &args, admitted, raw, failed)
}

func writeStandardFilter(w http.ResponseWriter, args *ExtenderArgs, names []string, raw map[string]json.RawMessage, failed map[string]string) {
	result := ExtenderFilterResult{
		FailedNodes:                failed,
		FailedAndUnresolvableNodes: map[string]string{},
	}
	if args.NodeNames != nil {
		result.NodeNames = &names
	} else {
		items := make([]json.RawMessage, 0, len(names))
		for _, name := range names {
			if item, ok := raw[name]; ok {
				items = append(items, item)
			}
		}
		result.Nodes = &ExtenderNodeList{Items: items}
	}
	writeJSON(w, result)
}

func (h *Handler) standardPrioritize(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStandardBodyBytes)
	var args ExtenderArgs
	if err := decodeStandardExtenderBody(r.Body, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	names, _, err := standardNodeSet(&args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil {
		if errors.Is(err, errUnmanagedPod) {
			result := make(HostPriorityList, 0, len(names))
			for _, name := range names {
				result = append(result, HostPriority{Host: name, Score: MaxExtenderPriority})
			}
			writeJSON(w, result)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result := make(HostPriorityList, 0, len(names))
	if pod.Slices == 0 && pod.MemoryMiB == 0 {
		for _, name := range names {
			result = append(result, HostPriority{Host: name, Score: MaxExtenderPriority})
		}
		writeJSON(w, result)
		return
	}
	cards, err := h.standardCatalog()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	state := h.store.Snapshot()
	gate, err := h.gateForState(state, h.nowMillis())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	leases, err := h.liveLeaseSnapshot(r.Context())
	if err != nil {
		h.registry.Add("extender_errors_total", metrics.Labels{"method": "standard_prioritize"}, 1)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	leasesByNode := groupLiveLeasesByNode(leases)
	leaseIdentity := podLeaseIdentityFrom(args.Pod)
	effectiveCards := effectiveLeaseCatalog(cards, leases, pod.PodUID)
	if !h.policyEnabled() {
		scorer := scoring.Scorer{Weights: state.Weights}
		for _, name := range names {
			if h.requireLease {
				if matched, _ := matchingPodLease(leasesByNode[name], leaseIdentity, name); !matched {
					continue
				}
			}
			best := -1.0
			for _, card := range effectiveCards[name] {
				if h.strictDeclaredReason(card) != "" {
					continue
				}
				if decision := gate.Check(pod, card); !decision.Admit {
					continue
				}
				if decision := h.checker.Check(pod, card); !decision.Admit {
					continue
				}
				if score := scorer.Score(pod, card); score > best {
					best = score
				}
			}
			if best < 0 {
				continue
			}
			result = append(result, HostPriority{Host: name, Score: standardHostScore(best)})
		}
	} else {
		inventory := standardCatalogCardList(effectiveCards)
		for _, name := range names {
			if h.requireLease {
				if matched, _ := matchingPodLease(leasesByNode[name], leaseIdentity, name); !matched {
					continue
				}
			}
			candidateIDs := make([]string, 0, len(effectiveCards[name]))
			for _, card := range effectiveCards[name] {
				if h.strictDeclaredReason(card) != "" {
					continue
				}
				if decision := gate.Check(pod, card); !decision.Admit {
					continue
				}
				if decision := h.checker.Check(pod, card); !decision.Admit {
					continue
				}
				candidateIDs = append(candidateIDs, card.ID)
			}
			if len(candidateIDs) == 0 {
				continue
			}
			ranked, err := h.scoringPolicy(state.Weights).Score(scheduling.Request{
				Pod:          pod,
				Inventory:    inventory,
				CandidateIDs: candidateIDs,
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			if len(ranked) == 0 {
				continue
			}
			result = append(result, HostPriority{Host: name, Score: standardHostScore(ranked[0].Score)})
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Score == result[j].Score {
			return result[i].Host < result[j].Host
		}
		return result[i].Score > result[j].Score
	})
	writeJSON(w, result)
}

func standardHostScore(best float64) int64 {
	score := int64(math.Round(best * float64(MaxExtenderPriority) / 100))
	if score < 0 {
		score = 0
	}
	if score > MaxExtenderPriority {
		score = MaxExtenderPriority
	}
	return score
}

func (h *Handler) standardPreempt(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStandardBodyBytes)
	var args ExtenderPreemptionArgs
	if err := decodeStandardExtenderBody(r.Body, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil && !errors.Is(err, errUnmanagedPod) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The extender has no pod-to-card inventory beyond an explicit annotation,
	// so unknown victim placement is passed through instead of dropping a node
	// that may still be feasible. A wrong drop blocks preemption entirely.
	result := make(map[string]*MetaVictims, len(args.NodeNameToMetaVictims)+len(args.NodeNameToVictims))
	if errors.Is(err, errUnmanagedPod) || (pod.Slices == 0 && pod.MemoryMiB == 0) {
		copyMetaVictims(result, args.NodeNameToMetaVictims)
		copyFullVictims(result, args.NodeNameToVictims)
		writeJSON(w, ExtenderPreemptionResult{NodeNameToMetaVictims: result})
		return
	}
	if h.strictPreemptUnsupported(pod) {
		h.recordPreemptionRejection("standard_preempt")
		writeJSON(w, ExtenderPreemptionResult{
			NodeNameToMetaVictims: map[string]*MetaVictims{},
			Reason:                ReasonLeasePreemptUnsupported,
		})
		return
	}
	cards, catalogErr := h.standardCatalog()
	state := h.store.Snapshot()
	nowMillis := h.nowMillis()
	gate, gateErr := h.gateForState(state, nowMillis)
	if gateErr != nil {
		http.Error(w, gateErr.Error(), http.StatusServiceUnavailable)
		return
	}
	var inventory map[string]inventoryEntry
	if h.inventoryPath != "" {
		loaded, loadErr := loadInventory(h.inventoryPath, nowMillis, state.MaxAgeMillis)
		if loadErr != nil {
			// Meta victims still pass through, but the failure is no longer
			// silent: an operator can see it and a corrupt inventory cannot be
			// mistaken for a complete one.
			h.registry.Add("inventory_load_errors_total", nil, 1)
			log.Printf("extender: pod inventory %s: %v", h.inventoryPath, loadErr)
		} else {
			inventory = loaded
		}
	}
	for name, meta := range args.NodeNameToMetaVictims {
		result[name] = meta
		if inventory == nil || catalogErr != nil || len(cards[name]) == 0 {
			continue
		}
		byCard, complete := metaVictimsByCard(meta, inventory)
		if !complete {
			continue
		}
		nodeCards := make(map[string]model.Card, len(cards[name]))
		for _, card := range cards[name] {
			nodeCards[card.ID] = card
		}
		known, feasible := h.evaluateVictimCards(byCard, pod, nodeCards, gate)
		if known && !feasible {
			delete(result, name)
		}
	}
	for name, victims := range args.NodeNameToVictims {
		if catalogErr != nil || len(cards[name]) == 0 {
			result[name] = metaFromFull(victims)
			continue
		}
		byCard, complete, err := victimsByCard(victims)
		if err != nil || !complete || len(byCard) == 0 {
			result[name] = metaFromFull(victims)
			continue
		}
		nodeCards := make(map[string]model.Card, len(cards[name]))
		for _, card := range cards[name] {
			nodeCards[card.ID] = card
		}
		known, feasible := h.evaluateVictimCards(byCard, pod, nodeCards, gate)
		if !known || feasible {
			result[name] = metaFromFull(victims)
		}
	}
	writeJSON(w, ExtenderPreemptionResult{NodeNameToMetaVictims: result})
}

// evaluateVictimCards reports whether every victim card is known and whether
// releasing all victims on any one card makes the node feasible. A partial or
// malformed view is not used to drop a node.
func (h *Handler) evaluateVictimCards(byCard map[string][]model.Pod, pod model.Pod, nodeCards map[string]model.Card, gate reconcile.Gate) (known, feasible bool) {
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return false, false
	}
	for cardID := range byCard {
		card, ok := nodeCards[cardID]
		if !ok {
			return false, false
		}
		if !validPreemptCard(card) {
			return false, false
		}
	}
	for cardID, victimPods := range byCard {
		card := nodeCards[cardID]
		for _, victim := range victimPods {
			// A victim cannot release more than the card holds, and a negative
			// resource is malformed. Treat an impossible victim as an
			// incomplete view and pass through.
			if victim.Slices < 0 || victim.MemoryMiB < 0 ||
				victim.MemoryMiB > card.MemoryMiB || victim.Slices > card.SliceCount {
				return false, false
			}
		}
		restored := restoreCard(card, victimPods)
		if decision := gate.Check(pod, restored); !decision.Admit {
			continue
		}
		if decision := h.checker.Check(pod, restored); !decision.Admit {
			continue
		}
		return true, true
	}
	return true, false
}

// validPreemptCard rejects malformed cards before restoreCard arithmetic could
// make an impossible release look feasible. It mirrors the snapshot memory and
// slice invariants needed to make restoreCard overflow-safe.
func validPreemptCard(card model.Card) bool {
	if card.MemoryMiB <= 0 || card.SliceCount <= 0 ||
		card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
		return false
	}
	if err := card.Validate(); err != nil {
		return false
	}
	if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB ||
		card.MeasuredFreeMiB < 0 || card.MeasuredFreeMiB > card.MemoryMiB ||
		card.MeasuredUsedMiB < 0 || card.MeasuredUsedMiB > card.MemoryMiB {
		return false
	}
	if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
		return false
	}
	if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
		return false
	}
	return true
}

// metaVictimsByCard resolves UIDs through the inventory. complete is false
// when any UID is missing, which keeps the node pass-through.
func metaVictimsByCard(meta *MetaVictims, inventory map[string]inventoryEntry) (map[string][]model.Pod, bool) {
	grouped := make(map[string][]model.Pod)
	if meta == nil || len(meta.Pods) == 0 {
		return grouped, false
	}
	seen := make(map[string]struct{}, len(meta.Pods))
	for _, pod := range meta.Pods {
		if pod == nil {
			return nil, false
		}
		uid := strings.TrimSpace(pod.UID)
		if uid == "" {
			return nil, false
		}
		if _, duplicate := seen[uid]; duplicate {
			continue
		}
		seen[uid] = struct{}{}
		entry, ok := inventory[uid]
		if !ok {
			return nil, false
		}
		grouped[entry.cardID] = append(grouped[entry.cardID], entry.pod)
	}
	return grouped, len(grouped) > 0
}

func copyMetaVictims(dst map[string]*MetaVictims, src map[string]*MetaVictims) {
	for name, victims := range src {
		dst[name] = victims
	}
}

func copyFullVictims(dst map[string]*MetaVictims, src map[string]*Victims) {
	for name, victims := range src {
		dst[name] = metaFromFull(victims)
	}
}

func metaFromFull(victims *Victims) *MetaVictims {
	if victims == nil {
		return &MetaVictims{}
	}
	pods := make([]*MetaPod, 0, len(victims.Pods))
	for _, pod := range victims.Pods {
		if pod == nil {
			continue
		}
		pods = append(pods, &MetaPod{UID: pod.Metadata.UID})
	}
	return &MetaVictims{Pods: pods, NumPDBViolations: victims.NumPDBViolations}
}

// victimsByCard groups victim pods by their explicit card annotation. The
// complete flag is false when any victim has no placement annotation; in that
// case the caller must pass the node through instead of dropping it based on a
// partial view.
func victimsByCard(victims *Victims) (map[string][]model.Pod, bool, error) {
	grouped := make(map[string][]model.Pod)
	if victims == nil {
		return grouped, true, nil
	}
	complete := true
	seen := make(map[string]struct{}, len(victims.Pods))
	for _, pod := range victims.Pods {
		if pod == nil {
			complete = false
			continue
		}
		key := strings.TrimSpace(pod.Metadata.UID)
		if key == "" {
			key = strings.TrimSpace(pod.Metadata.Namespace) + "/" + strings.TrimSpace(pod.Metadata.Name)
		}
		if key == "/" {
			complete = false
			continue
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		cardID := strings.TrimSpace(pod.Metadata.Annotations[AnnotationCard])
		if cardID == "" {
			complete = false
			continue
		}
		parsed, err := extenderPod(pod)
		if err != nil {
			if errors.Is(err, errUnmanagedPod) {
				return grouped, false, nil
			}
			return nil, false, err
		}
		grouped[cardID] = append(grouped[cardID], parsed)
	}
	return grouped, complete, nil
}

func restoreCard(card model.Card, victims []model.Pod) model.Card {
	for _, victim := range victims {
		if victim.Slices >= 0 {
			if victim.Slices >= card.UsedSlices {
				card.UsedSlices = 0
			} else {
				card.UsedSlices -= victim.Slices
			}
		}
		if victim.MemoryMiB > 0 {
			if victim.MemoryMiB >= card.MemoryMiB-card.MeasuredFreeMiB {
				card.MeasuredFreeMiB = card.MemoryMiB
			} else {
				card.MeasuredFreeMiB += victim.MemoryMiB
			}
			if victim.MemoryMiB >= card.MemoryMiB-card.DeclaredFreeMiB {
				card.DeclaredFreeMiB = card.MemoryMiB
			} else {
				card.DeclaredFreeMiB += victim.MemoryMiB
			}
			if victim.MemoryMiB >= card.MeasuredUsedMiB {
				card.MeasuredUsedMiB = 0
			} else {
				card.MeasuredUsedMiB -= victim.MemoryMiB
			}
		}
	}
	return card
}

// standardNodeSet returns the node names in request order and the raw node
// objects keyed by name. Duplicate names are ignored.
func standardNodeSet(args *ExtenderArgs) ([]string, map[string]json.RawMessage, error) {
	if args.NodeNames != nil {
		names := make([]string, 0, len(*args.NodeNames))
		seen := make(map[string]bool, len(*args.NodeNames))
		for _, name := range *args.NodeNames {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
		return names, nil, nil
	}
	if args.Nodes == nil {
		return nil, nil, fmt.Errorf("extender: request has neither NodeNames nor Nodes")
	}
	names := make([]string, 0, len(args.Nodes.Items))
	raw := make(map[string]json.RawMessage, len(args.Nodes.Items))
	for _, item := range args.Nodes.Items {
		var node struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(item, &node); err != nil {
			return nil, nil, fmt.Errorf("extender: decode node: %w", err)
		}
		name := strings.TrimSpace(node.Metadata.Name)
		if name == "" || raw[name] != nil {
			continue
		}
		names = append(names, name)
		raw[name] = item
	}
	return names, raw, nil
}

func (h *Handler) standardGate() reconcile.Gate {
	return h.standardGateAt(h.nowMillis())
}

func (h *Handler) standardGateAt(nowMillis int64) reconcile.Gate {
	state := h.store.Snapshot()
	return reconcile.Gate{
		MarginMiB:              state.MarginMiB,
		MaxAgeMillis:           state.MaxAgeMillis,
		DeclaredMaxAgeMillis:   h.gate.DeclaredMaxAgeMillis,
		NowMillis:              nowMillis,
		RequireSliceAccounting: h.gate.RequireSliceAccounting,
		Disabled:               !state.ReconcileEnabled,
	}
}

// cardStaleForGate reports the staleness the gate would see, including the
// configured measured and opt-in declared sample age. telemetry.ParseSnapshot
// is called with maxAge=0 because the gate owns the age policy; the dashboard
// gauge must use the same policy. When the gate is disabled,
// reconcile.Gate.Check bypasses the stale flag, future timestamps, and
// max-age, so this predicate reports not stale to keep readiness and metrics
// aligned with decisions. There is no measured slice telemetry; hidden slice
// occupancy is outside this predicate and the gate.
func cardStaleForGate(card model.Card, gate reconcile.Gate) bool {
	if gate.Disabled {
		return false
	}
	if card.Stale {
		return true
	}
	if gate.NowMillis > 0 && card.MeasuredAtMillis > gate.NowMillis {
		return true
	}
	if gate.MaxAgeMillis > 0 {
		if gate.NowMillis <= 0 || card.MeasuredAtMillis <= 0 ||
			card.MeasuredAtMillis < gate.NowMillis-gate.MaxAgeMillis {
			return true
		}
	}
	if gate.DeclaredMaxAgeMillis > 0 && card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		if gate.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > gate.NowMillis ||
			card.DeclaredSampledAtMillis < gate.NowMillis-gate.DeclaredMaxAgeMillis {
			return true
		}
	}
	return false
}

// catalogCache reuses a parsed node-to-card view until the content of a
// snapshot file changes. The key hashes the bytes of every snapshot file, so a
// same-size rewrite that preserves mtime still invalidates the cache while
// scheduling requests skip re-parsing unchanged files.
type catalogCache struct {
	mu        sync.Mutex
	key       string
	ownership *cardownership.Policy
	cards     map[string][]model.Card
}

type snapshotFile struct {
	path string
	data []byte
}

func (h *Handler) standardSnapshotPaths() ([]string, error) {
	switch {
	case h.snapshotPath != "" && h.snapshotDir != "":
		return nil, fmt.Errorf("extender: set only one of -telemetry-snapshot and -telemetry-dir")
	case h.snapshotPath != "":
		return []string{h.snapshotPath}, nil
	case h.snapshotDir != "":
		matches, err := filepath.Glob(filepath.Join(h.snapshotDir, "*.json"))
		if err != nil {
			return nil, fmt.Errorf("extender: telemetry directory: %w", err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("extender: telemetry directory %q has no *.json snapshots", h.snapshotDir)
		}
		sort.Strings(matches)
		return matches, nil
	default:
		return nil, fmt.Errorf("extender: no telemetry snapshot configured; set -telemetry-snapshot or -telemetry-dir")
	}
}

func (h *Handler) readStandardSnapshots() ([]snapshotFile, error) {
	paths, err := h.standardSnapshotPaths()
	if err != nil {
		return nil, err
	}
	files := make([]snapshotFile, 0, len(paths))
	for _, path := range paths {
		data, err := readSnapshotFile(path)
		if err != nil {
			return nil, err
		}
		files = append(files, snapshotFile{path: path, data: data})
	}
	return files, nil
}

// readSnapshotFile retries a transient sharing violation while a collector
// replaces a snapshot atomically on Windows.
func readSnapshotFile(path string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		data, err := os.ReadFile(path)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if os.IsNotExist(err) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	return nil, lastErr
}

func standardSnapshotKey(files []snapshotFile) string {
	var builder strings.Builder
	for _, file := range files {
		sum := sha256.Sum256(file.data)
		fmt.Fprintf(&builder, "%s|%d|%x;", file.path, len(file.data), sum)
	}
	return builder.String()
}

func parseStandardCards(files []snapshotFile, nowMillis int64) ([]model.Card, error) {
	seen := make(map[string]string)
	cards := make([]model.Card, 0, len(files))
	for _, file := range files {
		loaded, _, err := telemetry.ParseSnapshot(file.data, nowMillis, 0)
		if err != nil {
			return nil, err
		}
		for _, card := range loaded {
			if strings.TrimSpace(card.Node) == "" {
				return nil, fmt.Errorf("extender: card %q has no node; the standard protocol keys capacity by node", card.ID)
			}
			if previous, duplicate := seen[card.ID]; duplicate {
				return nil, fmt.Errorf("extender: card %q appears in both %s and %s", card.ID, previous, file.path)
			}
			seen[card.ID] = file.path
			cards = append(cards, card)
		}
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil, fmt.Errorf("extender: %w", err)
	}
	return cards, nil
}

func groupStandardCatalog(cards []model.Card) map[string][]model.Card {
	byNode := make(map[string][]model.Card)
	for _, card := range cards {
		byNode[card.Node] = append(byNode[card.Node], card)
	}
	for node := range byNode {
		sort.Slice(byNode[node], func(i, j int) bool { return byNode[node][i].ID < byNode[node][j].ID })
	}
	return byNode
}

// standardCatalogCardList flattens a catalog in node-name order for
// deterministic placement analysis. Cards within a node are already sorted.
func standardCatalogCardList(catalog map[string][]model.Card) []model.Card {
	nodes := make([]string, 0, len(catalog))
	cards := 0
	for node, nodeCards := range catalog {
		nodes = append(nodes, node)
		cards += len(nodeCards)
	}
	sort.Strings(nodes)
	out := make([]model.Card, 0, cards)
	for _, node := range nodes {
		out = append(out, catalog[node]...)
	}
	return out
}

func (h *Handler) standardCatalog() (map[string][]model.Card, error) {
	h.catalog.mu.Lock()
	defer h.catalog.mu.Unlock()
	files, err := h.readStandardSnapshots()
	if err != nil {
		return nil, err
	}
	key := standardSnapshotKey(files)
	if h.catalog.cards != nil && h.catalog.key == key && h.catalog.ownership == h.Ownership {
		return h.catalog.cards, nil
	}
	cards, err := parseStandardCards(files, 0)
	if err != nil {
		return nil, err
	}
	if h.Ownership != nil {
		// A telemetry snapshot legitimately contains both DRA- and lease-owned
		// cards. Standard decision paths consider only cards assigned to the
		// lease path with matching identity; nodes left with no cards are
		// reported as no_cards by the callers.
		cards = h.Ownership.Filter(cards, cardownership.CardOwnerLease)
	}
	catalog := groupStandardCatalog(cards)
	h.catalog.key = key
	h.catalog.ownership = h.Ownership
	h.catalog.cards = catalog
	return catalog, nil
}

// errUnmanagedPod marks a pod whose devices are handled outside the lease/card
// extender path (for example DRA resource claims). Callers pass such pods
// through without admitting, scoring, reserving, or preempting them.
var errUnmanagedPod = errors.New("extender: unmanaged pod")

func extenderPod(pod *ExtenderPod) (model.Pod, error) {
	if pod == nil {
		return model.Pod{}, fmt.Errorf("extender: request has no pod")
	}
	id := strings.TrimSpace(pod.Metadata.Name)
	if namespace := strings.TrimSpace(pod.Metadata.Namespace); namespace != "" && id != "" {
		id = namespace + "/" + id
	}
	if id == "" {
		id = strings.TrimSpace(pod.Metadata.UID)
	}
	if id == "" {
		return model.Pod{}, fmt.Errorf("extender: pod has neither name nor uid")
	}
	// A DRA pod can request a GPU through a ResourceClaim instead of
	// nvidia.com/gpu. The standard extender cannot resolve a claim to a card,
	// so it must reject the request rather than treat the pod as CPU-only and
	// admit it on every node. An enrolled multi-card DRA Pod keeps its original
	// gpu-reconcile request annotations and is handled by the measured gate,
	// feasibility, and strict-lease path instead of passing through.
	managedMultiCardDRA := isManagedMultiCardDRA(pod)
	if !managedMultiCardDRA {
		if len(pod.Spec.ResourceClaims) > 0 {
			return model.Pod{}, fmt.Errorf("%w: pod %q uses spec.resourceClaims; the standard extender does not resolve DRA claims", errUnmanagedPod, id)
		}
		for _, containers := range [][]ExtenderContainer{pod.Spec.Containers, pod.Spec.InitContainers} {
			for _, container := range containers {
				if len(container.Resources.Claims) > 0 {
					return model.Pod{}, fmt.Errorf("%w: pod %q uses resources.claims; the standard extender does not resolve DRA claims", errUnmanagedPod, id)
				}
			}
		}
	}
	annotations := pod.Metadata.Annotations
	slices, err := podRequest(id, pod.Spec.Containers, pod.Spec.InitContainers, pod.Spec.Overhead, resourceGPU)
	if err != nil {
		return model.Pod{}, err
	}
	memory, err := podRequest(id, pod.Spec.Containers, pod.Spec.InitContainers, pod.Spec.Overhead, resourceGPUMemoryMiB)
	if err != nil {
		return model.Pod{}, err
	}
	if raw := strings.TrimSpace(annotations[AnnotationSlices]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("extender: pod %q has an invalid %s annotation", id, AnnotationSlices)
		}
		if value < slices {
			return model.Pod{}, fmt.Errorf("extender: pod %q %s annotation %d is below the requested %d", id, AnnotationSlices, value, slices)
		}
		slices = value
	}
	if raw := strings.TrimSpace(annotations[AnnotationMemoryMiB]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("extender: pod %q has an invalid %s annotation", id, AnnotationMemoryMiB)
		}
		if value < memory {
			return model.Pod{}, fmt.Errorf("extender: pod %q %s annotation %d is below the requested %d", id, AnnotationMemoryMiB, value, memory)
		}
		memory = value
	}
	if slices > maxRequestedSlices {
		return model.Pod{}, fmt.Errorf("extender: pod %q requests more than %d slices", id, maxRequestedSlices)
	}
	if managedMultiCardDRA && slices == 0 && memory == 0 {
		return model.Pod{}, fmt.Errorf("extender: managed multi-card DRA pod %q has no GPU slices or memory request", id)
	}
	slices32 := int(slices)
	sensitive := false
	if raw := strings.TrimSpace(annotations[AnnotationSensitive]); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return model.Pod{}, fmt.Errorf("extender: pod %q has an invalid %s annotation", id, AnnotationSensitive)
		}
		sensitive = value
	}
	priority := 0
	if pod.Spec.Priority != nil {
		priority = int(*pod.Spec.Priority)
	}
	return model.Pod{
		ID:        id,
		PodUID:    strings.TrimSpace(pod.Metadata.UID),
		Slices:    slices32,
		MemoryMiB: memory,
		Priority:  priority,
		Tenant:    strings.TrimSpace(annotations[AnnotationTenant]),
		Sensitive: sensitive,
	}, nil
}

func podRequest(podID string, app, init []ExtenderContainer, overhead map[string]json.RawMessage, resource string) (int64, error) {
	const maxInt64Value = int64(^uint64(0) >> 1)
	sum := int64(0)
	for _, container := range app {
		raw, ok := container.Resources.Requests[resource]
		if !ok {
			continue
		}
		value, err := integerResource(raw)
		if err != nil {
			return 0, fmt.Errorf("extender: pod %q %s: %w", podID, resource, err)
		}
		if value > maxInt64Value-sum {
			return 0, fmt.Errorf("extender: pod %q %s overflows", podID, resource)
		}
		sum += value
	}
	// Restartable init containers (sidecars) run alongside the application
	// containers, so they add to the base request. A regular init container's
	// startup peak includes the application containers, every sidecar that
	// remains running, and the sidecars declared before it.
	maxInit := int64(0)
	sidecarsBefore := int64(0)
	for _, container := range init {
		raw, ok := container.Resources.Requests[resource]
		if !ok {
			continue
		}
		value, err := integerResource(raw)
		if err != nil {
			return 0, fmt.Errorf("extender: pod %q %s: %w", podID, resource, err)
		}
		if container.RestartPolicy == "Always" {
			if value > maxInt64Value-sum {
				return 0, fmt.Errorf("extender: pod %q %s overflows", podID, resource)
			}
			sum += value
			if value > maxInt64Value-sidecarsBefore {
				return 0, fmt.Errorf("extender: pod %q %s overflows", podID, resource)
			}
			sidecarsBefore += value
			continue
		}
		if value > maxInt64Value-sidecarsBefore {
			return 0, fmt.Errorf("extender: pod %q %s overflows", podID, resource)
		}
		if peak := value + sidecarsBefore; peak > maxInit {
			maxInit = peak
		}
	}
	if maxInit > sum {
		sum = maxInit
	}
	if raw, ok := overhead[resource]; ok {
		value, err := integerResource(raw)
		if err != nil {
			return 0, fmt.Errorf("extender: pod %q overhead %s: %w", podID, resource, err)
		}
		if value > maxInt64Value-sum {
			return 0, fmt.Errorf("extender: pod %q %s overflows", podID, resource)
		}
		sum += value
	}
	return sum, nil
}

func integerResource(raw json.RawMessage) (int64, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return 0, nil
	}
	if text[0] == '"' {
		var quoted string
		if err := json.Unmarshal(raw, &quoted); err != nil {
			return 0, err
		}
		text = strings.TrimSpace(quoted)
	}
	if text == "" {
		return 0, nil
	}
	return parseIntegerQuantity(text)
}

// ParseIntegerQuantity parses the common Kubernetes resource quantity forms and
// requires an exact non-negative int64. It is shared by the standard extender
// and the kube-scheduler adapter so both reject fractional, negative, and
// overflow values identically.
func ParseIntegerQuantity(text string) (int64, error) {
	return parseIntegerQuantity(text)
}

// parseIntegerQuantity parses the common Kubernetes resource quantity forms
// and requires an exact non-negative integer. The standard extender stays
// dependency-free, so this mirrors the integer subset of resource.Quantity
// used by the kube-scheduler adapter: decimal and binary suffixes, milli
// units, and decimal exponents are accepted only when the result is an exact
// integer.
func parseIntegerQuantity(text string) (int64, error) {
	if text == "" {
		return 0, fmt.Errorf("empty quantity")
	}
	if allDigits(text) {
		value, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return 0, err
		}
		return value, nil
	}
	sign := int64(1)
	body := text
	if body[0] == '+' || body[0] == '-' {
		if body[0] == '-' {
			sign = -1
		}
		body = body[1:]
	}
	if body == "" {
		return 0, fmt.Errorf("value %q is not a valid quantity", text)
	}
	mantissaEnd := 0
	dotSeen := false
	for mantissaEnd < len(body) {
		c := body[mantissaEnd]
		if c >= '0' && c <= '9' {
			mantissaEnd++
			continue
		}
		if c == '.' && !dotSeen {
			dotSeen = true
			mantissaEnd++
			continue
		}
		break
	}
	if mantissaEnd == 0 || body[:mantissaEnd] == "." {
		return 0, fmt.Errorf("value %q is not a valid quantity", text)
	}
	mantissa := body[:mantissaEnd]
	suffix := body[mantissaEnd:]
	exponent := 0
	if len(suffix) >= 2 && (suffix[0] == 'e' || suffix[0] == 'E') {
		next := suffix[1]
		if next == '+' || next == '-' || (next >= '0' && next <= '9') {
			expText := suffix[1:]
			if expText[0] == '+' {
				expText = expText[1:]
			}
			value, err := strconv.Atoi(expText)
			if err != nil || value < -1000 || value > 1000 {
				return 0, fmt.Errorf("value %q has an invalid exponent", text)
			}
			exponent = value
			suffix = ""
		}
	}
	rat, ok := quantityRatio(mantissa, suffix, exponent)
	if !ok {
		return 0, fmt.Errorf("value %q is not a valid quantity", text)
	}
	rat.Mul(rat, big.NewRat(sign, 1))
	if !rat.IsInt() {
		return 0, fmt.Errorf("value %q is not an integer", text)
	}
	if rat.Sign() < 0 {
		return 0, fmt.Errorf("value %q is negative", text)
	}
	if !rat.Num().IsInt64() {
		return 0, fmt.Errorf("value %q overflows int64", text)
	}
	return rat.Num().Int64(), nil
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func quantityRatio(mantissa, suffix string, exponent int) (*big.Rat, bool) {
	parts := strings.SplitN(mantissa, ".", 2)
	digits := parts[0]
	fractionDigits := 0
	if len(parts) == 2 {
		digits += parts[1]
		fractionDigits = len(parts[1])
	}
	if digits == "" {
		return nil, false
	}
	numerator := new(big.Int)
	if _, ok := numerator.SetString(digits, 10); !ok {
		return nil, false
	}
	rat := new(big.Rat).SetInt(numerator)
	scale := exponent - fractionDigits
	if scale > 1000 || scale < -1000 {
		return nil, false
	}
	if scale > 0 {
		rat.Mul(rat, new(big.Rat).SetInt(pow10(scale)))
	} else if scale < 0 {
		rat.Quo(rat, new(big.Rat).SetInt(pow10(-scale)))
	}
	var multiplier *big.Rat
	switch suffix {
	case "":
		multiplier = big.NewRat(1, 1)
	case "n":
		multiplier = big.NewRat(1, 1_000_000_000)
	case "u":
		multiplier = big.NewRat(1, 1_000_000)
	case "m":
		multiplier = big.NewRat(1, 1_000)
	case "k":
		multiplier = big.NewRat(1_000, 1)
	case "M":
		multiplier = big.NewRat(1_000_000, 1)
	case "G":
		multiplier = big.NewRat(1_000_000_000, 1)
	case "T":
		multiplier = big.NewRat(1_000_000_000_000, 1)
	case "P":
		multiplier = big.NewRat(1_000_000_000_000_000, 1)
	case "E":
		multiplier = big.NewRat(1_000_000_000_000_000_000, 1)
	case "Ki":
		multiplier = big.NewRat(1<<10, 1)
	case "Mi":
		multiplier = big.NewRat(1<<20, 1)
	case "Gi":
		multiplier = big.NewRat(1<<30, 1)
	case "Ti":
		multiplier = big.NewRat(1<<40, 1)
	case "Pi":
		multiplier = big.NewRat(1<<50, 1)
	case "Ei":
		multiplier = new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), 60))
	default:
		return nil, false
	}
	rat.Mul(rat, multiplier)
	return rat, true
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}
