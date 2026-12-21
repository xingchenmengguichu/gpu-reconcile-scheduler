package admission

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

const (
	maxRateLimitPerSecond = 1e9
	maxRateLimitBurst     = 1_000_000_000
	maxRetryAfterSeconds  = 1<<31 - 1
)

// ErrorCodeRateLimited is the ErrorResponse code returned when an
// authenticated caller exceeds the configured admission rate limit.
const ErrorCodeRateLimited = "rate_limited"

// RateLimit configures opt-in, per-credential, in-memory token-bucket rate
// limiting for authenticated admission API requests. Zero values disable rate
// limiting. Rate limits are process-local and reset on restart; in etcd mode
// each replica enforces its own limit.
type RateLimit struct {
	// PerSecond is the continuous token refill rate per credential. Zero with a
	// positive Burst allows only the initial burst and no further refill.
	PerSecond float64
	// Burst is the token bucket capacity and initial token count.
	Burst int
}

// Enabled reports whether rate limiting is configured.
func (r RateLimit) Enabled() bool {
	return r.PerSecond != 0 || r.Burst != 0
}

// Validate checks rate limit bounds. Zero values are valid and disabled.
func (r RateLimit) Validate() error {
	if !r.Enabled() {
		return nil
	}
	if math.IsNaN(r.PerSecond) || math.IsInf(r.PerSecond, 0) || r.PerSecond < 0 {
		return fmt.Errorf("admission: rate limit per-second must be finite and >= 0")
	}
	if r.PerSecond > maxRateLimitPerSecond {
		return fmt.Errorf("admission: rate limit per-second must be <= %g", maxRateLimitPerSecond)
	}
	if r.Burst <= 0 {
		return fmt.Errorf("admission: rate limit burst must be > 0 when enabled")
	}
	if r.Burst > maxRateLimitBurst {
		return fmt.Errorf("admission: rate limit burst must be <= %d", maxRateLimitBurst)
	}
	return nil
}

func validateRateLimitAuth(rateLimit RateLimit, token string, callers []Caller) error {
	if err := rateLimit.Validate(); err != nil {
		return err
	}
	if rateLimit.Enabled() && token == "" && len(callers) == 0 {
		return fmt.Errorf("admission: rate limit requires bearer token or caller authentication")
	}
	return nil
}

type tokenBucket struct {
	mu         sync.Mutex
	perSecond  float64
	burst      float64
	tokens     float64
	lastMillis int64
}

func newTokenBucket(perSecond float64, burst int) *tokenBucket {
	return &tokenBucket{
		perSecond: perSecond,
		burst:     float64(burst),
		tokens:    float64(burst),
	}
}

// allow consumes one token when available and otherwise returns the
// Retry-After delay in whole seconds. A backwards clock never adds tokens or
// moves the last refill timestamp backwards.
func (b *tokenBucket) allow(nowMillis int64) (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if nowMillis > b.lastMillis {
		elapsedMillis := nowMillis - b.lastMillis
		b.tokens = math.Min(b.burst, b.tokens+float64(elapsedMillis)*b.perSecond/1000)
		b.lastMillis = nowMillis
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, retryAfterSeconds(b.tokens, b.perSecond)
}

func retryAfterSeconds(tokens, perSecond float64) int {
	if perSecond <= 0 {
		return 1
	}
	waitSeconds := (1 - tokens) / perSecond
	if math.IsNaN(waitSeconds) || waitSeconds <= 0 {
		return 1
	}
	if math.IsInf(waitSeconds, 1) || waitSeconds >= float64(maxRetryAfterSeconds) {
		return maxRetryAfterSeconds
	}
	seconds := int(math.Ceil(waitSeconds))
	if seconds < 1 {
		return 1
	}
	return seconds
}

// rateLimiter keeps one fixed bucket per configured credential name plus the
// shared-token compatibility identity. Buckets are never created on request.
type rateLimiter struct {
	buckets map[string]*tokenBucket
}

func newRateLimiter(rateLimit RateLimit, callerNames []string) *rateLimiter {
	limiter := &rateLimiter{buckets: make(map[string]*tokenBucket, len(callerNames)+1)}
	limiter.buckets["default"] = newTokenBucket(rateLimit.PerSecond, rateLimit.Burst)
	for _, name := range callerNames {
		if name == "" || name == "default" {
			continue
		}
		if _, exists := limiter.buckets[name]; exists {
			continue
		}
		limiter.buckets[name] = newTokenBucket(rateLimit.PerSecond, rateLimit.Burst)
	}
	return limiter
}

func (l *rateLimiter) allow(name string, nowMillis int64) (bool, int) {
	if l == nil {
		return true, 0
	}
	bucket, ok := l.buckets[name]
	if !ok {
		return false, 1
	}
	return bucket.allow(nowMillis)
}

func (h *Handler) rateLimit(method string, next http.HandlerFunc) http.HandlerFunc {
	if h.rateLimiter == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		identity := identityFrom(r)
		allowed, retryAfter := h.rateLimiter.allow(identity.Name, h.now())
		if allowed {
			next(w, r)
			return
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		h.registry.Add("admission_rate_limited_total", metrics.Labels{"method": method}, 1)
		writeJSON(w, http.StatusTooManyRequests, ErrorResponse{
			Error: "rate limit exceeded",
			Code:  ErrorCodeRateLimited,
		})
	}
}
