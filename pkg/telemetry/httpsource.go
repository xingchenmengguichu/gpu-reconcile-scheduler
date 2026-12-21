package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	defaultHTTPMaxBytes = 4 << 20
	maxHTTPMaxBytes     = 16 << 20
	defaultHTTPTimeout  = 10 * time.Second
)

// HTTPSourceConfig configures a bounded Prometheus/DCGM HTTP pull. Token is
// supplied by the caller from an environment variable or secret and is never
// included in errors, logs, or the returned snapshot.
type HTTPSourceConfig struct {
	URL          string
	Node         string
	Form         string
	SliceCount   int
	Token        string
	Client       *http.Client
	MaxBytes     int64
	NowMillis    int64
	MaxAgeMillis int64
}

// HTTPSource fetches one Prometheus text exposition containing DCGM framebuffer
// metrics over HTTP(S) and converts it through DCGMAdapter.
type HTTPSource struct {
	cfg    HTTPSourceConfig
	client *http.Client
}

// NewHTTPSource validates the configuration and creates a source. Redirects
// are always disabled so bearer tokens are never forwarded to another host.
func NewHTTPSource(cfg HTTPSourceConfig) (*HTTPSource, error) {
	parsed, err := url.Parse(strings.TrimSpace(cfg.URL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("telemetry: HTTP source has an invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("telemetry: HTTP source URL must use http or https")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("telemetry: HTTP source URL must not include user info")
	}
	if parsed.Fragment != "" {
		return nil, fmt.Errorf("telemetry: HTTP source URL must not include a fragment")
	}
	if strings.TrimSpace(cfg.Node) == "" || strings.Contains(cfg.Node, "/") {
		return nil, fmt.Errorf("telemetry: HTTP source node %q is invalid", cfg.Node)
	}
	if cfg.SliceCount <= 0 {
		return nil, fmt.Errorf("telemetry: HTTP source slice count must be > 0")
	}
	form := cfg.Form
	if form == "" {
		form = string(model.FormTimeSlice)
	}
	switch model.Form(form) {
	case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
	default:
		return nil, fmt.Errorf("telemetry: HTTP source has unknown form %q", cfg.Form)
	}
	maxBytes := cfg.MaxBytes
	if maxBytes == 0 {
		maxBytes = defaultHTTPMaxBytes
	}
	if maxBytes < 0 || maxBytes > maxHTTPMaxBytes {
		return nil, fmt.Errorf("telemetry: HTTP source max bytes must be in 1..%d", maxHTTPMaxBytes)
	}
	var client *http.Client
	if cfg.Client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	} else {
		copied := *cfg.Client
		if copied.Timeout <= 0 {
			copied.Timeout = defaultHTTPTimeout
		}
		client = &copied
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	cfg.Form = form
	cfg.MaxBytes = maxBytes
	cfg.URL = parsed.String()
	return &HTTPSource{cfg: cfg, client: client}, nil
}

// Fetch performs one bounded request and returns the parsed snapshot plus raw
// cards. If the exposition has no per-line timestamp, the timestamp captured
// before the request is used so slow reads cannot make an old sample look new.
func (s *HTTPSource) Fetch(ctx context.Context) ([]model.Card, Snapshot, error) {
	if s == nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: HTTP source is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	nowMillis := s.cfg.NowMillis
	if nowMillis <= 0 {
		nowMillis = time.Now().UnixMilli()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.URL, nil)
	if err != nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: build HTTP source request")
	}
	request.Header.Set("Accept", "text/plain; version=0.0.4")
	if s.cfg.Token != "" {
		request.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	}
	response, err := s.client.Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return nil, Snapshot{}, fmt.Errorf("telemetry: HTTP source request failed: %w", urlErr.Err)
		}
		return nil, Snapshot{}, fmt.Errorf("telemetry: HTTP source request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, s.cfg.MaxBytes))
		return nil, Snapshot{}, fmt.Errorf("telemetry: HTTP source returned status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, s.cfg.MaxBytes+1))
	if err != nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: read HTTP source response: %w", err)
	}
	if int64(len(data)) > s.cfg.MaxBytes {
		return nil, Snapshot{}, fmt.Errorf("telemetry: HTTP source response exceeds %d bytes", s.cfg.MaxBytes)
	}
	adapter := DCGMAdapter{
		Node: s.cfg.Node, Form: s.cfg.Form, SliceCount: s.cfg.SliceCount,
		NowMillis: nowMillis, MaxAgeMillis: s.cfg.MaxAgeMillis,
		FallbackSampleMillis: nowMillis,
	}
	return adapter.Parse(string(data), 0)
}
