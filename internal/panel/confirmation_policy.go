package panel

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ConfirmationAuthModeRBAC requires the local RBAC file for confirmation.
	ConfirmationAuthModeRBAC = "rbac"
	// ConfirmationAuthModeLoopbackDev allows the legacy operator identity only
	// on an explicitly selected loopback development listener.
	ConfirmationAuthModeLoopbackDev = "loopback-dev"
	// ConfirmationAuthModeProxy accepts identity headers only from a loopback
	// reverse proxy that strips client-supplied headers.
	ConfirmationAuthModeProxy = "proxy"

	defaultConfirmationRateLimit  = 10
	defaultConfirmationRateWindow = time.Minute
	maxConfirmationRateKeys       = 1024
	proxyUserHeader               = "X-Panel-User"
	proxyRoleHeader               = "X-Panel-Role"
)

func normalizeConfirmationAuthMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return ConfirmationAuthModeRBAC, nil
	}
	switch mode {
	case ConfirmationAuthModeRBAC, ConfirmationAuthModeLoopbackDev, ConfirmationAuthModeProxy:
		return mode, nil
	default:
		return "", fmt.Errorf("confirmation auth mode must be rbac, loopback-dev, or proxy")
	}
}

// IsLoopbackHost reports whether host names the loopback interface, including
// the explicit "localhost" name. An empty host means all interfaces and is not
// loopback.
func IsLoopbackHost(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func requestClientHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// proxyIdentity trusts identity headers only when the immediate peer is a
// loopback reverse proxy. The proxy is responsible for stripping any
// client-supplied headers and authenticating the user.
func (s *Server) proxyIdentity(r *http.Request) (Identity, bool) {
	if r == nil || !IsLoopbackHost(requestClientHost(r)) {
		return Identity{}, false
	}
	name := strings.TrimSpace(r.Header.Get(proxyUserHeader))
	if name == "" || len(name) > 128 || strings.ContainsAny(name, "\x00\r\n:") {
		return Identity{}, false
	}
	role := Role(strings.ToLower(strings.TrimSpace(r.Header.Get(proxyRoleHeader))))
	if role != RoleViewer && role != RoleOperator && role != RoleAdmin {
		return Identity{}, false
	}
	return Identity{Name: name, Role: role}, true
}

type confirmationRateBucket struct {
	start time.Time
	count int
}

// confirmationRateLimiter is a bounded local fixed-window limiter keyed by
// actor and client address. It is single-process pacing, not a distributed
// quota.
type confirmationRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	buckets map[string]confirmationRateBucket
}

func newConfirmationRateLimiter(limit int, window time.Duration) *confirmationRateLimiter {
	if limit <= 0 {
		limit = defaultConfirmationRateLimit
	}
	if window <= 0 {
		window = defaultConfirmationRateWindow
	}
	return &confirmationRateLimiter{
		limit:   limit,
		window:  window,
		buckets: make(map[string]confirmationRateBucket),
	}
}

func (l *confirmationRateLimiter) allow(key string, now time.Time) (bool, int) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= maxConfirmationRateKeys {
		for bucketKey, bucket := range l.buckets {
			if now.Sub(bucket.start) >= l.window {
				delete(l.buckets, bucketKey)
			}
		}
		if len(l.buckets) >= maxConfirmationRateKeys {
			var oldestKey string
			var oldest time.Time
			for bucketKey, bucket := range l.buckets {
				if oldestKey == "" || bucket.start.Before(oldest) {
					oldestKey = bucketKey
					oldest = bucket.start
				}
			}
			delete(l.buckets, oldestKey)
		}
	}
	bucket, exists := l.buckets[key]
	if !exists || now.Sub(bucket.start) >= l.window {
		l.buckets[key] = confirmationRateBucket{start: now, count: 1}
		return true, 0
	}
	if bucket.count >= l.limit {
		remaining := l.window - now.Sub(bucket.start)
		retryAfter := int((remaining + time.Second - 1) / time.Second)
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, retryAfter
	}
	bucket.count++
	l.buckets[key] = bucket
	return true, 0
}

func confirmationRateLimitKey(identity Identity, r *http.Request) string {
	return strings.TrimSpace(identity.Name) + "|" + requestClientHost(r)
}

func formatRetryAfter(seconds int) string {
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
