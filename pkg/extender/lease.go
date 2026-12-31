package extender

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// LiveLeaseReader reads pending and active leases from the admission authority.
// pkg/admission/client.Client satisfies it through GET /live-leases.
type LiveLeaseReader interface {
	LiveLeases(ctx context.Context, node string) ([]model.Lease, error)
}

// Stable reasons reported by the lease-aware standard extender.
const (
	// ReasonLeaseMissing rejects a GPU Pod on a node when strict lease mode is
	// enabled and no live lease matches the Pod UID on that node.
	ReasonLeaseMissing = "lease_missing"
	// ReasonLeaseUnavailable rejects a GPU Pod on every node when the lease feed
	// is unreachable, times out, or returns an invalid response.
	ReasonLeaseUnavailable = "lease_unavailable"
	// ReasonDeclaredUnavailable rejects a card in strict lease mode when the
	// snapshot carries no explicit declared-free observation or declared sample
	// timestamp.
	ReasonDeclaredUnavailable = "declared_unavailable"
	// ReasonLeasePreemptUnsupported rejects GPU preemption in strict lease mode
	// because the extender cannot plan against a live lease overlay and raw card
	// capacity together.
	ReasonLeasePreemptUnsupported = "lease_preempt_unsupported"
	// ReasonLeaseIdentityMismatch rejects a managed multi-card DRA Pod in strict
	// lease mode when its lease-card-id or lease-node hint is present but
	// malformed or does not match a live lease bound to the Pod UID.
	ReasonLeaseIdentityMismatch = "lease_identity_mismatch"
)

// defaultLeaseAdmissionTimeout bounds one live-lease read so a stalled
// admission service fails the scheduling decision instead of hanging it.
const defaultLeaseAdmissionTimeout = 5 * time.Second

func validateLeaseOptions(opts Options) error {
	if opts.RequireLease {
		if strings.TrimSpace(opts.LeaseAdmissionURL) == "" {
			return fmt.Errorf("extender: RequireLease requires a lease admission URL")
		}
		if strings.TrimSpace(opts.LeaseAdmissionToken) == "" {
			return fmt.Errorf("extender: RequireLease requires a lease admission token")
		}
		if opts.DeclaredMaxAgeMillis <= 0 {
			return fmt.Errorf("extender: RequireLease requires DeclaredMaxAgeMillis > 0")
		}
	}
	return nil
}

// ConfigureLease attaches the read-only admission lease reader used by the
// standard filter and prioritize paths. When requireLease is true, a GPU Pod is
// rejected with ReasonLeaseMissing unless a live lease matches its Pod UID on
// the target node. A nil reader leaves the default gate-only behavior.
func (h *Handler) ConfigureLease(reader LiveLeaseReader, requireLease bool) error {
	if requireLease && reader == nil {
		return fmt.Errorf("extender: RequireLease requires a live lease reader")
	}
	h.leaseReader = reader
	h.requireLease = requireLease
	return nil
}

func (h *Handler) leaseAware() bool {
	return h.leaseReader != nil || h.requireLease
}

// liveLeaseSnapshot reads the live lease feed when lease awareness is
// configured. Unreachable, invalid, or partial feeds return an error so GPU
// Pods fail closed; callers skip this path for CPU-only and unmanaged Pods.
func (h *Handler) liveLeaseSnapshot(ctx context.Context) ([]model.Lease, error) {
	if !h.leaseAware() {
		return nil, nil
	}
	if h.leaseReader == nil {
		return nil, fmt.Errorf("extender: lease reader is not configured")
	}
	leases, err := h.leaseReader.LiveLeases(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("extender: live lease feed: %w", err)
	}
	if err := validateLiveLeases(leases); err != nil {
		return nil, err
	}
	return leases, nil
}

// validateLiveLeases enforces the live-lease response invariants needed for a
// safe capacity overlay and Pod matching. It mirrors the admission client's
// validation so any reader implementation fails closed on malformed data.
func validateLiveLeases(leases []model.Lease) error {
	seen := make(map[string]struct{}, len(leases))
	for _, live := range leases {
		if live.ID == "" || live.Placement.Node == "" || live.Placement.CardID == "" {
			return fmt.Errorf("extender: live lease is missing id, node, or card")
		}
		if _, duplicate := seen[live.ID]; duplicate {
			return fmt.Errorf("extender: duplicate live lease %q", live.ID)
		}
		seen[live.ID] = struct{}{}
		if live.State != model.LeasePending && live.State != model.LeaseActive {
			return fmt.Errorf("extender: live lease %q has non-live state %q", live.ID, live.State)
		}
		if live.Slices < 0 || live.MemoryMiB < 0 || live.StartMillis < 0 || live.ActivationMillis < 0 {
			return fmt.Errorf("extender: live lease %q has a negative value", live.ID)
		}
		if live.ActivationMillis > 0 && live.ActivationMillis < live.StartMillis {
			return fmt.Errorf("extender: live lease %q activates before it starts", live.ID)
		}
	}
	return nil
}

func groupLiveLeasesByNode(leases []model.Lease) map[string][]model.Lease {
	grouped := make(map[string][]model.Lease)
	for _, live := range leases {
		grouped[live.Placement.Node] = append(grouped[live.Placement.Node], live)
	}
	return grouped
}

// hasMatchingLiveLease reports whether the node has a live lease bound to the
// scheduled Pod. A lease-gate controller reserves and binds the Pod's lease
// before scheduling, so matching by Pod UID is the strict-mode presence check.
func hasMatchingLiveLease(leases []model.Lease, podUID string) bool {
	if podUID == "" {
		return false
	}
	for _, live := range leases {
		if live.PodUID != podUID {
			continue
		}
		if live.State == model.LeasePending || live.State == model.LeaseActive {
			return true
		}
	}
	return false
}

// podLeaseIdentity carries the Pod UID and optional lease hints used by strict
// lease mode. Hints are honored only for Pods enrolled by the multi-card DRA
// webhook; single-card Pods keep the original Pod-UID-only matching.
type podLeaseIdentity struct {
	podUID              string
	managedMultiCardDRA bool
	leaseCardID         string
	leaseCardIDSet      bool
	leaseNode           string
	leaseNodeSet        bool
}

func isManagedMultiCardDRA(pod *ExtenderPod) bool {
	if pod == nil || pod.Metadata.Annotations == nil {
		return false
	}
	return strings.TrimSpace(pod.Metadata.Annotations[AnnotationMode]) == ModeMultiCardDRA
}

func podLeaseIdentityFrom(pod *ExtenderPod) podLeaseIdentity {
	if pod == nil {
		return podLeaseIdentity{}
	}
	identity := podLeaseIdentity{podUID: strings.TrimSpace(pod.Metadata.UID)}
	if !isManagedMultiCardDRA(pod) {
		return identity
	}
	identity.managedMultiCardDRA = true
	if raw, ok := pod.Metadata.Annotations[AnnotationLeaseCardID]; ok {
		identity.leaseCardIDSet = true
		identity.leaseCardID = strings.TrimSpace(raw)
	}
	if raw, ok := pod.Metadata.Annotations[AnnotationLeaseNode]; ok {
		identity.leaseNodeSet = true
		identity.leaseNode = strings.TrimSpace(raw)
	}
	return identity
}

// matchingPodLease checks strict lease presence for one node. A missing or
// empty Pod UID is rejected as lease_missing. For a managed multi-card DRA Pod,
// a present lease-card-id or lease-node hint must be non-empty and match a
// live lease on this node; malformed or mismatched hints fail closed.
func matchingPodLease(leases []model.Lease, identity podLeaseIdentity, node string) (bool, string) {
	if !hasMatchingLiveLease(leases, identity.podUID) {
		return false, ReasonLeaseMissing
	}
	if !identity.managedMultiCardDRA {
		return true, ""
	}
	if identity.leaseNodeSet && (identity.leaseNode == "" || identity.leaseNode != node) {
		return false, ReasonLeaseIdentityMismatch
	}
	if identity.leaseCardIDSet && identity.leaseCardID == "" {
		return false, ReasonLeaseIdentityMismatch
	}
	if !identity.leaseCardIDSet {
		return true, ""
	}
	for _, live := range leases {
		if live.PodUID != identity.podUID {
			continue
		}
		if live.State != model.LeasePending && live.State != model.LeaseActive {
			continue
		}
		if live.Placement.CardID == identity.leaseCardID {
			return true, ""
		}
	}
	return false, ReasonLeaseIdentityMismatch
}

// strictDeclaredReason enforces declared-channel provenance in strict lease
// mode. Legacy gate-only snapshots remain compatible because the check is off
// unless RequireLease is enabled. Strict mode requires an explicit source,
// rejects the legacy measured fallback and malformed allocator metadata, and
// requires a fresh allocator sample when the source is allocator. Static
// capacity declarations are fixed values and carry no allocator timestamp.
func (h *Handler) strictDeclaredReason(card model.Card) string {
	if !h.requireLease {
		return ""
	}
	if card.DeclaredSource == "" || !model.KnownDeclaredSource(card.DeclaredSource) {
		return ReasonDeclaredUnavailable
	}
	if !card.DeclaredKnown {
		return ReasonDeclaredUnavailable
	}
	if err := model.ValidateCardDeclared(card); err != nil {
		return ReasonDeclaredUnavailable
	}
	if card.DeclaredSource == model.DeclaredSourceAllocator && h.gate.DeclaredMaxAgeMillis <= 0 {
		return ReasonDeclaredUnavailable
	}
	return ""
}

// strictPreemptUnsupported reports whether a GPU preemption request must fail
// closed under strict lease mode. CPU-only and unmanaged DRA Pods keep their
// existing behavior.
func (h *Handler) strictPreemptUnsupported(pod model.Pod) bool {
	if !h.requireLease {
		return false
	}
	return pod.Slices > 0 || pod.MemoryMiB > 0
}

// recordPreemptionRejection exposes strict GPU preemption policy rejections.
// The response stays fail-closed; the counter carries the request path and the
// stable reason code.
func (h *Handler) recordPreemptionRejection(method string) {
	if h == nil || h.registry == nil {
		return
	}
	h.registry.Add("extender_preemption_rejections_total", metrics.Labels{
		"method": method,
		"reason": ReasonLeasePreemptUnsupported,
	}, 1)
}

// effectiveLeaseCatalog overlays other live leases on each card snapshot with
// one indexed lease.Overlay. The returned slices are fresh copies; the cached
// raw catalog is never mutated.
func effectiveLeaseCatalog(cards map[string][]model.Card, leases []model.Lease, podUID string) map[string][]model.Card {
	if len(leases) == 0 {
		return cards
	}
	totalCards := 0
	for _, nodeCards := range cards {
		totalCards += len(nodeCards)
	}
	allCards := make([]model.Card, 0, totalCards)
	for _, nodeCards := range cards {
		allCards = append(allCards, nodeCards...)
	}
	overlay := lease.NewOverlay(leases, allCards...)
	effective := make(map[string][]model.Card, len(cards))
	for node, nodeCards := range cards {
		overlaid := make([]model.Card, len(nodeCards))
		for index, card := range nodeCards {
			overlaid[index] = overlay.EffectiveCardExcluding(card, podUID)
		}
		effective[node] = overlaid
	}
	return effective
}

// applyLiveLeaseOverlay overlays other live leases on one explicit card list
// with a single indexed lease.Overlay. It returns fresh copies and never
// mutates the input slice.
func applyLiveLeaseOverlay(cards []model.Card, leases []model.Lease, podUID string) []model.Card {
	if len(leases) == 0 {
		return cards
	}
	overlay := lease.NewOverlay(leases, cards...)
	overlaid := make([]model.Card, len(cards))
	for index, card := range cards {
		overlaid[index] = overlay.EffectiveCardExcluding(card, podUID)
	}
	return overlaid
}
