package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newLimitedTestHandler(t *testing.T, token string, callers []Caller, rateLimit RateLimit) (*Handler, *int64) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1500)
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             token,
		Callers:           callers,
		RateLimit:         rateLimit,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, &now
}

func doRateLimitRequest(t *testing.T, handler http.Handler, method, path string, body any, token string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request := httptest.NewRequest(method, path, reader)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if mutate != nil {
		mutate(request)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestRateLimitValidation(t *testing.T) {
	if (RateLimit{}).Enabled() {
		t.Fatal("zero RateLimit is enabled")
	}
	if err := (RateLimit{}).Validate(); err != nil {
		t.Fatalf("zero RateLimit validation = %v, want nil", err)
	}
	valid := []RateLimit{
		{PerSecond: 1, Burst: 1},
		{PerSecond: 0, Burst: 1},
		{PerSecond: 0.5, Burst: 2},
		{PerSecond: maxRateLimitPerSecond, Burst: maxRateLimitBurst},
	}
	for _, rateLimit := range valid {
		if !rateLimit.Enabled() {
			t.Fatalf("RateLimit %+v is not enabled", rateLimit)
		}
		if err := rateLimit.Validate(); err != nil {
			t.Fatalf("RateLimit %+v validation = %v, want nil", rateLimit, err)
		}
	}
	invalid := map[string]RateLimit{
		"nan per second":      {PerSecond: math.NaN(), Burst: 1},
		"positive infinity":   {PerSecond: math.Inf(1), Burst: 1},
		"negative infinity":   {PerSecond: math.Inf(-1), Burst: 1},
		"negative per second": {PerSecond: -1, Burst: 1},
		"oversized rate":      {PerSecond: maxRateLimitPerSecond * 2, Burst: 1},
		"zero burst":          {PerSecond: 1},
		"negative burst":      {Burst: -1},
		"oversized burst":     {PerSecond: 1, Burst: maxRateLimitBurst + 1},
	}
	for name, rateLimit := range invalid {
		if !rateLimit.Enabled() {
			t.Fatalf("%s: RateLimit %+v is not enabled", name, rateLimit)
		}
		if err := rateLimit.Validate(); err == nil {
			t.Fatalf("%s: RateLimit %+v validation accepted invalid configuration", name, rateLimit)
		}
	}
}

func TestTokenBucketBurstRefillAndZeroRefill(t *testing.T) {
	t.Run("burst and refill", func(t *testing.T) {
		bucket := newTokenBucket(4, 2)
		for attempt := 0; attempt < 2; attempt++ {
			if allowed, retryAfter := bucket.allow(1000); !allowed || retryAfter != 0 {
				t.Fatalf("burst attempt %d = (%v, %d), want (true, 0)", attempt, allowed, retryAfter)
			}
		}
		if allowed, retryAfter := bucket.allow(1000); allowed || retryAfter != 1 {
			t.Fatalf("exhausted bucket = (%v, %d), want (false, 1)", allowed, retryAfter)
		}
		if allowed, _ := bucket.allow(1250); !allowed {
			t.Fatal("bucket did not refill one token after 250ms at 4/s")
		}
		if allowed, _ := bucket.allow(1250); allowed {
			t.Fatal("bucket refilled more than one token at 1250ms")
		}
		if allowed, _ := bucket.allow(1500); !allowed {
			t.Fatal("bucket did not refill after another 250ms")
		}
	})
	t.Run("zero refill", func(t *testing.T) {
		bucket := newTokenBucket(0, 2)
		for attempt := 0; attempt < 2; attempt++ {
			if allowed, _ := bucket.allow(1000); !allowed {
				t.Fatalf("burst attempt %d was rejected", attempt)
			}
		}
		if allowed, retryAfter := bucket.allow(1000); allowed || retryAfter != 1 {
			t.Fatalf("exhausted burst-only bucket = (%v, %d), want (false, 1)", allowed, retryAfter)
		}
		if allowed, retryAfter := bucket.allow(1_000_000); allowed || retryAfter != 1 {
			t.Fatalf("burst-only bucket refilled over time: (%v, %d)", allowed, retryAfter)
		}
	})
	t.Run("retry after whole seconds", func(t *testing.T) {
		bucket := newTokenBucket(0.5, 1)
		if allowed, _ := bucket.allow(1000); !allowed {
			t.Fatal("initial token was rejected")
		}
		if allowed, retryAfter := bucket.allow(1000); allowed || retryAfter != 2 {
			t.Fatalf("slow refill = (%v, %d), want (false, 2)", allowed, retryAfter)
		}
	})
}

func TestTokenBucketBackwardsClockAddsNoTokens(t *testing.T) {
	bucket := newTokenBucket(1, 1)
	if allowed, _ := bucket.allow(1000); !allowed {
		t.Fatal("initial token was rejected")
	}
	for _, now := range []int64{500, 0, 1000, 0, 1000} {
		if allowed, retryAfter := bucket.allow(now); allowed || retryAfter < 1 {
			t.Fatalf("backwards clock at %d = (%v, %d), want rejected with Retry-After", now, allowed, retryAfter)
		}
	}
	if allowed, _ := bucket.allow(1500); allowed {
		t.Fatal("backwards clock oscillation refilled a partial token too early")
	}
	if allowed, _ := bucket.allow(2000); !allowed {
		t.Fatal("bucket did not refill after the clock advanced one second past the last refill")
	}
}

func TestTokenBucketLargeValues(t *testing.T) {
	bucket := newTokenBucket(maxRateLimitPerSecond, 2)
	for attempt := 0; attempt < 2; attempt++ {
		if allowed, _ := bucket.allow(math.MaxInt64); !allowed {
			t.Fatalf("large clock burst attempt %d was rejected", attempt)
		}
	}
	if allowed, retryAfter := bucket.allow(math.MaxInt64); allowed || retryAfter < 1 {
		t.Fatalf("large clock exhausted bucket = (%v, %d), want rejected with Retry-After", allowed, retryAfter)
	}
	tiny := newTokenBucket(math.SmallestNonzeroFloat64, 1)
	if allowed, _ := tiny.allow(1000); !allowed {
		t.Fatal("tiny refill rate initial token was rejected")
	}
	if allowed, retryAfter := tiny.allow(1000); allowed || retryAfter != maxRetryAfterSeconds {
		t.Fatalf("tiny refill rate retry = (%v, %d), want (false, %d)", allowed, retryAfter, maxRetryAfterSeconds)
	}
}

func TestRateLimiterBoundedBuckets(t *testing.T) {
	limiter := newRateLimiter(RateLimit{PerSecond: 1, Burst: 1}, []string{"scheduler-a", "scheduler-b"})
	if len(limiter.buckets) != 3 {
		t.Fatalf("bucket count = %d, want 3", len(limiter.buckets))
	}
	for _, name := range []string{"default", "scheduler-a", "scheduler-b"} {
		if limiter.buckets[name] == nil {
			t.Fatalf("bucket %q was not preallocated", name)
		}
	}
	if allowed, retryAfter := limiter.allow("unknown-caller", 1000); allowed || retryAfter < 1 {
		t.Fatalf("unknown caller = (%v, %d), want rejected", allowed, retryAfter)
	}
	if len(limiter.buckets) != 3 {
		t.Fatalf("unknown caller changed bucket count to %d", len(limiter.buckets))
	}
}

func TestRateLimitPerCallerIsolationIgnoresSpoofableHeaders(t *testing.T) {
	handler, now := newLimitedTestHandler(t, "", []Caller{
		{Name: "scheduler-a", Token: "token-a"},
		{Name: "scheduler-b", Token: "token-b"},
	}, RateLimit{PerSecond: 2, Burst: 2})
	mux := handler.Mux()
	if len(handler.rateLimiter.buckets) != 3 {
		t.Fatalf("bucket count = %d, want default plus two callers", len(handler.rateLimiter.buckets))
	}

	spoof := func(remote, forwardedFor, forwardedHost, extra string) func(*http.Request) {
		return func(request *http.Request) {
			request.RemoteAddr = remote
			request.Header.Set("X-Forwarded-For", forwardedFor)
			request.Header.Set("X-Forwarded-Host", forwardedHost)
			request.Header.Set("X-Caller", extra)
		}
	}
	first := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-a", spoof("198.51.100.1:1111", "198.51.100.1", "a.example", "one"))
	if first.Code != http.StatusOK || first.Header().Get("Retry-After") != "" {
		t.Fatalf("first caller-a status = %d Retry-After=%q, want 200 without Retry-After", first.Code, first.Header().Get("Retry-After"))
	}
	second := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-a", spoof("203.0.113.9:2222", "203.0.113.9", "b.example", "two"))
	if second.Code != http.StatusOK {
		t.Fatalf("second caller-a status = %d, want 200", second.Code)
	}
	third := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-a", spoof("198.51.100.7:3333", "198.51.100.7", "c.example", "three"))
	if third.Code != http.StatusTooManyRequests {
		t.Fatalf("third caller-a status = %d, want 429", third.Code)
	}
	if retryAfter, err := strconv.Atoi(third.Header().Get("Retry-After")); err != nil || retryAfter < 1 {
		t.Fatalf("caller-a Retry-After = %q, want integer >= 1", third.Header().Get("Retry-After"))
	}
	if strings.Contains(third.Body.String(), "scheduler-a") || strings.Contains(third.Body.String(), "token-a") {
		t.Fatalf("rate limit response leaked identity or token: %s", third.Body.String())
	}

	for attempt := 0; attempt < 2; attempt++ {
		rec := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-b", spoof("192.0.2.20:4444", "192.0.2.20", "d.example", "other"))
		if rec.Code != http.StatusOK {
			t.Fatalf("caller-b attempt %d status = %d, want 200", attempt, rec.Code)
		}
	}
	if rec := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-b", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("caller-b exhausted status = %d, want 429", rec.Code)
	}

	*now += 500
	if rec := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-a", nil); rec.Code != http.StatusOK {
		t.Fatalf("caller-a after refill status = %d, want 200", rec.Code)
	}
	if rec := doRateLimitRequest(t, mux, http.MethodGet, "/status", nil, "token-a", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("caller-a after refill second status = %d, want 429", rec.Code)
	}
}

func TestRateLimitSharedTokenUsesDefaultBucket(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{PerSecond: 1, Burst: 1})
	mux := handler.Mux()
	if len(handler.rateLimiter.buckets) != 1 || handler.rateLimiter.buckets["default"] == nil {
		t.Fatalf("shared token buckets = %+v, want only default", handler.rateLimiter.buckets)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-token"); rec.Code != http.StatusOK {
		t.Fatalf("first shared-token status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "shared-token"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second shared-token live-leases = %d, want 429", rec.Code)
	}
}

func TestRateLimitUnauthorizedRequestsDoNotConsumeBuckets(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "", []Caller{{Name: "scheduler-a", Token: "token-a"}}, RateLimit{PerSecond: 1, Burst: 1})
	mux := handler.Mux()
	for _, token := range []string{"", "token-wrong", "scheduler-a"} {
		if rec := doJSON(t, mux, http.MethodGet, "/status", nil, token); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized token %q status = %d, want 401", token, rec.Code)
		}
		if rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, token); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized live-leases token %q status = %d, want 401", token, rec.Code)
		}
	}
	if len(handler.rateLimiter.buckets) != 2 {
		t.Fatalf("bucket count after unauthorized requests = %d, want 2", len(handler.rateLimiter.buckets))
	}
	if _, exists := handler.rateLimiter.buckets["token-wrong"]; exists {
		t.Fatal("unauthorized request created a bucket for the raw bearer token")
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "token-a"); rec.Code != http.StatusOK {
		t.Fatalf("authenticated status after unauthorized requests = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "token-a"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second authenticated status = %d, want 429", rec.Code)
	}
}

func TestRateLimitResponseShapeAndRetryAfter(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-secret", nil, RateLimit{PerSecond: 0.5, Burst: 1})
	mux := handler.Mux()
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-secret"); rec.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-secret")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("limited status = %d, want 429, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q, want 2", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode rate limit response: %v (body %s)", err, rec.Body.String())
	}
	if ErrorCodeRateLimited != "rate_limited" {
		t.Fatalf("rate limit error code constant = %q, want rate_limited", ErrorCodeRateLimited)
	}
	if body.Code != "rate_limited" {
		t.Fatalf("rate limit code = %q, want rate_limited", body.Code)
	}
	if body.Error != "rate limit exceeded" {
		t.Fatalf("rate limit error = %q, want rate limit exceeded", body.Error)
	}
	if strings.Contains(rec.Body.String(), "shared-secret") || strings.Contains(rec.Body.String(), "default") {
		t.Fatalf("rate limit response leaked identity or credential: %s", rec.Body.String())
	}
}

func TestRateLimitAppliesToAllAuthenticatedRoutes(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		path       string
		methodName string
		body       any
	}{
		{name: "admit", method: http.MethodPost, path: "/admit", methodName: "admit", body: AdmitRequest{}},
		{name: "reserve", method: http.MethodPost, path: "/reserve", methodName: "reserve", body: AdmitRequest{}},
		{name: "complete", method: http.MethodPost, path: "/complete", methodName: "complete", body: LeaseIDRequest{}},
		{name: "abort", method: http.MethodPost, path: "/abort", methodName: "abort", body: LeaseIDRequest{}},
		{name: "activate", method: http.MethodPost, path: "/activate", methodName: "activate", body: LeaseIDRequest{}},
		{name: "unreserve", method: http.MethodPost, path: "/unreserve", methodName: "unreserve", body: LeaseIDRequest{}},
		{name: "heartbeat", method: http.MethodPost, path: "/heartbeat", methodName: "heartbeat", body: LeaseIDRequest{}},
		{name: "status", method: http.MethodGet, path: "/status", methodName: "status"},
		{name: "live leases", method: http.MethodGet, path: "/live-leases", methodName: "live-leases"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{PerSecond: 1, Burst: 1})
			mux := handler.Mux()
			first := doRateLimitRequest(t, mux, tc.method, tc.path, tc.body, "shared-token", nil)
			if first.Code == http.StatusTooManyRequests {
				t.Fatalf("first authenticated request was rate limited: %s", first.Body.String())
			}
			second := doRateLimitRequest(t, mux, tc.method, tc.path, tc.body, "shared-token", nil)
			if second.Code != http.StatusTooManyRequests {
				t.Fatalf("second authenticated request status = %d, want 429, body = %s", second.Code, second.Body.String())
			}
			metricsBody := doJSON(t, mux, http.MethodGet, "/metrics", nil, "").Body.String()
			want := `admission_rate_limited_total{method="` + tc.methodName + `"} 1`
			if !strings.Contains(metricsBody, want) {
				t.Fatalf("metrics missing %q:\n%s", want, metricsBody)
			}
		})
	}
}

func TestRateLimitMetricsLabels(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{PerSecond: 1, Burst: 1})
	mux := handler.Mux()
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-token"); rec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-token"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "shared-token"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("limited live-leases = %d, want 429", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", nil, "shared-token"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("limited admit = %d, want 429", rec.Code)
	}
	metricsRec := doJSON(t, mux, http.MethodGet, "/metrics", nil, "")
	if metricsRec.Code != http.StatusOK {
		t.Fatalf("metrics code = %d, body = %s", metricsRec.Code, metricsRec.Body.String())
	}
	body := metricsRec.Body.String()
	for _, want := range []string{
		`admission_rate_limited_total{method="status"} 1`,
		`admission_rate_limited_total{method="live-leases"} 1`,
		`admission_rate_limited_total{method="admit"} 1`,
		`admission_errors_total{code="rate_limited",method="status"} 1`,
		`admission_errors_total{code="rate_limited",method="live-leases"} 1`,
		`admission_errors_total{code="rate_limited",method="admit"} 1`,
		`admission_requests_total{method="status"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestRateLimitExemptsHealthReadinessAndMetrics(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{PerSecond: 1, Burst: 1})
	mux := handler.Mux()
	for iteration := 0; iteration < 5; iteration++ {
		for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
			rec := doRateLimitRequest(t, mux, http.MethodGet, path, nil, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s iteration %d code = %d, want 200", path, iteration, rec.Code)
			}
			if got := rec.Header().Get("Retry-After"); got != "" {
				t.Fatalf("%s iteration %d Retry-After = %q, want empty", path, iteration, got)
			}
		}
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-token"); rec.Code != http.StatusOK {
		t.Fatalf("authenticated status after exempt probes = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, "shared-token"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second authenticated status = %d, want 429", rec.Code)
	}
}

func TestRateLimitZeroValuesDisabled(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{})
	if handler.rateLimiter != nil {
		t.Fatal("zero RateLimit created a limiter")
	}
	mux := handler.Mux()
	for iteration := 0; iteration < 10; iteration++ {
		for _, path := range []string{"/status", "/live-leases"} {
			rec := doJSON(t, mux, http.MethodGet, path, nil, "shared-token")
			if rec.Code != http.StatusOK {
				t.Fatalf("%s iteration %d code = %d, want 200", path, iteration, rec.Code)
			}
			if got := rec.Header().Get("Retry-After"); got != "" {
				t.Fatalf("%s iteration %d Retry-After = %q, want empty", path, iteration, got)
			}
		}
	}
	if body := doJSON(t, mux, http.MethodGet, "/metrics", nil, "").Body.String(); strings.Contains(body, "admission_rate_limited_total") {
		t.Fatalf("disabled rate limit published rate-limited metric:\n%s", body)
	}
}

func TestRateLimitHandlerValidationAndStartup(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	invalid := []struct {
		name      string
		rateLimit RateLimit
		token     string
	}{
		{name: "nan per second", rateLimit: RateLimit{PerSecond: math.NaN(), Burst: 1}, token: "secret"},
		{name: "positive infinity", rateLimit: RateLimit{PerSecond: math.Inf(1), Burst: 1}, token: "secret"},
		{name: "negative infinity", rateLimit: RateLimit{PerSecond: math.Inf(-1), Burst: 1}, token: "secret"},
		{name: "negative per second", rateLimit: RateLimit{PerSecond: -1, Burst: 1}, token: "secret"},
		{name: "oversized per second", rateLimit: RateLimit{PerSecond: maxRateLimitPerSecond * 2, Burst: 1}, token: "secret"},
		{name: "zero burst", rateLimit: RateLimit{PerSecond: 1}, token: "secret"},
		{name: "negative burst", rateLimit: RateLimit{Burst: -1}, token: "secret"},
		{name: "oversized burst", rateLimit: RateLimit{PerSecond: 1, Burst: maxRateLimitBurst + 1}, token: "secret"},
		{name: "missing authentication", rateLimit: RateLimit{PerSecond: 1, Burst: 1}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewHandler(Config{
				Store: store, AllowRequestCards: true, Token: tc.token, RateLimit: tc.rateLimit,
			}); err == nil {
				t.Fatal("NewHandler accepted invalid or unauthenticated rate limit configuration")
			}
		})
	}
	if _, err := NewHandler(Config{
		Store: store, AllowRequestCards: true, Token: "secret",
		RateLimit: RateLimit{PerSecond: 1, Burst: 1},
	}); err != nil {
		t.Fatalf("NewHandler rejected token-auth rate limit: %v", err)
	}
	if _, err := NewHandler(Config{
		Store: store, AllowRequestCards: true, Callers: []Caller{{Name: "scheduler-a", Token: "token-a"}},
		RateLimit: RateLimit{PerSecond: 1, Burst: 1},
	}); err != nil {
		t.Fatalf("NewHandler rejected caller-auth rate limit: %v", err)
	}
	if _, err := NewHandler(Config{
		Store: store, AllowRequestCards: true,
		RateLimit: RateLimit{},
	}); err != nil {
		t.Fatalf("NewHandler rejected disabled open-mode rate limit: %v", err)
	}

	opts := ServerOptions{
		Store:             store,
		AllowRequestCards: true,
		Interval:          time.Second,
		RateLimit:         RateLimit{PerSecond: 1, Burst: 1},
	}
	err = Run(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("Run without authentication error = %v, want rate limit authentication error", err)
	}
	opts.Token = "secret"
	if err := opts.validate(); err != nil {
		t.Fatalf("ServerOptions validate with token auth: %v", err)
	}
	opts.Token = ""
	opts.Callers = []Caller{{Name: "scheduler-a", Token: "token-a"}}
	if err := opts.validate(); err != nil {
		t.Fatalf("ServerOptions validate with caller auth: %v", err)
	}
	opts.Callers = nil
	opts.RateLimit = RateLimit{PerSecond: math.NaN(), Burst: 1}
	if err := opts.validate(); err == nil {
		t.Fatal("ServerOptions validate accepted NaN rate limit")
	}
}

func TestRateLimitConcurrentRequests(t *testing.T) {
	handler, _ := newLimitedTestHandler(t, "shared-token", nil, RateLimit{PerSecond: 1, Burst: 5})
	mux := handler.Mux()
	const total = 40
	var allowed atomic.Int64
	var limited atomic.Int64
	var other atomic.Int64
	var group sync.WaitGroup
	for iteration := 0; iteration < total; iteration++ {
		group.Add(1)
		go func() {
			defer group.Done()
			request := httptest.NewRequest(http.MethodGet, "/status", nil)
			request.Header.Set("Authorization", "Bearer shared-token")
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, request)
			switch recorder.Code {
			case http.StatusOK:
				allowed.Add(1)
			case http.StatusTooManyRequests:
				limited.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	group.Wait()
	if other.Load() != 0 {
		t.Fatalf("concurrent requests returned %d unexpected statuses", other.Load())
	}
	if allowed.Load() != 5 {
		t.Fatalf("concurrent allowed = %d, want exactly burst 5", allowed.Load())
	}
	if limited.Load() != total-5 {
		t.Fatalf("concurrent limited = %d, want %d", limited.Load(), total-5)
	}
}
