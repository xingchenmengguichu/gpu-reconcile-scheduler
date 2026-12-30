package admission

import "fmt"

// TerminalLeaseError reports that an idempotent create request resolved to an
// existing terminal lease. The caller should treat the replay as terminal and
// choose a fresh request ID instead of retrying the same create request.
type TerminalLeaseError struct {
	Lease LeaseView
}

func (e *TerminalLeaseError) Error() string {
	if e == nil || e.Lease.ID == "" {
		return "admission: create request resolved to a terminal lease"
	}
	return fmt.Sprintf("admission: create request resolved to terminal lease %q in state %q", e.Lease.ID, e.Lease.State)
}
