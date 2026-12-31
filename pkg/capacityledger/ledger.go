package capacityledger

import (
	"fmt"
	"sort"
	"sync"
)

const maxTransactionEntries = 64

// AccountBalance is one account/resource position in a snapshot.
type AccountBalance struct {
	Account  string   `json:"account"`
	Resource Resource `json:"resource"`
	Balance  int64    `json:"balance"`
}

// Ledger is an in-memory append-only double-entry capacity ledger. It is safe
// for concurrent use. Every accepted transaction is immutable and every
// operation is deterministic for a given input sequence.
//
// Idempotency is checked before epoch, plan, and balance validation: a retry
// with the same key and identical canonical payload returns the stored
// transaction even after the region epoch or plan version advances. A reused
// key with a different payload fails closed with ErrIdempotencyConflict.
type Ledger struct {
	mu           sync.Mutex
	balances     map[string]map[Resource]int64
	transactions []Transaction
	byKey        map[string]Transaction
	regionEpochs map[string]uint64
	regionPlans  map[string]uint64
	revision     uint64
}

// New creates an empty ledger.
func New() *Ledger {
	return &Ledger{
		balances:     make(map[string]map[Resource]int64),
		byKey:        make(map[string]Transaction),
		regionEpochs: make(map[string]uint64),
		regionPlans:  make(map[string]uint64),
	}
}

// AdvanceRegionEpoch raises a region's fencing epoch. The first epoch must be
// positive; later epochs must be strictly larger. A stale leader cannot lower
// an epoch or append under an older one.
func (l *Ledger) AdvanceRegionEpoch(region string, epoch uint64) error {
	if err := validateRegion(region); err != nil {
		return err
	}
	if epoch == 0 {
		return fmt.Errorf("%w: epoch must be positive", ErrInvalidTransaction)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.regionEpochs[region]
	if current > 0 && epoch <= current {
		return fmt.Errorf("%w: region %q epoch %d is not newer than %d", ErrFenced, region, epoch, current)
	}
	l.regionEpochs[region] = epoch
	l.revision++
	return nil
}

// RegionEpoch returns a region's current fencing epoch and whether the region
// has been opened.
func (l *Ledger) RegionEpoch(region string) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	epoch, ok := l.regionEpochs[region]
	return epoch, ok
}

// RegionPlanVersion returns the newest plan version accepted for a region.
func (l *Ledger) RegionPlanVersion(region string) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.regionPlans[region]
}

// AdvancePlanVersion raises a region's monotonic plan fence. A positive
// version must be strictly larger than the previous one.
func (l *Ledger) AdvancePlanVersion(region string, plan uint64) error {
	if err := validateRegion(region); err != nil {
		return err
	}
	if plan == 0 {
		return fmt.Errorf("%w: plan version must be positive", ErrInvalidTransaction)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.regionPlans[region]
	if current > 0 && plan <= current {
		return fmt.Errorf("%w: region %q plan %d is not newer than %d", ErrStalePlan, region, plan, current)
	}
	l.regionPlans[region] = plan
	l.revision++
	return nil
}

// Append validates, orders, and records one transaction. It returns the stored
// transaction and whether an existing idempotent record was replayed.
func (l *Ledger) Append(tx Transaction) (Transaction, bool, error) {
	normalized, err := canonicalTransaction(tx)
	if err != nil {
		return Transaction{}, false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if existing, ok := l.byKey[normalized.IdempotencyKey]; ok {
		if sameTransaction(existing, normalized) {
			return existing.Clone(), true, nil
		}
		return Transaction{}, false, fmt.Errorf("%w: key %q", ErrIdempotencyConflict, normalized.IdempotencyKey)
	}
	if err := l.validateFencingLocked(normalized); err != nil {
		return Transaction{}, false, err
	}
	next, err := l.applyBalancesLocked(normalized)
	if err != nil {
		return Transaction{}, false, err
	}
	l.balances = next
	l.transactions = append(l.transactions, normalized.Clone())
	l.byKey[normalized.IdempotencyKey] = normalized.Clone()
	if normalized.Kind == KindReserve || normalized.Kind == KindSettle || normalized.Kind == KindRelease || normalized.Kind == KindCompensate {
		if normalized.PlanVersion > l.regionPlans[normalized.Region] {
			l.regionPlans[normalized.Region] = normalized.PlanVersion
		}
	}
	l.revision++
	return normalized.Clone(), false, nil
}

func canonicalTransaction(tx Transaction) (Transaction, error) {
	if err := validIdentifier("transaction id", tx.ID); err != nil {
		return Transaction{}, err
	}
	if err := validIdentifier("idempotency key", tx.IdempotencyKey); err != nil {
		return Transaction{}, err
	}
	if !tx.Kind.Valid() {
		return Transaction{}, fmt.Errorf("%w: unknown kind %q", ErrInvalidTransaction, tx.Kind)
	}
	if tx.AtMillis < 0 {
		return Transaction{}, fmt.Errorf("%w: at_millis must be >= 0", ErrInvalidTransaction)
	}
	if tx.ReferenceID != "" {
		if err := validIdentifier("reference id", tx.ReferenceID); err != nil {
			return Transaction{}, err
		}
	}
	if len(tx.Entries) == 0 || len(tx.Entries) > maxTransactionEntries {
		return Transaction{}, fmt.Errorf("%w: entries must contain 1..%d items", ErrInvalidTransaction, maxTransactionEntries)
	}
	if regionScopedKind(tx.Kind) {
		if err := validateRegion(tx.Region); err != nil {
			return Transaction{}, err
		}
		if tx.Epoch == 0 {
			return Transaction{}, fmt.Errorf("%w: region-scoped transaction requires a positive epoch", ErrInvalidTransaction)
		}
		if tx.PlanVersion == 0 {
			return Transaction{}, fmt.Errorf("%w: region-scoped transaction requires a positive plan version", ErrInvalidTransaction)
		}
	} else {
		if tx.Region != "" || tx.Epoch != 0 || tx.PlanVersion != 0 {
			return Transaction{}, fmt.Errorf("%w: kind %q must not carry region, epoch, or plan version", ErrInvalidTransaction, tx.Kind)
		}
	}
	seen := make(map[string]map[Resource]struct{}, len(tx.Entries))
	sums := make(map[Resource]int64, 2)
	entries := make([]Entry, 0, len(tx.Entries))
	for _, entry := range tx.Entries {
		if err := validateAccount(entry.Account); err != nil {
			return Transaction{}, err
		}
		if !entry.Resource.Valid() {
			return Transaction{}, fmt.Errorf("%w: unknown resource %q", ErrInvalidTransaction, entry.Resource)
		}
		if entry.Delta == 0 {
			return Transaction{}, fmt.Errorf("%w: zero delta for %s %s", ErrInvalidTransaction, entry.Account, entry.Resource)
		}
		if seen[entry.Account] == nil {
			seen[entry.Account] = make(map[Resource]struct{})
		}
		if _, duplicate := seen[entry.Account][entry.Resource]; duplicate {
			return Transaction{}, fmt.Errorf("%w: duplicate account/resource %s/%s", ErrInvalidTransaction, entry.Account, entry.Resource)
		}
		seen[entry.Account][entry.Resource] = struct{}{}
		if tx.Kind != KindOpening && isSupplyAccount(entry.Account) {
			return Transaction{}, fmt.Errorf("%w: supply account %q is immutable after opening", ErrInvalidTransaction, entry.Account)
		}
		if tx.Kind == KindOpening {
			if isSupplyAccount(entry.Account) && entry.Delta > 0 {
				return Transaction{}, fmt.Errorf("%w: opening supply account %q must be debited, not credited", ErrInvalidTransaction, entry.Account)
			}
			if !isSupplyAccount(entry.Account) && entry.Delta < 0 {
				return Transaction{}, fmt.Errorf("%w: opening destination account %q must be credited, not debited", ErrInvalidTransaction, entry.Account)
			}
		}
		sums[entry.Resource] += entry.Delta
		entries = append(entries, entry)
	}
	for resource, sum := range sums {
		if sum != 0 {
			return Transaction{}, fmt.Errorf("%w: resource %s is unbalanced by %d", ErrInvalidTransaction, resource, sum)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Account != entries[j].Account {
			return entries[i].Account < entries[j].Account
		}
		if entries[i].Resource != entries[j].Resource {
			return entries[i].Resource < entries[j].Resource
		}
		return entries[i].Delta < entries[j].Delta
	})
	tx.Entries = entries
	return tx, nil
}

func sameTransaction(left, right Transaction) bool {
	if left.ID != right.ID || left.IdempotencyKey != right.IdempotencyKey || left.Kind != right.Kind ||
		left.Region != right.Region || left.Epoch != right.Epoch || left.PlanVersion != right.PlanVersion ||
		left.ReferenceID != right.ReferenceID || len(left.Entries) != len(right.Entries) {
		return false
	}
	for i := range left.Entries {
		if left.Entries[i] != right.Entries[i] {
			return false
		}
	}
	return true
}

func (l *Ledger) validateFencingLocked(tx Transaction) error {
	if !regionScopedKind(tx.Kind) {
		return nil
	}
	current, ok := l.regionEpochs[tx.Region]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownRegion, tx.Region)
	}
	if tx.Epoch < current {
		return fmt.Errorf("%w: region %q epoch %d is older than %d", ErrFenced, tx.Region, tx.Epoch, current)
	}
	if tx.Epoch > current {
		return fmt.Errorf("%w: region %q epoch %d is newer than %d; advance the epoch first", ErrEpochMismatch, tx.Region, tx.Epoch, current)
	}
	if last := l.regionPlans[tx.Region]; last > 0 && tx.PlanVersion < last {
		return fmt.Errorf("%w: region %q plan %d is older than %d", ErrStalePlan, tx.Region, tx.PlanVersion, last)
	}
	return nil
}

func (l *Ledger) applyBalancesLocked(tx Transaction) (map[string]map[Resource]int64, error) {
	next := make(map[string]map[Resource]int64, len(l.balances))
	for account, resources := range l.balances {
		copied := make(map[Resource]int64, len(resources))
		for resource, balance := range resources {
			copied[resource] = balance
		}
		next[account] = copied
	}
	for _, entry := range tx.Entries {
		if next[entry.Account] == nil {
			next[entry.Account] = make(map[Resource]int64)
		}
		newBalance := next[entry.Account][entry.Resource] + entry.Delta
		if newBalance < 0 && !isSupplyAccount(entry.Account) {
			return nil, fmt.Errorf("%w: account %s %s would become %d", ErrInsufficientBalance, entry.Account, entry.Resource, newBalance)
		}
		if newBalance < 0 && tx.Kind != KindOpening {
			return nil, fmt.Errorf("%w: supply account %s %s only moves on opening", ErrInvalidTransaction, entry.Account, entry.Resource)
		}
		next[entry.Account][entry.Resource] = newBalance
	}
	return next, nil
}

// Balance returns the current balance of account/resource. Missing balances
// are zero.
func (l *Ledger) Balance(account string, resource Resource) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.balances[account][resource]
}

// Accounts returns a deterministic sorted snapshot of all non-zero balances.
func (l *Ledger) Accounts() []AccountBalance {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]AccountBalance, 0)
	for account, resources := range l.balances {
		for resource, balance := range resources {
			if balance == 0 {
				continue
			}
			out = append(out, AccountBalance{Account: account, Resource: resource, Balance: balance})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		return out[i].Resource < out[j].Resource
	})
	return out
}

// Transactions returns a deep-copied transaction history in append order.
func (l *Ledger) Transactions() []Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Transaction, 0, len(l.transactions))
	for _, tx := range l.transactions {
		out = append(out, tx.Clone())
	}
	return out
}

// Revision returns the monotonic mutation counter.
func (l *Ledger) Revision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

// Verify replays the recorded history and checks invariant conservation and
// non-negative positions. It is a diagnostic check, not a substitute for the
// transactional checks in Append.
func (l *Ledger) Verify() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	balances := make(map[string]map[Resource]int64)
	for i, tx := range l.transactions {
		normalized, err := canonicalTransaction(tx)
		if err != nil {
			return fmt.Errorf("transaction %d: %w", i, err)
		}
		next := make(map[string]map[Resource]int64, len(balances))
		for account, resources := range balances {
			copied := make(map[Resource]int64, len(resources))
			for resource, balance := range resources {
				copied[resource] = balance
			}
			next[account] = copied
		}
		for _, entry := range normalized.Entries {
			if next[entry.Account] == nil {
				next[entry.Account] = make(map[Resource]int64)
			}
			value := next[entry.Account][entry.Resource] + entry.Delta
			if value < 0 && !isSupplyAccount(entry.Account) {
				return fmt.Errorf("transaction %d: account %s %s negative %d", i, entry.Account, entry.Resource, value)
			}
			next[entry.Account][entry.Resource] = value
		}
		balances = next
	}
	for account, resources := range l.balances {
		for resource, balance := range resources {
			if balances[account][resource] != balance {
				return fmt.Errorf("balance mismatch for %s/%s: recorded %d replayed %d", account, resource, balance, balances[account][resource])
			}
		}
	}
	return nil
}
