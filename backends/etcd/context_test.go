package etcd

import (
	"context"
	"testing"
	"time"
)

func TestNewBoundsSessionSetupByContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	backend, err := New(ctx, Config{
		Endpoints:        []string{"http://127.0.0.1:1"},
		Prefix:           "context-bound-test",
		Holder:           "holder",
		Authority:        AuthorityServe,
		TTL:              2 * time.Second,
		DialTimeout:      100 * time.Millisecond,
		OperationTimeout: 100 * time.Millisecond,
	})
	if err == nil {
		_ = backend.Close()
		t.Fatal("New succeeded without a reachable etcd endpoint")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("New took %s; session setup ignored context cancellation", elapsed)
	}
}
