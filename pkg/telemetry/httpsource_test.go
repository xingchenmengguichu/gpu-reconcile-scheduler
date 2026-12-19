package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const httpDCGMFixture = `DCGM_FI_DEV_FB_TOTAL{gpu="0",node="node-a"} 8589934592
DCGM_FI_DEV_FB_FREE{gpu="0",node="node-a"} 4294967296
DCGM_FI_DEV_FB_USED{gpu="0",node="node-a"} 4294967296
`

func TestHTTPSourceFetch(t *testing.T) {
	var gotAuth, gotAccept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(httpDCGMFixture))
	}))
	defer server.Close()
	source, err := NewHTTPSource(HTTPSourceConfig{
		URL: server.URL + "/metrics?node=node-a", Node: "node-a", SliceCount: 4,
		Token: "test-token", NowMillis: 5_000, MaxBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	cards, snapshot, err := source.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if gotAuth != "Bearer test-token" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if !strings.Contains(gotAccept, "text/plain") {
		t.Fatalf("Accept = %q", gotAccept)
	}
	if len(cards) != 1 || cards[0].ID != "node-a/card-0" || cards[0].MeasuredFreeMiB != 4096 ||
		cards[0].MemoryMiB != 8192 || cards[0].UsedSlices != 0 || cards[0].Stale {
		t.Fatalf("cards = %+v", cards)
	}
	if snapshot.SampledAtMillis != 5_000 || len(snapshot.Cards) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestHTTPSourceBoundsAndErrors(t *testing.T) {
	t.Run("oversized", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		}))
		defer server.Close()
		source, err := NewHTTPSource(HTTPSourceConfig{URL: server.URL, Node: "node-a", SliceCount: 1, MaxBytes: 10})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := source.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("oversized error = %v", err)
		}
	})
	t.Run("status keeps secrets out of error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "secret-upstream-body", http.StatusInternalServerError)
		}))
		defer server.Close()
		source, err := NewHTTPSource(HTTPSourceConfig{
			URL: server.URL + "/metrics?token=query-secret", Node: "node-a", SliceCount: 1,
			Token: "bearer-secret",
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = source.Fetch(context.Background())
		if err == nil {
			t.Fatal("expected status error")
		}
		for _, secret := range []string{"bearer-secret", "query-secret", "secret-upstream-body"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked %q: %v", secret, err)
			}
		}
	})
	t.Run("redirect disabled", func(t *testing.T) {
		var followed bool
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			followed = true
			_, _ = w.Write([]byte(httpDCGMFixture))
		}))
		defer target.Close()
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer redirect.Close()
		source, err := NewHTTPSource(HTTPSourceConfig{URL: redirect.URL, Node: "node-a", SliceCount: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := source.Fetch(context.Background()); err == nil {
			t.Fatal("redirect was not rejected")
		}
		if followed {
			t.Fatal("redirect target was fetched")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(httpDCGMFixture))
		}))
		defer server.Close()
		source, err := NewHTTPSource(HTTPSourceConfig{
			URL: server.URL, Node: "node-a", SliceCount: 1,
			Client: &http.Client{Timeout: 20 * time.Millisecond},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := source.Fetch(context.Background()); err == nil {
			t.Fatal("timeout was not returned")
		}
	})
	t.Run("stale line timestamp", func(t *testing.T) {
		body := fmt.Sprintf("DCGM_FI_DEV_FB_TOTAL{gpu=\"0\",node=\"node-a\"} 8589934592 1000\nDCGM_FI_DEV_FB_FREE{gpu=\"0\",node=\"node-a\"} 4294967296 1000\nDCGM_FI_DEV_FB_USED{gpu=\"0\",node=\"node-a\"} 4294967296 1000\n")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		defer server.Close()
		source, err := NewHTTPSource(HTTPSourceConfig{
			URL: server.URL, Node: "node-a", SliceCount: 1,
			NowMillis: 100_000, MaxAgeMillis: 1_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		cards, _, err := source.Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cards) != 1 || !cards[0].Stale {
			t.Fatalf("stale line timestamp was not marked stale: %+v", cards)
		}
	})
}

func TestHTTPSourceConfigValidation(t *testing.T) {
	for _, cfg := range []HTTPSourceConfig{
		{URL: "http://user:pass@example.invalid", Node: "node-a", SliceCount: 1},
		{URL: "ftp://example.invalid", Node: "node-a", SliceCount: 1},
		{URL: "http://example.invalid/metrics#frag", Node: "node-a", SliceCount: 1},
		{URL: "http://example.invalid/metrics", Node: "", SliceCount: 1},
		{URL: "http://example.invalid/metrics", Node: "node/a", SliceCount: 1},
		{URL: "http://example.invalid/metrics", Node: "node-a", SliceCount: 0},
		{URL: "http://example.invalid/metrics", Node: "node-a", SliceCount: 1, Form: "bogus"},
		{URL: "http://example.invalid/metrics", Node: "node-a", SliceCount: 1, MaxBytes: -1},
	} {
		if _, err := NewHTTPSource(cfg); err == nil {
			t.Fatalf("invalid config accepted: %+v", cfg)
		}
	}
}

func TestProjectDeclaredUsesEffectiveCardAccounting(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, UsedSlices: 0, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096,
		MeasuredAtMillis: 1_000,
	}
	leases := []model.Lease{
		{
			ID: "lease-pending", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State: model.LeasePending, StartMillis: 1_100, Slices: 1, MemoryMiB: 2048,
		},
		{
			ID: "lease-old", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State: model.LeaseActive, StartMillis: 500, ActivationMillis: 500, Slices: 1, MemoryMiB: 4096,
		},
	}
	view, err := ProjectDeclared([]model.Card{card}, leases)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := view.Cards["card-a"]
	if !ok || entry.DeclaredFreeMiB == nil || entry.UsedSlices == nil {
		t.Fatalf("projected entry = %+v", view)
	}
	// Both live leases are commitments (2048+4096 MiB), so declared free is
	// bounded to 8192-6144=2048; committed slices cap used at 2.
	if *entry.DeclaredFreeMiB != 2048 || *entry.UsedSlices != 2 {
		t.Fatalf("projected declared=%d used=%d, want 2048/2", *entry.DeclaredFreeMiB, *entry.UsedSlices)
	}
	if _, err := ProjectDeclared([]model.Card{card}, []model.Lease{{
		ID: "lease-unknown", Placement: model.Placement{Node: "node-a", CardID: "card-missing"},
		State: model.LeaseActive, Slices: 1, MemoryMiB: 1024,
	}}); err == nil {
		t.Fatal("unknown lease card was silently dropped")
	}
}
