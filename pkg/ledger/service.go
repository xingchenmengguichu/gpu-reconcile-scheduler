package ledger

import (
	"fmt"
	"math"
	"sort"
	"sync"
)

// ServiceLedger ranks tenants by exponentially decayed service units per
// weight. It is a ranking signal for a queue or a fairness-aware scorer; it
// does not allocate slots itself.
//
// The caller advances time by calling Decay once per tick and records service
// with Observe. A tenant that was served recently has a larger weighted usage
// and sorts later; a tenant with no history has usage zero and sorts first.
//
// A half-life of zero (or any non-finite value) disables the ledger: Decay and
// Observe are no-ops and Order returns the input order unchanged. A weight that
// is missing, non-finite, or not positive is treated as 1.
//
// Decay removes tenants whose decayed usage falls to the near-zero floor so an
// unbounded stream of one-off tenant names cannot grow the usage map forever;
// Reset clears all usage explicitly.
type ServiceLedger struct {
	mu       sync.Mutex
	weights  map[string]float64
	usage    map[string]float64
	halfLife float64
}

// ValidateServiceConfig checks the configuration accepted by NewService:
// halfLifeTicks must be finite and non-negative, and every explicit weight
// must be finite. A zero or negative weight is allowed and falls back to 1.
func ValidateServiceConfig(weights map[string]float64, halfLifeTicks float64) error {
	if math.IsNaN(halfLifeTicks) || math.IsInf(halfLifeTicks, 0) {
		return fmt.Errorf("ledger: service half-life must be finite")
	}
	if halfLifeTicks < 0 {
		return fmt.Errorf("ledger: service half-life must be >= 0")
	}
	for tenant, weight := range weights {
		if math.IsNaN(weight) || math.IsInf(weight, 0) {
			return fmt.Errorf("ledger: service weight for tenant %q must be finite", tenant)
		}
	}
	return nil
}

// NewService creates a service ledger. weights may be nil (all weights are 1);
// halfLifeTicks is the number of ticks after which a unit of service decays by
// half. Non-finite weights and non-finite half-lives are treated as invalid
// configuration: non-finite weights fall back to 1 and a non-finite half-life
// disables the ledger. Call ValidateServiceConfig to reject them explicitly.
func NewService(weights map[string]float64, halfLifeTicks float64) *ServiceLedger {
	copied := make(map[string]float64, len(weights))
	for tenant, weight := range weights {
		copied[tenant] = weight
	}
	return &ServiceLedger{
		weights:  copied,
		usage:    make(map[string]float64),
		halfLife: halfLifeTicks,
	}
}

// Enabled reports whether the ledger has a positive finite half-life.
func (l *ServiceLedger) Enabled() bool {
	return l != nil && l.halfLife > 0 && !math.IsNaN(l.halfLife) && !math.IsInf(l.halfLife, 0)
}

// serviceUsageFloor is the decayed usage below which a tenant entry is pruned.
// It is far below one service unit, so meaningful history is preserved while
// decayed-away tenants release map entry.
const serviceUsageFloor = 1e-12

// Decay applies one tick of exponential decay and prunes entries that have
// decayed to the near-zero floor. It is a no-op when the ledger is disabled or
// has no history.
func (l *ServiceLedger) Decay() {
	if !l.Enabled() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.usage) == 0 {
		return
	}
	alpha := math.Exp2(-1 / l.halfLife)
	for tenant, usage := range l.usage {
		next := usage * alpha
		if next <= serviceUsageFloor {
			delete(l.usage, tenant)
			continue
		}
		l.usage[tenant] = next
	}
}

// Reset clears all recorded usage while keeping configured weights and
// half-life. It is safe to call on a nil receiver and on a disabled ledger.
func (l *ServiceLedger) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.usage = make(map[string]float64)
}

// Observe records service units for a tenant. Non-positive units are ignored.
func (l *ServiceLedger) Observe(tenant string, units int64) {
	if !l.Enabled() || tenant == "" || units <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.usage == nil {
		l.usage = make(map[string]float64)
	}
	l.usage[tenant] += float64(units)
}

// Share returns the tenant's decayed service per unit of weight. A disabled
// ledger or an unknown tenant returns zero.
func (l *ServiceLedger) Share(tenant string) float64 {
	if !l.Enabled() {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.usage[tenant] / l.weight(tenant)
}

// Usage returns the decayed service units for a tenant, without weight
// normalization.
func (l *ServiceLedger) Usage(tenant string) float64 {
	if !l.Enabled() {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.usage[tenant]
}

// Order returns the tenants sorted by ascending weighted usage, so the least
// served tenant is first. The tie-break is the tenant name, which makes the
// result deterministic. A disabled ledger returns a copy of the input order.
func (l *ServiceLedger) Order(tenants []string) []string {
	out := append([]string(nil), tenants...)
	if !l.Enabled() {
		return out
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		left, right := l.shareLocked(out[i]), l.shareLocked(out[j])
		if left != right {
			return left < right
		}
		return out[i] < out[j]
	})
	return out
}

func (l *ServiceLedger) shareLocked(tenant string) float64 {
	return l.usage[tenant] / l.weight(tenant)
}

func (l *ServiceLedger) weight(tenant string) float64 {
	weight := l.weights[tenant]
	if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0 {
		return 1
	}
	return weight
}
