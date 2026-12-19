package etcd

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func splitEnvEndpoints(raw string) []string {
	var endpoints []string
	for _, endpoint := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(endpoint); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	return endpoints
}

func randomToken(t *testing.T) string {
	t.Helper()
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate test token: %v", err)
	}
	return hex.EncodeToString(buf[:])
}

// TestBackendAuthACLAgainstRealEtcd runs only against an auth-enabled local
// etcd supplied by the operator. Root credentials and temporary user/role
// credentials come from the environment at runtime; nothing is committed.
func TestBackendAuthACLAgainstRealEtcd(t *testing.T) {
	endpoints := splitEnvEndpoints(os.Getenv("ETCD_AUTH_ENDPOINT"))
	if len(endpoints) == 0 {
		t.Skip("ETCD_AUTH_ENDPOINT is not set; skipping auth/ACL real etcd test")
	}
	rootUser := strings.TrimSpace(os.Getenv("ETCD_AUTH_ROOT_USER"))
	rootPassword := os.Getenv("ETCD_AUTH_ROOT_PASSWORD")
	if rootUser == "" || rootPassword == "" {
		t.Skip("ETCD_AUTH_ROOT_USER/ETCD_AUTH_ROOT_PASSWORD are not set; skipping auth/ACL real etcd test")
	}

	admin, err := clientv3.New(clientv3.Config{
		Endpoints: endpoints, Username: rootUser, Password: rootPassword, DialTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("admin auth etcd client: %v", err)
	}
	statusCtx, statusCancel := context.WithTimeout(context.Background(), 5*time.Second)
	status, err := admin.AuthStatus(statusCtx)
	statusCancel()
	if err != nil {
		_ = admin.Close()
		t.Fatalf("auth status: %v", err)
	}
	if !status.Enabled {
		_ = admin.Close()
		t.Skip("ETCD_AUTH_ENDPOINT does not have auth enabled; skipping auth/ACL test")
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	prefix := "auth-acl-" + suffix
	user := "u" + suffix
	role := "r" + suffix
	password := randomToken(t)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = admin.Delete(ctx, prefix+"/", clientv3.WithPrefix())
		_, _ = admin.UserDelete(ctx, user)
		_, _ = admin.RoleDelete(ctx, role)
		_ = admin.Close()
	})

	setupCtx, setupCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer setupCancel()
	if _, err := admin.RoleAdd(setupCtx, role); err != nil {
		t.Fatalf("add test role: %v", err)
	}
	if _, err := admin.RoleGrantPermission(setupCtx, role, prefix+"/", clientv3.GetPrefixRangeEnd(prefix+"/"), clientv3.PermissionType(clientv3.PermReadWrite)); err != nil {
		t.Fatalf("grant test role prefix: %v", err)
	}
	if _, err := admin.UserAdd(setupCtx, user, password); err != nil {
		t.Fatalf("add test user: %v", err)
	}
	if _, err := admin.UserGrantRole(setupCtx, user, role); err != nil {
		t.Fatalf("grant test role to user: %v", err)
	}

	cfg := func(holder, userPrefix string) Config {
		return Config{
			Endpoints: endpoints, Prefix: userPrefix, Holder: holder, Authority: AuthorityServe,
			TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
			Username: user, Password: password,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	authorized, err := New(ctx, cfg("auth-a", prefix))
	if err != nil {
		t.Fatalf("authorized backend: %v", err)
	}
	defer func() { _ = authorized.Close() }()
	if authorized.Term() != 1 {
		t.Fatalf("authorized term = %d, want 1", authorized.Term())
	}
	store, err := lease.OpenStoreWithBackend(authorized)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend authorized: %v", err)
	}
	card := model.Card{ID: "gpu-auth", Node: "node-a", SliceCount: 1, MemoryMiB: 1024, MeasuredFreeMiB: 1024, DeclaredFreeMiB: 1024}
	placement := model.Placement{CardID: "gpu-auth", Node: "node-a"}
	if _, _, err := store.AdmitWithOptions(model.Pod{ID: "pod-auth", Slices: 1, MemoryMiB: 512}, placement, card, 1000, lease.CreateOptions{RequestID: "auth-1"}); err != nil {
		t.Fatalf("authorized admit: %v", err)
	}
	_ = authorized.Close()

	// No credentials must fail against an auth-enabled endpoint.
	noCredCtx, noCredCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer noCredCancel()
	if b, err := New(noCredCtx, Config{
		Endpoints: endpoints, Prefix: "auth-nocred-" + suffix, Holder: "nocred", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
	}); err == nil {
		_ = b.Close()
		t.Fatal("backend without credentials was accepted by auth-enabled etcd")
	}

	// Wrong password must fail closed.
	wrongCtx, wrongCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wrongCancel()
	if b, err := New(wrongCtx, Config{
		Endpoints: endpoints, Prefix: "auth-wrong-" + suffix, Holder: "wrong", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
		Username: user, Password: password + "-wrong",
	}); err == nil {
		_ = b.Close()
		t.Fatal("backend with wrong password was accepted by auth-enabled etcd")
	}

	// The restricted user cannot bind authority on a prefix outside its ACL.
	outsideCtx, outsideCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer outsideCancel()
	if b, err := New(outsideCtx, cfg("outside", "auth-outside-"+suffix)); err == nil {
		_ = b.Close()
		t.Fatal("backend outside its ACL prefix was accepted")
	}
}

// TestBackendTLSConfigAgainstRealEtcd runs only against a TLS-enabled local
// etcd endpoint supplied by the operator. Certificate paths are local and
// never committed.
func TestBackendTLSConfigAgainstRealEtcd(t *testing.T) {
	endpoints := splitEnvEndpoints(os.Getenv("ETCD_TLS_ENDPOINT"))
	if len(endpoints) == 0 {
		t.Skip("ETCD_TLS_ENDPOINT is not set; skipping TLS real etcd test")
	}
	plainEndpoints := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if !strings.HasPrefix(endpoint, "https://") {
			t.Fatalf("ETCD_TLS_ENDPOINT endpoint %q must use https://", endpoint)
		}
		plainEndpoints = append(plainEndpoints, "http://"+strings.TrimPrefix(endpoint, "https://"))
	}
	caFile := os.Getenv("ETCD_TLS_CA")
	certFile := os.Getenv("ETCD_TLS_CERT")
	keyFile := os.Getenv("ETCD_TLS_KEY")
	if caFile == "" || certFile == "" || keyFile == "" {
		t.Skip("ETCD_TLS_CA/ETCD_TLS_CERT/ETCD_TLS_KEY are not set; skipping TLS real etcd test")
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatalf("read TLS CA: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("TLS CA file contains no certificates")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatalf("load TLS client keypair: %v", err)
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool, Certificates: []tls.Certificate{pair}}

	prefix := fmt.Sprintf("lease-tls-%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := New(ctx, Config{
		Endpoints: endpoints, Prefix: prefix, Holder: "tls-a", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second, TLS: tlsConfig,
	})
	if err != nil {
		t.Fatalf("TLS backend: %v", err)
	}
	defer func() { _ = b.Close() }()
	store, err := lease.OpenStoreWithBackend(b)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend TLS: %v", err)
	}
	card := model.Card{ID: "gpu-tls", Node: "node-a", SliceCount: 1, MemoryMiB: 1024, MeasuredFreeMiB: 1024, DeclaredFreeMiB: 1024}
	if _, _, err := store.AdmitWithOptions(model.Pod{ID: "pod-tls", Slices: 1, MemoryMiB: 512}, model.Placement{CardID: "gpu-tls", Node: "node-a"}, card, 1000, lease.CreateOptions{}); err != nil {
		t.Fatalf("TLS admit: %v", err)
	}

	plainCtx, plainCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer plainCancel()
	if plain, err := New(plainCtx, Config{
		Endpoints: plainEndpoints, Prefix: "lease-tls-plain-" + fmt.Sprintf("%d", time.Now().UnixNano()), Holder: "plain", Authority: AuthorityServe,
		TTL: 2 * time.Second, DialTimeout: 2 * time.Second, OperationTimeout: 2 * time.Second,
	}); err == nil {
		_ = plain.Close()
		t.Fatal("backend without TLS was accepted by TLS-required etcd")
	}
}
