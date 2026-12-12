package ledger

import (
	"math"
	"sort"
)

// ServiceLedger ranks tenants by exponentially decayed service units per
// weight. It is a ranking signal for a queue or a fairness-aware scorer; it
// does not allocate slots itself.
//
// The caller advances time by calling Decay once per tick and records service
// with Observe. A tenant that was served recently has a larger weighted usage
// and sorts later; a tenant with no history has usage zero and sorts first.
//
// A half-life of zero disables the ledger: Decay and Observe are no-ops and
// Order returns the input order unchanged. A weight that is missing or not
// positive is treated as 1.
type ServiceLedger struct {
	weights  map[string]float64
	usage    map[string]float64
	halfLife float64
}

// NewService creates a service ledger. weights may be nil (all weights are 1);
// halfLifeTicks is the number of ticks after which a unit of service decays by
// half.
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

// Enabled reports whether the ledger has a positive half-life.
func (l *ServiceLedger) Enabled() bool {
	return l != nil && l.halfLife > 0
}

// Decay applies one tick of exponential decay. It is a no-op when the ledger is
// disabled or has no history.
func (l *ServiceLedger) Decay() {
	if !l.Enabled() || len(l.usage) == 0 {
		return
	}
	alpha := math.Exp2(-1 / l.halfLife)
	for tenant, usage := range l.usage {
		l.usage[tenant] = usage * alpha
	}
}

// Observe records service units for a tenant. Non-positive units are ignored.
func (l *ServiceLedger) Observe(tenant string, units int64) {
	if !l.Enabled() || tenant == "" || units <= 0 {
		return
	}
	l.usage[tenant] += float64(units)
}

// Share returns the tenant's decayed service per unit of weight. A disabled
// ledger or an unknown tenant returns zero.
func (l *ServiceLedger) Share(tenant string) float64 {
	if !l.Enabled() {
		return 0
	}
	return l.usage[tenant] / l.weight(tenant)
}

// Usage returns the decayed service units for a tenant, without weight
// normalization.
func (l *ServiceLedger) Usage(tenant string) float64 {
	if !l.Enabled() {
		return 0
	}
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
	sort.SliceStable(out, func(i, j int) bool {
		left, right := l.Share(out[i]), l.Share(out[j])
		if left != right {
			return left < right
		}
		return out[i] < out[j]
	})
	return out
}

func (l *ServiceLedger) weight(tenant string) float64 {
	weight := l.weights[tenant]
	if weight <= 0 {
		return 1
	}
	return weight
}
