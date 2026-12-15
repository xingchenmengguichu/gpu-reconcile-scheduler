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
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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
	AnnotationSlices     = "gpu-reconcile/slices"
	AnnotationMemoryMiB  = "gpu-reconcile/memory-mib"
	AnnotationSensitive  = "gpu-reconcile/sensitive"
	AnnotationCard       = "gpu-reconcile/card"
	AnnotationTenant     = "gpu-reconcile/tenant"
	resourceGPU          = "nvidia.com/gpu"
	resourceGPUMemoryMiB = "nvidia.com/gpumem"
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

// ExtenderPreemptionResult matches the upstream preemption response.
type ExtenderPreemptionResult struct {
	NodeNameToMetaVictims map[string]*MetaVictims `json:"NodeNameToMetaVictims"`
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
	Resources struct {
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
		Priority       *int32              `json:"priority"`
		Containers     []ExtenderContainer `json:"containers"`
		InitContainers []ExtenderContainer `json:"initContainers"`
		ResourceClaims []json.RawMessage   `json:"resourceClaims"`
	} `json:"spec"`
}

// ExtenderNodeList is a node list with opaque node objects. Filtering only
// reads metadata.name and re-emits the original object.
type ExtenderNodeList struct {
	Items []json.RawMessage `json:"items"`
}

// ready reports whether the configured telemetry source can be read. The card
// API works without a snapshot, so an unconfigured standard path stays ready
// unless -require-telemetry makes the missing source a readiness failure.
func (h *Handler) ready(w http.ResponseWriter, _ *http.Request) {
	if h.snapshotPath == "" && h.snapshotDir == "" {
		if h.requireTelemetry {
			http.Error(w, "no telemetry source configured", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, err := h.standardCards(); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) standardFilter(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStandardBodyBytes)
	var args ExtenderArgs
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	names, raw, err := standardNodeSet(&args)
	if err != nil {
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
	gate := h.standardGate()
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
	for _, name := range names {
		nodeCards := cards[name]
		if len(nodeCards) == 0 {
			failed[name] = "no_cards"
			continue
		}
		reason := ""
		ok := false
		for _, card := range nodeCards {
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
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	names, _, err := standardNodeSet(&args)
	if err != nil {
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
	gate := h.standardGate()
	state := h.store.Snapshot()
	scorer := scoring.Scorer{Weights: state.Weights}
	for _, name := range names {
		best := -1.0
		for _, card := range cards[name] {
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
		score := int64(math.Round(best * float64(MaxExtenderPriority) / 100))
		if score < 0 {
			score = 0
		}
		if score > MaxExtenderPriority {
			score = MaxExtenderPriority
		}
		result = append(result, HostPriority{Host: name, Score: score})
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Score == result[j].Score {
			return result[i].Host < result[j].Host
		}
		return result[i].Score > result[j].Score
	})
	writeJSON(w, result)
}

func (h *Handler) standardPreempt(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStandardBodyBytes)
	var args ExtenderPreemptionArgs
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod, err := extenderPod(args.Pod)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The extender has no pod-to-card inventory beyond an explicit annotation,
	// so unknown victim placement is passed through instead of dropping a node
	// that may still be feasible. A wrong drop blocks preemption entirely.
	result := make(map[string]*MetaVictims, len(args.NodeNameToMetaVictims)+len(args.NodeNameToVictims))
	if pod.Slices == 0 && pod.MemoryMiB == 0 {
		copyMetaVictims(result, args.NodeNameToMetaVictims)
		copyFullVictims(result, args.NodeNameToVictims)
		writeJSON(w, ExtenderPreemptionResult{NodeNameToMetaVictims: result})
		return
	}
	cards, catalogErr := h.standardCatalog()
	gate := h.standardGate()
	var inventory map[string]inventoryEntry
	if h.inventoryPath != "" {
		state := h.store.Snapshot()
		loaded, loadErr := loadInventory(h.inventoryPath, time.Now().UnixMilli(), state.MaxAgeMillis)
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
// releasing all victims on any one card makes the node feasible. A partial
// view is not used to drop a node.
func (h *Handler) evaluateVictimCards(byCard map[string][]model.Pod, pod model.Pod, nodeCards map[string]model.Card, gate reconcile.Gate) (known, feasible bool) {
	for cardID := range byCard {
		if _, ok := nodeCards[cardID]; !ok {
			return false, false
		}
	}
	for cardID, victimPods := range byCard {
		card := nodeCards[cardID]
		for _, victim := range victimPods {
			// A victim cannot release more than the card holds. Treat an
			// impossible resource as an incomplete view and pass through.
			if victim.MemoryMiB > card.MemoryMiB || victim.Slices > card.SliceCount {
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
			return nil, false, err
		}
		grouped[cardID] = append(grouped[cardID], parsed)
	}
	return grouped, complete, nil
}

func restoreCard(card model.Card, victims []model.Pod) model.Card {
	for _, victim := range victims {
		card.UsedSlices -= victim.Slices
		if card.UsedSlices < 0 {
			card.UsedSlices = 0
		}
		card.MeasuredFreeMiB += victim.MemoryMiB
		if card.MeasuredFreeMiB > card.MemoryMiB {
			card.MeasuredFreeMiB = card.MemoryMiB
		}
		card.DeclaredFreeMiB += victim.MemoryMiB
		if card.DeclaredFreeMiB > card.MemoryMiB {
			card.DeclaredFreeMiB = card.MemoryMiB
		}
		card.MeasuredUsedMiB -= victim.MemoryMiB
		if card.MeasuredUsedMiB < 0 {
			card.MeasuredUsedMiB = 0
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
	state := h.store.Snapshot()
	return reconcile.Gate{
		MarginMiB:    state.MarginMiB,
		MaxAgeMillis: state.MaxAgeMillis,
		NowMillis:    time.Now().UnixMilli(),
		Disabled:     !state.ReconcileEnabled,
	}
}

// cardStaleForGate reports the staleness the gate would see, including the
// configured sample age. telemetry.Load is called with maxAge=0 because the
// gate owns the age policy; the dashboard gauge must use the same policy.
func cardStaleForGate(card model.Card, gate reconcile.Gate) bool {
	if card.Stale {
		return true
	}
	if gate.NowMillis > 0 && card.MeasuredAtMillis > gate.NowMillis {
		return true
	}
	if gate.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || gate.NowMillis-card.MeasuredAtMillis > gate.MaxAgeMillis {
			return true
		}
	}
	return false
}

// catalogCache reuses a parsed node-to-card view until a snapshot file's mtime
// or size changes. A scheduling request therefore does not re-parse every file
// on every call, while an atomic rename by the collector invalidates it.
type catalogCache struct {
	mu    sync.Mutex
	key   string
	cards map[string][]model.Card
}

func (h *Handler) standardCatalog() (map[string][]model.Card, error) {
	h.catalog.mu.Lock()
	defer h.catalog.mu.Unlock()
	key, err := h.catalogKey()
	if err != nil {
		return nil, err
	}
	if h.catalog.cards != nil && h.catalog.key == key {
		return h.catalog.cards, nil
	}
	cards, err := h.loadStandardCatalog()
	if err != nil {
		return nil, err
	}
	h.catalog.key = key
	h.catalog.cards = cards
	return cards, nil
}

func (h *Handler) catalogKey() (string, error) {
	var paths []string
	switch {
	case h.snapshotPath != "" && h.snapshotDir != "":
		return "", fmt.Errorf("extender: set only one of -telemetry-snapshot and -telemetry-dir")
	case h.snapshotPath != "":
		paths = []string{h.snapshotPath}
	case h.snapshotDir != "":
		matches, err := filepath.Glob(filepath.Join(h.snapshotDir, "*.json"))
		if err != nil {
			return "", fmt.Errorf("extender: telemetry directory: %w", err)
		}
		if len(matches) == 0 {
			return "", fmt.Errorf("extender: telemetry directory %q has no *.json snapshots", h.snapshotDir)
		}
		sort.Strings(matches)
		paths = matches
	default:
		return "", fmt.Errorf("extender: no telemetry snapshot configured; set -telemetry-snapshot or -telemetry-dir")
	}
	var builder strings.Builder
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&builder, "%s|%d|%d;", path, info.ModTime().UnixNano(), info.Size())
	}
	return builder.String(), nil
}

func (h *Handler) loadStandardCatalog() (map[string][]model.Card, error) {
	cards, err := h.standardCards()
	if err != nil {
		return nil, err
	}
	byNode := make(map[string][]model.Card)
	for _, card := range cards {
		if strings.TrimSpace(card.Node) == "" {
			return nil, fmt.Errorf("extender: card %q has no node; the standard protocol keys capacity by node", card.ID)
		}
		byNode[card.Node] = append(byNode[card.Node], card)
	}
	for node := range byNode {
		sort.Slice(byNode[node], func(i, j int) bool { return byNode[node][i].ID < byNode[node][j].ID })
	}
	return byNode, nil
}

// standardCards loads one snapshot file or merges every *.json file in the
// snapshot directory. A card ID must be unique across the merged set, so a
// collector that is restarted does not silently double a node's capacity. The
// files are read in name order for a deterministic directory listing.
func (h *Handler) standardCards() ([]model.Card, error) {
	var paths []string
	switch {
	case h.snapshotPath != "" && h.snapshotDir != "":
		return nil, fmt.Errorf("extender: set only one of -telemetry-snapshot and -telemetry-dir")
	case h.snapshotPath != "":
		paths = []string{h.snapshotPath}
	case h.snapshotDir != "":
		matches, err := filepath.Glob(filepath.Join(h.snapshotDir, "*.json"))
		if err != nil {
			return nil, fmt.Errorf("extender: telemetry directory: %w", err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("extender: telemetry directory %q has no *.json snapshots", h.snapshotDir)
		}
		sort.Strings(matches)
		paths = matches
	default:
		return nil, fmt.Errorf("extender: no telemetry snapshot configured; set -telemetry-snapshot or -telemetry-dir")
	}
	nowMillis := time.Now().UnixMilli()
	seen := make(map[string]string)
	cards := make([]model.Card, 0, len(paths))
	for _, path := range paths {
		loaded, _, err := telemetry.Load(path, nowMillis, 0)
		if err != nil {
			return nil, err
		}
		for _, card := range loaded {
			if strings.TrimSpace(card.Node) == "" {
				return nil, fmt.Errorf("extender: card %q has no node; the standard protocol keys capacity by node", card.ID)
			}
			if previous, duplicate := seen[card.ID]; duplicate {
				return nil, fmt.Errorf("extender: card %q appears in both %s and %s", card.ID, previous, path)
			}
			seen[card.ID] = path
			cards = append(cards, card)
		}
	}
	return cards, nil
}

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
	// admit it on every node.
	if len(pod.Spec.ResourceClaims) > 0 {
		return model.Pod{}, fmt.Errorf("extender: pod %q uses spec.resourceClaims; the standard extender does not resolve DRA claims", id)
	}
	for _, containers := range [][]ExtenderContainer{pod.Spec.Containers, pod.Spec.InitContainers} {
		for _, container := range containers {
			if len(container.Resources.Claims) > 0 {
				return model.Pod{}, fmt.Errorf("extender: pod %q uses resources.claims; the standard extender does not resolve DRA claims", id)
			}
		}
	}
	annotations := pod.Metadata.Annotations
	slices, err := podRequest(id, pod.Spec.Containers, pod.Spec.InitContainers, resourceGPU)
	if err != nil {
		return model.Pod{}, err
	}
	memory, err := podRequest(id, pod.Spec.Containers, pod.Spec.InitContainers, resourceGPUMemoryMiB)
	if err != nil {
		return model.Pod{}, err
	}
	if raw := strings.TrimSpace(annotations[AnnotationSlices]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("extender: pod %q has an invalid %s annotation", id, AnnotationSlices)
		}
		slices = value
	}
	if raw := strings.TrimSpace(annotations[AnnotationMemoryMiB]); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return model.Pod{}, fmt.Errorf("extender: pod %q has an invalid %s annotation", id, AnnotationMemoryMiB)
		}
		memory = value
	}
	if slices > maxRequestedSlices {
		return model.Pod{}, fmt.Errorf("extender: pod %q requests more than %d slices", id, maxRequestedSlices)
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
		Slices:    slices32,
		MemoryMiB: memory,
		Priority:  priority,
		Tenant:    strings.TrimSpace(annotations[AnnotationTenant]),
		Sensitive: sensitive,
	}, nil
}

func podRequest(podID string, app, init []ExtenderContainer, resource string) (int64, error) {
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
	// Kubernetes schedules a pod using the larger of the sum of app containers
	// and the largest init container for each resource.
	maxInit := int64(0)
	for _, container := range init {
		raw, ok := container.Resources.Requests[resource]
		if !ok {
			continue
		}
		value, err := integerResource(raw)
		if err != nil {
			return 0, fmt.Errorf("extender: pod %q %s: %w", podID, resource, err)
		}
		if value > maxInit {
			maxInit = value
		}
	}
	if maxInit > sum {
		return maxInit, nil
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
	if strings.HasSuffix(text, "m") || strings.ContainsAny(text, ".eE") {
		return 0, fmt.Errorf("value %q is not an integer", text)
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, fmt.Errorf("value %q is negative", text)
	}
	return value, nil
}
