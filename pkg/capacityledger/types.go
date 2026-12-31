// Package capacityledger provides a deterministic, append-only capacity and
// quota ledger for hierarchical regional scheduling models.
//
// The package is a pure core library: it owns no Kubernetes objects, talks to
// no remote service, and never creates or releases local leases. A local
// region remains the sole authority for lease state; this ledger records
// capacity/quota reservations, settlements, releases, borrows, transfers, and
// compensations with balanced double entries and monotonic fencing.
package capacityledger

import (
	"errors"
	"fmt"
	"strings"
)

// Resource is a capacity commodity tracked by the ledger. Capacity is counted
// in whole cards and memory MiB; balances must never be negative outside an
// opening supply account.
type Resource string

const (
	ResourceCards     Resource = "cards"
	ResourceMemoryMiB Resource = "memory_mib"
)

// Valid reports whether r is a supported resource.
func (r Resource) Valid() bool {
	return r == ResourceCards || r == ResourceMemoryMiB
}

// Kind is the intent of one ledger transaction. Kinds are semantic labels for
// audit and reconciliation; Append enforces balance, fencing, and non-negativity
// for every kind.
type Kind string

const (
	KindOpening    Kind = "opening"
	KindReserve    Kind = "reserve"
	KindSettle     Kind = "settle"
	KindRelease    Kind = "release"
	KindCompensate Kind = "compensate"
	KindBorrow     Kind = "borrow"
	KindRepay      Kind = "repay"
	KindTransfer   Kind = "transfer"
)

// Valid reports whether k is a supported transaction kind.
func (k Kind) Valid() bool {
	switch k {
	case KindOpening, KindReserve, KindSettle, KindRelease, KindCompensate, KindBorrow, KindRepay, KindTransfer:
		return true
	default:
		return false
	}
}

// Entry is one account movement in a transaction. Positive Delta credits the
// account and negative Delta debits it. Every transaction must balance to zero
// for each resource.
type Entry struct {
	Account  string   `json:"account"`
	Resource Resource `json:"resource"`
	Delta    int64    `json:"delta"`
}

// Transaction is an immutable ledger record after Append accepts it.
type Transaction struct {
	ID             string  `json:"id"`
	IdempotencyKey string  `json:"idempotency_key"`
	Kind           Kind    `json:"kind"`
	Region         string  `json:"region,omitempty"`
	Epoch          uint64  `json:"epoch,omitempty"`
	PlanVersion    uint64  `json:"plan_version,omitempty"`
	ReferenceID    string  `json:"reference_id,omitempty"`
	AtMillis       int64   `json:"at_millis"`
	Entries        []Entry `json:"entries"`
}

// Clone returns a deep copy of tx.
func (tx Transaction) Clone() Transaction {
	out := tx
	out.Entries = append([]Entry(nil), tx.Entries...)
	return out
}

// Errors returned by ledger operations. Callers can classify fail-closed
// outcomes with errors.Is.
var (
	ErrInvalidTransaction      = errors.New("capacity ledger: invalid transaction")
	ErrIdempotencyConflict     = errors.New("capacity ledger: idempotency key conflict")
	ErrInsufficientBalance     = errors.New("capacity ledger: insufficient balance")
	ErrFenced                  = errors.New("capacity ledger: stale region epoch")
	ErrUnknownRegion           = errors.New("capacity ledger: unknown region")
	ErrEpochMismatch           = errors.New("capacity ledger: epoch requires advance")
	ErrStalePlan               = errors.New("capacity ledger: stale plan version")
	ErrInvalidAccount          = errors.New("capacity ledger: invalid account")
	ErrUnknownReservation      = errors.New("capacity ledger: unknown reservation")
	ErrInvalidReservationState = errors.New("capacity ledger: invalid reservation state")
	ErrUnknownLease            = errors.New("capacity ledger: unknown lease")
)

// Account naming helpers. Accounts are deterministic strings so the ledger
// can audit and reconstruct positions without hidden side tables.

// SupplyAccount is the opening-capacity contra account for a region. It is the
// only account type allowed to carry a negative balance and may only move in
// an opening transaction.
func SupplyAccount(region string) string { return "supply/" + region }

// QuotaSupplyAccount is the opening-quota contra account. It uses its own
// namespace so a region named "quota" cannot collide with it.
func QuotaSupplyAccount() string { return "quota_supply" }

// FreeAccount holds unused regional capacity.
func FreeAccount(region string) string { return "free/" + region }

// ReservedAccount holds regional capacity reserved for a tenant but not yet
// settled by a local active lease.
func ReservedAccount(region, tenant string) string { return "reserved/" + region + "/" + tenant }

// InUseAccount holds regional capacity settled against local active leases.
func InUseAccount(region, tenant string) string { return "inuse/" + region + "/" + tenant }

// QuotaAvailableAccount holds tenant quota tokens available for reservation.
func QuotaAvailableAccount(tenant string) string { return "quota_available/" + tenant }

// QuotaReservedAccount holds tenant quota tokens reserved but not settled.
func QuotaReservedAccount(tenant string) string { return "quota_reserved/" + tenant }

// QuotaInUseAccount holds tenant quota tokens settled against active leases.
func QuotaInUseAccount(tenant string) string { return "quota_inuse/" + tenant }

func validIdentifier(label, value string) error {
	if value == "" {
		return fmt.Errorf("%w: %s is empty", ErrInvalidTransaction, label)
	}
	if len(value) > 256 {
		return fmt.Errorf("%w: %s exceeds 256 bytes", ErrInvalidTransaction, label)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("%w: %s has surrounding whitespace", ErrInvalidTransaction, label)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: %s must contain printable non-space ASCII characters", ErrInvalidTransaction, label)
		}
	}
	return nil
}

// validSegment validates an identifier that is embedded in account paths.
// Slashes are rejected because '/' separates region and tenant in account
// names; colons are allowed and escaped in composite transaction keys.
func validSegment(label, value string) error {
	if err := validIdentifier(label, value); err != nil {
		return err
	}
	if strings.Contains(value, "/") {
		return fmt.Errorf("%w: %s must not contain '/'", ErrInvalidTransaction, label)
	}
	return nil
}

// escapeKeyPart escapes reserved composite-key separators so identifiers that
// contain colons cannot collide with another region or reservation split.
func escapeKeyPart(value string) string {
	value = strings.ReplaceAll(value, "%", "%25")
	value = strings.ReplaceAll(value, ":", "%3A")
	return strings.ReplaceAll(value, "/", "%2F")
}

func validateRegion(region string) error {
	return validSegment("region", region)
}

func validateTenant(tenant string) error {
	return validSegment("tenant", tenant)
}

func validateAccount(account string) error {
	if account == "" || len(account) > 512 || strings.TrimSpace(account) != account {
		return fmt.Errorf("%w: %q", ErrInvalidAccount, account)
	}
	for _, r := range account {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: %q", ErrInvalidAccount, account)
		}
	}
	return nil
}

func regionScopedKind(kind Kind) bool {
	switch kind {
	case KindReserve, KindSettle, KindRelease, KindCompensate:
		return true
	default:
		return false
	}
}

func isSupplyAccount(account string) bool {
	return account == QuotaSupplyAccount() || strings.HasPrefix(account, "supply/")
}
