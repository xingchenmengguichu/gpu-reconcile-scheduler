package extender

import "fmt"

// ValidateActiveOptions checks that extender options satisfy the active
// contract: measured telemetry freshness stays enabled with a positive max
// age, AllowNoMaxAge is rejected, and the reconciliation gate stays enabled.
func ValidateActiveOptions(opts Options) error {
	if opts.MaxAge <= 0 || opts.MaxAge.Milliseconds() <= 0 {
		return fmt.Errorf("extender: max age must be > 0 on the active contract")
	}
	if opts.AllowNoMaxAge {
		return fmt.Errorf("extender: AllowNoMaxAge is not allowed on the active contract")
	}
	if opts.MarginMiB < 0 {
		return fmt.Errorf("extender: margin must be >= 0 on the active contract")
	}
	if opts.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("extender: declared max age must be >= 0 on the active contract")
	}
	if opts.ReconcileEnabled != nil && !*opts.ReconcileEnabled {
		return fmt.Errorf("extender: reconcile cannot be disabled on the active contract")
	}
	if err := validateLeaseOptions(opts); err != nil {
		return err
	}
	return nil
}

// RunActive starts the HTTP decision service under the active contract. It
// rejects zero or sub-millisecond max age, AllowNoMaxAge, and a disabled
// reconciliation gate, then always requires strict freshness and a positive
// decision clock. Use Run only for an explicit legacy path.
func RunActive(opts Options) error {
	if err := ValidateActiveOptions(opts); err != nil {
		return err
	}
	opts.RequireFreshness = true
	opts.AllowNoMaxAge = false
	return run(opts)
}
