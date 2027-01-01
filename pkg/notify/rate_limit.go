package notify

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// FeishuDefaultRequestsPerWindow bounds webhook attempts per window when
	// the caller leaves the rate limit fields at their zero values.
	FeishuDefaultRequestsPerWindow = 20
	// FeishuDefaultRateWindow is the default sliding-fixed request window.
	FeishuDefaultRateWindow = time.Minute
	// FeishuDefaultMaxConcurrent bounds in-flight webhook requests.
	FeishuDefaultMaxConcurrent = 4
)

// ErrFeishuRateLimit indicates that a webhook attempt could not acquire a
// local rate or concurrency slot before its context ended. Errors never carry
// webhook URLs, bodies, or credentials.
var ErrFeishuRateLimit = errors.New("notify: feishu rate limit wait canceled")

// FeishuRateLimit configures the local request pacing for a FeishuSender.
// Zero values select the bounded defaults above; negative values are rejected.
type FeishuRateLimit struct {
	RequestsPerWindow int
	Window            time.Duration
	MaxConcurrent     int
}

func normalizeFeishuRateLimit(config FeishuRateLimit) (FeishuRateLimit, error) {
	if config.RequestsPerWindow < 0 || config.Window < 0 || config.MaxConcurrent < 0 {
		return FeishuRateLimit{}, errors.New("notify: feishu rate limit must not be negative")
	}
	if config.RequestsPerWindow == 0 {
		config.RequestsPerWindow = FeishuDefaultRequestsPerWindow
	}
	if config.Window == 0 {
		config.Window = FeishuDefaultRateWindow
	}
	if config.MaxConcurrent == 0 {
		config.MaxConcurrent = FeishuDefaultMaxConcurrent
	}
	return config, nil
}

type feishuRateLimiter struct {
	mu                sync.Mutex
	requestsPerWindow int
	window            time.Duration
	windowStart       time.Time
	requests          int
	semaphore         chan struct{}
	now               func() time.Time
	wait              func(context.Context, time.Duration) error
}

func newFeishuRateLimiter(config FeishuRateLimit, now func() time.Time, wait func(context.Context, time.Duration) error) (*feishuRateLimiter, error) {
	normalized, err := normalizeFeishuRateLimit(config)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	if wait == nil {
		wait = waitForFeishuRateWindow
	}
	return &feishuRateLimiter{
		requestsPerWindow: normalized.RequestsPerWindow,
		window:            normalized.Window,
		semaphore:         make(chan struct{}, normalized.MaxConcurrent),
		now:               now,
		wait:              wait,
	}, nil
}

func waitForFeishuRateWindow(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *feishuRateLimiter) acquire(ctx context.Context) (func(), error) {
	select {
	case l.semaphore <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %v", ErrFeishuRateLimit, ctx.Err())
	}
	release := func() { <-l.semaphore }
	if err := l.waitWindow(ctx); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (l *feishuRateLimiter) waitWindow(ctx context.Context) error {
	for {
		l.mu.Lock()
		current := l.now()
		if l.windowStart.IsZero() || !current.Before(l.windowStart.Add(l.window)) {
			l.windowStart = current
			l.requests = 0
		}
		if l.requests < l.requestsPerWindow {
			l.requests++
			l.mu.Unlock()
			return nil
		}
		waitUntil := l.windowStart.Add(l.window)
		delay := waitUntil.Sub(current)
		if delay <= 0 {
			l.windowStart = current
			l.requests = 1
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		if err := l.wait(ctx, delay); err != nil {
			return fmt.Errorf("%w: %v", ErrFeishuRateLimit, err)
		}
	}
}
