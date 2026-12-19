package extender

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func adminConfigStatus(t *testing.T, mux http.Handler, token, method string) int {
	t.Helper()
	req := httptest.NewRequest(method, "/admin/config", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code
}

func TestAdminAuthConfigReloadSwapsAtomicallyAndKeepsPreviousOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "admin-auth.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write admin auth config: %v", err)
		}
	}

	const legacyToken = "legacy-admin-token"
	write(`{"identities":[{"name":"ops-a","role":"operator","token":"ops-token-a"}]}`)
	reloader, err := newAdminAuthReloader(path, legacyToken, "")
	if err != nil {
		t.Fatalf("newAdminAuthReloader: %v", err)
	}
	handler := newTestHandler()
	mux := handler.adminMuxWithReloadableAuthConfig(reloader)

	if status := adminConfigStatus(t, mux, "ops-token-a", http.MethodGet); status != http.StatusOK {
		t.Fatalf("initial ops-token-a GET status = %d, want 200", status)
	}
	if status := adminConfigStatus(t, mux, legacyToken, http.MethodGet); status != http.StatusOK {
		t.Fatalf("initial legacy token GET status = %d, want 200", status)
	}
	if changed, err := reloader.reloadIfChanged(); err != nil || changed {
		t.Fatalf("unchanged reload = (%v, %v), want (false, nil)", changed, err)
	}

	write(`{"identities":[{"name":"ops-b","role":"operator","token":"ops-token-b"}]}`)
	if changed, err := reloader.reloadIfChanged(); err != nil || !changed {
		t.Fatalf("valid reload = (%v, %v), want (true, nil)", changed, err)
	}
	if status := adminConfigStatus(t, mux, "ops-token-a", http.MethodGet); status != http.StatusUnauthorized {
		t.Fatalf("old token after reload status = %d, want 401", status)
	}
	if status := adminConfigStatus(t, mux, "ops-token-b", http.MethodGet); status != http.StatusOK {
		t.Fatalf("new token after reload status = %d, want 200", status)
	}
	if status := adminConfigStatus(t, mux, legacyToken, http.MethodGet); status != http.StatusOK {
		t.Fatalf("legacy token after reload status = %d, want 200", status)
	}

	const badSecret = "reload-secret-token-should-not-leak-8f2a"
	write(`{"identities":[{"name":"ops-c","role":"superuser","token":"` + badSecret + `"}]}`)
	changed, err := reloader.reloadIfChanged()
	if err == nil || !changed {
		t.Fatalf("invalid reload = (%v, %v), want (true, error)", changed, err)
	}
	if strings.Contains(err.Error(), badSecret) {
		t.Fatalf("invalid reload error leaked token: %v", err)
	}
	if status := adminConfigStatus(t, mux, "ops-token-b", http.MethodGet); status != http.StatusOK {
		t.Fatalf("previous token after invalid reload status = %d, want 200", status)
	}
	if status := adminConfigStatus(t, mux, badSecret, http.MethodGet); status != http.StatusUnauthorized {
		t.Fatalf("invalid identity token status = %d, want 401", status)
	}

	// A reload whose identity collides with the fixed legacy token must fail
	// closed and retain the previous union.
	write(`{"identities":[{"name":"duplicate","role":"operator","token":"` + legacyToken + `"}]}`)
	if changed, err := reloader.reloadIfChanged(); err == nil || !changed {
		t.Fatalf("duplicate legacy-token reload = (%v, %v), want (true, error)", changed, err)
	}
	if status := adminConfigStatus(t, mux, "ops-token-b", http.MethodGet); status != http.StatusOK {
		t.Fatalf("previous token after duplicate-token reload status = %d, want 200", status)
	}
	if status := adminConfigStatus(t, mux, legacyToken, http.MethodGet); status != http.StatusOK {
		t.Fatalf("legacy token after duplicate-token reload status = %d, want 200", status)
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("remove admin auth config: %v", err)
	}
	if changed, err := reloader.reloadIfChanged(); err == nil || !changed {
		t.Fatalf("missing-file reload = (%v, %v), want (true, error)", changed, err)
	}
	if changed, err := reloader.reloadIfChanged(); err != nil || changed {
		t.Fatalf("repeated missing-file reload = (%v, %v), want (false, nil) without spamming", changed, err)
	}
	if status := adminConfigStatus(t, mux, "ops-token-b", http.MethodGet); status != http.StatusOK {
		t.Fatalf("previous token after missing file status = %d, want 200", status)
	}

	write(`{"identities":[{"name":"viewer-c","role":"viewer","token":"viewer-token-c"}]}`)
	if changed, err := reloader.reloadIfChanged(); err != nil || !changed {
		t.Fatalf("restored reload = (%v, %v), want (true, nil)", changed, err)
	}
	if status := adminConfigStatus(t, mux, "ops-token-b", http.MethodGet); status != http.StatusUnauthorized {
		t.Fatalf("old token after restored reload status = %d, want 401", status)
	}
	if status := adminConfigStatus(t, mux, "viewer-token-c", http.MethodGet); status != http.StatusOK {
		t.Fatalf("viewer token GET status = %d, want 200", status)
	}
	if status := adminConfigStatus(t, mux, "viewer-token-c", http.MethodPut); status != http.StatusForbidden {
		t.Fatalf("viewer token PUT status = %d, want 403", status)
	}
}

func TestWatchAdminAuthConfigReloadsOnChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin-auth.json")
	if err := os.WriteFile(path, []byte(`{"identities":[{"name":"ops-a","role":"operator","token":"ops-token-a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloader, err := newAdminAuthReloader(path, "", "")
	if err != nil {
		t.Fatalf("newAdminAuthReloader: %v", err)
	}
	mux := newTestHandler().adminMuxWithReloadableAuthConfig(reloader)
	if status := adminConfigStatus(t, mux, "ops-token-a", http.MethodGet); status != http.StatusOK {
		t.Fatalf("initial token status = %d, want 200", status)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchAdminAuthConfig(ctx, reloader, 10*time.Millisecond)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("watchAdminAuthConfig did not exit after cancellation")
		}
	}()

	if err := os.WriteFile(path, []byte(`{"identities":[{"name":"ops-b","role":"operator","token":"ops-token-b"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for adminConfigStatus(t, mux, "ops-token-b", http.MethodGet) != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("watcher did not apply the changed admin auth config")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status := adminConfigStatus(t, mux, "ops-token-a", http.MethodGet); status != http.StatusUnauthorized {
		t.Fatalf("old token after watcher reload status = %d, want 401", status)
	}
}

func TestAdminAuthConfigReloadConcurrentRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin-auth.json")
	if err := os.WriteFile(path, []byte(`{"identities":[{"name":"ops-a","role":"operator","token":"ops-token-a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloader, err := newAdminAuthReloader(path, "", "")
	if err != nil {
		t.Fatalf("newAdminAuthReloader: %v", err)
	}
	mux := newTestHandler().adminMuxWithReloadableAuthConfig(reloader)

	var wg sync.WaitGroup
	errs := make(chan string, 1)
	start := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 100; j++ {
				status := adminConfigStatus(t, mux, "ops-token-a", http.MethodGet)
				if status != http.StatusOK && status != http.StatusUnauthorized {
					select {
					case errs <- "unexpected token-a status":
					default:
					}
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		configs := []string{
			`{"identities":[{"name":"ops-a","role":"operator","token":"ops-token-a"}]}`,
			`{"identities":[{"name":"ops-b","role":"operator","token":"ops-token-b"}]}`,
		}
		for j := 0; j < 50; j++ {
			if err := os.WriteFile(path, []byte(configs[j%len(configs)]), 0o600); err == nil {
				_, _ = reloader.reloadIfChanged()
			}
		}
	}()
	close(start)
	wg.Wait()
	select {
	case msg := <-errs:
		t.Fatal(msg)
	default:
	}
}
