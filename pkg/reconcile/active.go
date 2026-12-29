package reconcile

import "fmt"

// ValidateActive checks that a gate satisfies the active contract. On the
// active path the gate stays enabled and measured-sample freshness is always
// enforced: MaxAgeMillis must be positive, the gate cannot be disabled, and
// negative limits are rejected.
func (g Gate) ValidateActive() error {
	if g.Disabled {
		return fmt.Errorf("reconcile: gate cannot be disabled on the active contract")
	}
	if g.MarginMiB < 0 {
		return fmt.Errorf("reconcile: margin must be >= 0 on the active contract")
	}
	if g.MaxAgeMillis <= 0 {
		return fmt.Errorf("reconcile: MaxAgeMillis must be > 0 on the active contract")
	}
	if g.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("reconcile: DeclaredMaxAgeMillis must be >= 0 on the active contract")
	}
	return nil
}
