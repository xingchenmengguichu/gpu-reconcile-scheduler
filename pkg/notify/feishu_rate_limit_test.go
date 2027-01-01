package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testFeishuSender(transport http.RoundTripper, limit FeishuRateLimit) *FeishuSender {
	return &FeishuSender{
		WebhookURL:   "https://open.feishu.cn/open-apis/bot/v2/hook/not-a-real-token",
		AllowedHosts: []string{"open.feishu.cn"},
		Transport:    transport,
		RateLimit:    limit,
	}
}

func successfulFeishuTransport(calls *int32) http.RoundTripper {
	return roundTripFunc(func(request *http.Request) (*http.Response, error) {
		atomic.AddInt32(calls, 1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
			Header:     make(http.Header),
		}, nil
	})
}

func TestFeishuSenderRateLimitWindowWaitAndDefaults(t *testing.T) {
	normalized, err := normalizeFeishuRateLimit(FeishuRateLimit{})
	if err != nil || normalized.RequestsPerWindow != FeishuDefaultRequestsPerWindow ||
		normalized.Window != FeishuDefaultRateWindow || normalized.MaxConcurrent != FeishuDefaultMaxConcurrent {
		t.Fatalf("defaults = %+v, %v", normalized, err)
	}
	for _, invalid := range []FeishuRateLimit{
		{RequestsPerWindow: -1}, {Window: -time.Second}, {MaxConcurrent: -1},
	} {
		if _, err := normalizeFeishuRateLimit(invalid); err == nil {
			t.Fatalf("invalid rate limit accepted: %+v", invalid)
		}
	}

	now := time.Unix(1000, 0)
	var waits []time.Duration
	var calls int32
	sender := testFeishuSender(successfulFeishuTransport(&calls), FeishuRateLimit{
		RequestsPerWindow: 2,
		Window:            time.Minute,
		MaxConcurrent:     2,
	})
	sender.rateNow = func() time.Time { return now }
	sender.rateWait = func(ctx context.Context, delay time.Duration) error {
		waits = append(waits, delay)
		now = now.Add(delay)
		return ctx.Err()
	}
	message := Message{Body: `{"msg_type":"interactive"}`}
	for index := 0; index < 3; index++ {
		if err := sender.Send(context.Background(), message); err != nil {
			t.Fatalf("send %d: %v", index, err)
		}
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("transport calls = %d, want 3", calls)
	}
	if len(waits) != 1 || waits[0] != time.Minute {
		t.Fatalf("rate window waits = %v, want one minute window", waits)
	}
}

func TestFeishuSenderRateLimitCanceledWaitReturnsRedactedError(t *testing.T) {
	var calls int32
	sender := testFeishuSender(successfulFeishuTransport(&calls), FeishuRateLimit{
		RequestsPerWindow: 1,
		Window:            time.Hour,
		MaxConcurrent:     1,
	})
	message := Message{Body: `{"msg_type":"interactive"}`}
	if err := sender.Send(context.Background(), message); err != nil {
		t.Fatalf("first send: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := sender.Send(ctx, message)
	if !errors.Is(err, ErrFeishuRateLimit) {
		t.Fatalf("second send error = %v, want ErrFeishuRateLimit", err)
	}
	if strings.Contains(err.Error(), "not-a-real-token") || strings.Contains(err.Error(), "open.feishu.cn") {
		t.Fatalf("rate limit error leaked webhook details: %v", err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("transport calls = %d, want 1", calls)
	}
}

func TestFeishuSenderRateLimitConcurrencyCap(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var calls int32
	var active int32
	var maxActive int32
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		atomic.AddInt32(&calls, 1)
		current := atomic.AddInt32(&active, 1)
		for {
			previous := atomic.LoadInt32(&maxActive)
			if current <= previous || atomic.CompareAndSwapInt32(&maxActive, previous, current) {
				break
			}
		}
		startOnce.Do(func() { close(started) })
		<-release
		atomic.AddInt32(&active, -1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
			Header:     make(http.Header),
		}, nil
	})
	sender := testFeishuSender(transport, FeishuRateLimit{
		RequestsPerWindow: 10,
		Window:            time.Minute,
		MaxConcurrent:     1,
	})
	message := Message{Body: `{"msg_type":"interactive"}`}
	firstDone := make(chan error, 1)
	go func() { firstDone <- sender.Send(context.Background(), message) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first send did not start")
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- sender.Send(context.Background(), message) }()

	waitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := sender.Send(waitCtx, message)
	if !errors.Is(err, ErrFeishuRateLimit) {
		t.Fatalf("concurrency wait error = %v, want ErrFeishuRateLimit", err)
	}
	if got := atomic.LoadInt32(&maxActive); got != 1 {
		t.Fatalf("max concurrent requests = %d, want 1", got)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first send: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second send: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("transport calls = %d, want 2", got)
	}
	if got := atomic.LoadInt32(&maxActive); got != 1 {
		t.Fatalf("max concurrent requests after wait = %d, want 1", got)
	}
}

func TestFeishuSenderRateLimitRejectsNegativeWithoutNetwork(t *testing.T) {
	var calls int32
	sender := testFeishuSender(successfulFeishuTransport(&calls), FeishuRateLimit{MaxConcurrent: -1})
	err := sender.Send(context.Background(), Message{Body: `{"msg_type":"interactive"}`})
	if err == nil || !strings.Contains(err.Error(), "must not be negative") {
		t.Fatalf("negative rate limit error = %v", err)
	}
	if strings.Contains(err.Error(), "not-a-real-token") || strings.Contains(err.Error(), "open.feishu.cn") {
		t.Fatalf("rate limit validation error leaked webhook details: %v", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatalf("invalid rate limit reached transport: %d", calls)
	}
}
