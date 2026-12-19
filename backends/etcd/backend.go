// Package etcd implements a linearizable lease snapshot backend over etcd v3.
//
// Ownership is established with an etcd election session. Every state read
// verifies that the session's election key is still current, and every write
// is a transaction that compares that election key and the state key's
// ModRevision before storing the new snapshot. A paused or partitioned old
// leader therefore fails the compare and returns lease.ErrFenced without
// mutating state. The persistent fence key records a monotonic term for
// observability and fail-closed restart behavior.
package etcd

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

// Authority modes bind an etcd prefix to one lease-owning deployment mode.
// A prefix cannot be shared between serve-etcd and direct adapter authority.
const (
	AuthorityServe   = "serve"
	AuthorityAdapter = "adapter"
)

// Config configures an etcd-backed lease snapshot store.
type Config struct {
	Endpoints []string
	Prefix    string
	Holder    string
	// Authority selects the exclusive authority mode bound to the prefix:
	// AuthorityServe for serve-etcd or AuthorityAdapter for direct adapter mode.
	Authority        string
	TTL              time.Duration
	DialTimeout      time.Duration
	OperationTimeout time.Duration
	TLS              *tls.Config
	Username         string
	Password         string
}

// Backend implements lease.SnapshotBackend using etcd transactions.
type Backend struct {
	client           *clientv3.Client
	cancelClient     context.CancelFunc
	session          *concurrency.Session
	election         *concurrency.Election
	prefix           string
	authority        string
	authorityKey     string
	stateKey         string
	fenceKey         string
	leaderKey        string
	leaderCreateRev  int64
	holder           string
	operationTimeout time.Duration
	term             atomic.Uint64
	closed           atomic.Bool
}

var _ lease.SnapshotBackend = (*Backend)(nil)

// New connects to etcd, campaigns for leadership under prefix, records the
// next persistent term, and returns a backend bound to that leadership term.
// It blocks until this process becomes leader or ctx ends. The setup ctx
// bounds session creation as well as campaigning; once New succeeds the
// session and client keep their own lifetime until Close.
func New(ctx context.Context, cfg Config) (*Backend, error) {
	if len(cfg.Endpoints) == 0 {
		return nil, fmt.Errorf("lease/etcd: at least one endpoint is required")
	}
	for _, endpoint := range cfg.Endpoints {
		if strings.TrimSpace(endpoint) == "" {
			return nil, fmt.Errorf("lease/etcd: endpoint must not be empty")
		}
	}
	prefix := strings.Trim(cfg.Prefix, "/")
	if prefix == "" {
		return nil, fmt.Errorf("lease/etcd: prefix is required")
	}
	holder := strings.TrimSpace(cfg.Holder)
	if holder == "" {
		return nil, fmt.Errorf("lease/etcd: holder is required")
	}
	authority := strings.TrimSpace(cfg.Authority)
	if authority != AuthorityServe && authority != AuthorityAdapter {
		return nil, fmt.Errorf("lease/etcd: authority must be %q or %q", AuthorityServe, AuthorityAdapter)
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	if ttl < time.Second {
		return nil, fmt.Errorf("lease/etcd: TTL must be at least 1s")
	}
	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}
	operationTimeout := cfg.OperationTimeout
	if operationTimeout <= 0 {
		operationTimeout = 5 * time.Second
	}
	// The client context must outlive the startup ctx (callers may pass a
	// short-lived setup timeout), while grant/keepalive setup must observe
	// cancellation of ctx so a TLS mismatch or unreachable endpoint cannot
	// retry forever inside concurrency.NewSession.
	clientCtx, cancelClient := context.WithCancel(context.Background())
	stopStartupWatch := context.AfterFunc(ctx, cancelClient)
	client, err := clientv3.New(clientv3.Config{
		Context:     clientCtx,
		Endpoints:   cfg.Endpoints,
		DialTimeout: dialTimeout,
		TLS:         cfg.TLS,
		Username:    cfg.Username,
		Password:    cfg.Password,
	})
	if err != nil {
		stopStartupWatch()
		cancelClient()
		return nil, fmt.Errorf("lease/etcd: connect: %w", err)
	}
	session, err := concurrency.NewSession(client, concurrency.WithTTL(int(ttl/time.Second)))
	stopStartupWatch()
	if err != nil {
		cancelClient()
		_ = client.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("lease/etcd: create session: %w", ctxErr)
		}
		return nil, fmt.Errorf("lease/etcd: create session: %w", err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		_ = session.Close()
		cancelClient()
		_ = client.Close()
		return nil, fmt.Errorf("lease/etcd: create session: %w", ctxErr)
	}
	election := concurrency.NewElection(session, prefix+"/election")
	if err := election.Campaign(ctx, holder); err != nil {
		_ = session.Close()
		cancelClient()
		_ = client.Close()
		return nil, fmt.Errorf("lease/etcd: campaign: %w", err)
	}
	opCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	leaderKey := election.Key()
	resp, err := client.Get(opCtx, leaderKey)
	if err != nil {
		_ = session.Close()
		_ = client.Close()
		return nil, fmt.Errorf("lease/etcd: read leader key: %w", err)
	}
	if len(resp.Kvs) != 1 || string(resp.Kvs[0].Value) != holder {
		_ = session.Close()
		_ = client.Close()
		return nil, fmt.Errorf("%w: election key is not owned by holder %q", lease.ErrFenced, holder)
	}
	b := &Backend{
		client:           client,
		cancelClient:     cancelClient,
		session:          session,
		election:         election,
		prefix:           prefix,
		authority:        authority,
		authorityKey:     prefix + "/authority",
		stateKey:         prefix + "/state",
		fenceKey:         prefix + "/fence",
		leaderKey:        leaderKey,
		leaderCreateRev:  resp.Kvs[0].CreateRevision,
		holder:           holder,
		operationTimeout: operationTimeout,
	}
	if err := b.claimAuthority(opCtx); err != nil {
		_ = session.Close()
		cancelClient()
		_ = client.Close()
		return nil, err
	}
	term, err := b.claimTerm(opCtx)
	if err != nil {
		_ = session.Close()
		cancelClient()
		_ = client.Close()
		return nil, err
	}
	b.term.Store(term)
	return b, nil
}

// claimAuthority binds a previously unclaimed prefix to this deployment mode.
// A prefix already bound to the other mode is rejected fail-closed and is never
// overwritten; operators must migrate/clean a prefix deliberately.
func (b *Backend) claimAuthority(ctx context.Context) error {
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := b.client.Get(ctx, b.authorityKey)
		if err != nil {
			return fmt.Errorf("lease/etcd: read authority: %w", err)
		}
		if len(resp.Kvs) == 0 {
			tr, err := b.client.Txn(ctx).If(
				clientv3.Compare(clientv3.CreateRevision(b.leaderKey), "=", b.leaderCreateRev),
				clientv3.Compare(clientv3.CreateRevision(b.authorityKey), "=", 0),
			).Then(clientv3.OpPut(b.authorityKey, b.authority)).Commit()
			if err != nil {
				return fmt.Errorf("lease/etcd: bind authority: %w", err)
			}
			if tr.Succeeded {
				return nil
			}
			if err := b.verifyLeadership(ctx); err != nil {
				return err
			}
			continue
		}
		if len(resp.Kvs) != 1 {
			return fmt.Errorf("lease/etcd: unexpected authority marker state")
		}
		existing := strings.TrimSpace(string(resp.Kvs[0].Value))
		if existing != b.authority {
			return fmt.Errorf("%w: etcd prefix %q is bound to authority %q, refusing %q", lease.ErrFenced, b.prefix, existing, b.authority)
		}
		return nil
	}
	return fmt.Errorf("lease/etcd: could not bind authority marker")
}

func (b *Backend) claimTerm(ctx context.Context) (uint64, error) {
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := b.client.Get(ctx, b.fenceKey)
		if err != nil {
			return 0, fmt.Errorf("lease/etcd: read fence: %w", err)
		}
		var observed int64
		var current uint64
		if len(resp.Kvs) > 0 {
			observed = resp.Kvs[0].ModRevision
			parsed, err := strconv.ParseUint(string(resp.Kvs[0].Value), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("lease/etcd: corrupt fence value: %w", err)
			}
			current = parsed
		}
		next := current + 1
		tr, err := b.client.Txn(ctx).If(
			clientv3.Compare(clientv3.CreateRevision(b.leaderKey), "=", b.leaderCreateRev),
			clientv3.Compare(clientv3.ModRevision(b.fenceKey), "=", observed),
		).Then(clientv3.OpPut(b.fenceKey, strconv.FormatUint(next, 10))).Commit()
		if err != nil {
			return 0, fmt.Errorf("lease/etcd: record fence term: %w", err)
		}
		if tr.Succeeded {
			return next, nil
		}
		if err := b.verifyLeadership(ctx); err != nil {
			return 0, err
		}
	}
	return 0, fmt.Errorf("lease/etcd: could not advance fence term")
}

func (b *Backend) context() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), b.operationTimeout)
}

func (b *Backend) verifyLeadership(ctx context.Context) error {
	if b.closed.Load() {
		return fmt.Errorf("%w: backend is closed", lease.ErrFenced)
	}
	select {
	case <-b.session.Done():
		return fmt.Errorf("%w: election session ended", lease.ErrFenced)
	default:
	}
	resp, err := b.client.Get(ctx, b.leaderKey)
	if err != nil {
		return fmt.Errorf("lease/etcd: verify leadership: %w", err)
	}
	if len(resp.Kvs) != 1 {
		return fmt.Errorf("%w: election key is no longer present", lease.ErrFenced)
	}
	kv := resp.Kvs[0]
	if kv.CreateRevision != b.leaderCreateRev || string(kv.Value) != b.holder {
		return fmt.Errorf("%w: election key changed owner", lease.ErrFenced)
	}
	if term := b.term.Load(); term != 0 {
		fenceResp, err := b.client.Get(ctx, b.fenceKey)
		if err != nil {
			return fmt.Errorf("lease/etcd: verify fence: %w", err)
		}
		if len(fenceResp.Kvs) != 1 || string(fenceResp.Kvs[0].Value) != strconv.FormatUint(term, 10) {
			return fmt.Errorf("%w: fence term is no longer owned by this writer", lease.ErrFenced)
		}
	}
	return nil
}

// Load returns the committed state snapshot and its etcd ModRevision.
func (b *Backend) Load() ([]byte, int64, bool, error) {
	ctx, cancel := b.context()
	defer cancel()
	if err := b.verifyLeadership(ctx); err != nil {
		return nil, 0, false, err
	}
	resp, err := b.client.Get(ctx, b.stateKey)
	if err != nil {
		return nil, 0, false, fmt.Errorf("lease/etcd: load state: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return nil, 0, false, nil
	}
	kv := resp.Kvs[0]
	return append([]byte(nil), kv.Value...), kv.ModRevision, true, nil
}

// CompareAndSwap commits data only while this backend still owns leadership
// and the state key is still at expectedModRevision.
func (b *Backend) CompareAndSwap(expectedModRevision int64, data []byte) (int64, error) {
	if expectedModRevision < 0 {
		return 0, fmt.Errorf("lease/etcd: expected revision must be >= 0")
	}
	ctx, cancel := b.context()
	defer cancel()
	if err := b.verifyLeadership(ctx); err != nil {
		return 0, err
	}
	tr, err := b.client.Txn(ctx).If(
		clientv3.Compare(clientv3.CreateRevision(b.leaderKey), "=", b.leaderCreateRev),
		clientv3.Compare(clientv3.ModRevision(b.stateKey), "=", expectedModRevision),
	).Then(clientv3.OpPut(b.stateKey, string(data))).Commit()
	if err != nil {
		return b.reconcileAfterError(data, expectedModRevision, err)
	}
	if tr.Succeeded {
		return tr.Header.Revision, nil
	}
	// The transaction was definitively rejected. Distinguish lost leadership
	// from an unexpected concurrent state change.
	verifyCtx, verifyCancel := b.context()
	defer verifyCancel()
	if err := b.verifyLeadership(verifyCtx); err != nil {
		return 0, err
	}
	resp, getErr := b.client.Get(verifyCtx, b.stateKey)
	if getErr != nil {
		return 0, fmt.Errorf("%w: compare failed and state could not be read: %v", lease.ErrOutcomeUnknown, getErr)
	}
	if len(resp.Kvs) == 0 {
		if expectedModRevision != 0 {
			return 0, fmt.Errorf("%w: state disappeared", lease.ErrStaleRevision)
		}
	} else if resp.Kvs[0].ModRevision != expectedModRevision {
		return 0, fmt.Errorf("%w: state revision %d, expected %d", lease.ErrStaleRevision, resp.Kvs[0].ModRevision, expectedModRevision)
	}
	return 0, fmt.Errorf("%w: transaction rejected without a state change", lease.ErrOutcomeUnknown)
}

func (b *Backend) reconcileAfterError(data []byte, expectedModRevision int64, cause error) (int64, error) {
	ctx, cancel := b.context()
	defer cancel()
	if err := b.verifyLeadership(ctx); err != nil {
		if errors.Is(err, lease.ErrFenced) {
			return 0, err
		}
		return 0, fmt.Errorf("%w: %v (leadership check: %v)", lease.ErrOutcomeUnknown, cause, err)
	}
	resp, err := b.client.Get(ctx, b.stateKey)
	if err != nil {
		return 0, fmt.Errorf("%w: %v (state read: %v)", lease.ErrOutcomeUnknown, cause, err)
	}
	if len(resp.Kvs) == 1 && resp.Kvs[0].ModRevision != expectedModRevision && bytes.Equal(resp.Kvs[0].Value, data) {
		return resp.Kvs[0].ModRevision, nil
	}
	return 0, fmt.Errorf("%w: %v", lease.ErrOutcomeUnknown, cause)
}

// CheckWritable verifies that this backend still owns leadership and can read
// the committed state without mutating leases.
func (b *Backend) CheckWritable() error {
	ctx, cancel := b.context()
	defer cancel()
	if err := b.verifyLeadership(ctx); err != nil {
		return err
	}
	if _, err := b.client.Get(ctx, b.stateKey); err != nil {
		return fmt.Errorf("lease/etcd: check state: %w", err)
	}
	return nil
}

// Term returns the persistent fencing term for this leadership session.
func (b *Backend) Term() uint64 { return b.term.Load() }

// Done closes when the election session ends. Callers should stop serving
// immediately when this channel closes, even before another replica promotes.
func (b *Backend) Done() <-chan struct{} { return b.session.Done() }

// Close resigns leadership and closes the session and client.
func (b *Backend) Close() error {
	if !b.closed.CompareAndSwap(false, true) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), b.operationTimeout)
	defer cancel()
	_ = b.election.Resign(ctx)
	sessionErr := b.session.Close()
	clientErr := b.client.Close()
	if b.cancelClient != nil {
		b.cancelClient()
	}
	if sessionErr != nil {
		return fmt.Errorf("lease/etcd: close session: %w", sessionErr)
	}
	if clientErr != nil {
		return fmt.Errorf("lease/etcd: close client: %w", clientErr)
	}
	return nil
}
