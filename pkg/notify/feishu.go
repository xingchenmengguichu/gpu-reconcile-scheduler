package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	FeishuTemplateVersion = "v1"
	FeishuMaxResponseSize = 4 << 10
	FeishuDefaultTimeout  = 5 * time.Second
	maxAlertFieldBytes    = 256
	maxAlertDetailBytes   = 2048
)

var (
	feishuSecretValue = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
	feishuSecretPair  = regexp.MustCompile(`(?i)((?:authorization|token|password|passwd|secret|webhook)(?:\s*[:=]\s*))([^\s,"']+)`)
	feishuURLValue    = regexp.MustCompile(`(?i)https?://[^\s"']+`)

	reservedNetworks = []netip.Prefix{
		reservedIPv4(0, 0, 0, 0, 8),
		reservedIPv4(10, 0, 0, 0, 8),
		reservedIPv4(100, 64, 0, 0, 10),
		reservedIPv4(127, 0, 0, 0, 8),
		reservedIPv4(169, 254, 0, 0, 16),
		reservedIPv4(172, 16, 0, 0, 12),
		reservedIPv4(192, 0, 0, 0, 24),
		reservedIPv4(192, 0, 2, 0, 24),
		reservedIPv4(192, 88, 99, 0, 24),
		reservedIPv4(192, 168, 0, 0, 16),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("255.255.255.255/32"),
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("::ffff:0:0/96"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("100::/64"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("ff00::/8"),
	}
)

// Alert is the bounded, credential-free alert model used by notification
// templates. ObservedAtMillis is Unix milliseconds.
type Alert struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Severity         string `json:"severity"`
	Status           string `json:"status"`
	DedupeKey        string `json:"dedupe_key,omitempty"`
	Source           string `json:"source"`
	Cluster          string `json:"cluster,omitempty"`
	Region           string `json:"region,omitempty"`
	Zone             string `json:"zone,omitempty"`
	Node             string `json:"node,omitempty"`
	CardID           string `json:"card_id,omitempty"`
	LeaseID          string `json:"lease_id,omitempty"`
	ObservedAtMillis int64  `json:"observed_at_millis"`
	TemplateVersion  string `json:"template_version,omitempty"`
	Summary          string `json:"summary"`
	Detail           string `json:"detail,omitempty"`
	RunbookRef       string `json:"runbook_ref,omitempty"`
}

// Normalize trims bounds and redacts secret-like values in alert fields.
func (a *Alert) Normalize() {
	if a == nil {
		return
	}
	a.ID = cleanAlertField(a.ID, 128)
	a.Type = cleanAlertField(a.Type, 128)
	a.Severity = strings.ToLower(cleanAlertField(a.Severity, 32))
	a.Status = strings.ToLower(cleanAlertField(a.Status, 32))
	if a.Status == "" {
		a.Status = "firing"
	}
	if a.Severity == "" {
		a.Severity = "warning"
	}
	a.DedupeKey = cleanAlertField(a.DedupeKey, 256)
	a.Source = cleanAlertField(a.Source, 128)
	a.Cluster = cleanAlertField(a.Cluster, maxAlertFieldBytes)
	a.Region = cleanAlertField(a.Region, maxAlertFieldBytes)
	a.Zone = cleanAlertField(a.Zone, maxAlertFieldBytes)
	a.Node = cleanAlertField(a.Node, maxAlertFieldBytes)
	a.CardID = cleanAlertField(a.CardID, maxAlertFieldBytes)
	a.LeaseID = cleanAlertField(a.LeaseID, maxAlertFieldBytes)
	a.TemplateVersion = cleanAlertField(a.TemplateVersion, 32)
	if a.TemplateVersion == "" {
		a.TemplateVersion = FeishuTemplateVersion
	}
	a.Summary = truncateAlertText(redactAlertText(cleanAlertField(a.Summary, maxAlertFieldBytes)), maxAlertFieldBytes)
	a.Detail = redactAlertText(truncateAlertText(cleanAlertField(a.Detail, maxAlertDetailBytes), maxAlertDetailBytes))
	a.RunbookRef = truncateAlertText(redactAlertText(cleanAlertField(a.RunbookRef, maxAlertFieldBytes)), maxAlertFieldBytes)
}

// Validate checks the alert contract before rendering or queueing.
func (a Alert) Validate() error {
	if strings.TrimSpace(a.ID) == "" {
		return errors.New("notify: alert id is required")
	}
	if strings.TrimSpace(a.Type) == "" {
		return errors.New("notify: alert type is required")
	}
	if strings.TrimSpace(a.Source) == "" {
		return errors.New("notify: alert source is required")
	}
	if a.Severity != "critical" && a.Severity != "warning" && a.Severity != "info" {
		return errors.New("notify: alert severity must be critical, warning, or info")
	}
	if a.Status != "firing" && a.Status != "resolved" {
		return errors.New("notify: alert status must be firing or resolved")
	}
	if a.TemplateVersion != FeishuTemplateVersion {
		return fmt.Errorf("notify: unsupported alert template version %q", a.TemplateVersion)
	}
	if a.ObservedAtMillis <= 0 {
		return errors.New("notify: alert observed_at_millis must be positive")
	}
	if strings.TrimSpace(a.Summary) == "" {
		return errors.New("notify: alert summary is required")
	}
	if len(a.ID) > 128 || len(a.Summary) > maxAlertFieldBytes || len(a.Detail) > maxAlertDetailBytes {
		return errors.New("notify: alert field exceeds size limit")
	}
	for _, field := range []string{a.ID, a.Type, a.Source, a.Summary, a.Detail, a.RunbookRef} {
		if strings.ContainsAny(field, "\x00\r\n") {
			return errors.New("notify: alert field contains control characters")
		}
	}
	return nil
}

// EffectiveDedupeKey returns the explicit dedupe key or a deterministic key
// derived from alert identity and scope.
func (a Alert) EffectiveDedupeKey() string {
	if strings.TrimSpace(a.DedupeKey) != "" {
		return a.DedupeKey
	}
	parts := []string{a.Type, a.Source, a.Cluster, a.Region, a.Zone, a.Node, a.CardID, a.LeaseID, a.ID}
	return strings.Join(parts, ":")
}

type feishuText struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type feishuTitle struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type feishuHeader struct {
	Template string      `json:"template"`
	Title    feishuTitle `json:"title"`
}

type feishuConfig struct {
	WideScreenMode bool `json:"wide_screen_mode"`
}

type feishuElement struct {
	Tag     string      `json:"tag"`
	Text    *feishuText `json:"text,omitempty"`
	Content string      `json:"content,omitempty"`
}

type feishuCard struct {
	Config   feishuConfig    `json:"config"`
	Header   feishuHeader    `json:"header"`
	Elements []feishuElement `json:"elements"`
}

type feishuEnvelope struct {
	MsgType string     `json:"msg_type"`
	Card    feishuCard `json:"card"`
}

// RenderFeishuCard renders the deterministic versioned Feishu interactive
// card for an alert. It contains no credentials and requires no network.
func RenderFeishuCard(alert Alert) ([]byte, error) {
	if strings.ContainsAny(alert.ID+alert.Type+alert.Source+alert.Summary+alert.Detail+alert.RunbookRef, "\x00\r\n") {
		return nil, errors.New("notify: alert field contains control characters")
	}
	alert.Normalize()
	if err := alert.Validate(); err != nil {
		return nil, err
	}
	template := "blue"
	if alert.Status == "resolved" {
		template = "green"
	} else {
		switch alert.Severity {
		case "critical":
			template = "red"
		case "warning":
			template = "orange"
		}
	}
	title := fmt.Sprintf("[%s] %s: %s", strings.ToUpper(alert.Severity), alert.Type, alert.Summary)
	title = truncateAlertText(title, 256)
	scope := alertScope(alert)
	observed := time.UnixMilli(alert.ObservedAtMillis).UTC().Format(time.RFC3339)
	lines := []string{
		"Status: " + alert.Status,
		"Severity: " + alert.Severity,
		"Source: " + alert.Source,
		"Scope: " + scope,
		"Observed: " + observed,
		"Alert ID: " + alert.ID,
	}
	if alert.RunbookRef != "" {
		lines = append(lines, "Runbook: "+alert.RunbookRef)
	}
	if alert.Detail != "" {
		lines = append(lines, "Detail: "+alert.Detail)
	}
	envelope := feishuEnvelope{
		MsgType: "interactive",
		Card: feishuCard{
			Config: feishuConfig{WideScreenMode: true},
			Header: feishuHeader{Template: template, Title: feishuTitle{Tag: "plain_text", Content: title}},
			Elements: []feishuElement{
				{Tag: "div", Text: &feishuText{Tag: "plain_text", Content: strings.Join(lines, "\n")}},
				{Tag: "note", Content: "Read-only alert template " + alert.TemplateVersion + "; no credentials included."},
			},
		},
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("notify: render alert card: %w", err)
	}
	if len(data) > MaxBodyBytes {
		return nil, errors.New("notify: rendered alert card exceeds body limit")
	}
	return data, nil
}

func alertScope(alert Alert) string {
	parts := make([]string, 0, 6)
	for _, pair := range []struct{ label, value string }{
		{"cluster", alert.Cluster}, {"region", alert.Region}, {"zone", alert.Zone},
		{"node", alert.Node}, {"card", alert.CardID}, {"lease", alert.LeaseID},
	} {
		if pair.value != "" {
			parts = append(parts, pair.label+"="+pair.value)
		}
	}
	if len(parts) == 0 {
		return "unspecified"
	}
	return strings.Join(parts, ", ")
}

// BuildFeishuMessage builds an outbox message containing the rendered card.
func BuildFeishuMessage(alert Alert) (Message, error) {
	card, err := RenderFeishuCard(alert)
	if err != nil {
		return Message{}, err
	}
	alert.Normalize()
	return Message{
		ID:              alert.EffectiveDedupeKey(),
		Kind:            "feishu_alert",
		Recipient:       "feishu",
		Subject:         truncateAlertText(alert.Summary, MaxSubjectBytes),
		Body:            string(card),
		CreatedAtMillis: alert.ObservedAtMillis,
		State:           "queued",
	}, nil
}

// QueueFeishuAlert renders and enqueues an alert in the local outbox. Duplicate
// effective dedupe keys are ignored by the outbox idempotency contract.
func QueueFeishuAlert(outbox *Outbox, alert Alert) (bool, error) {
	if outbox == nil {
		return false, errors.New("notify: outbox is required")
	}
	msg, err := BuildFeishuMessage(alert)
	if err != nil {
		return false, err
	}
	return outbox.Enqueue(msg)
}

func reservedIPv4(first, second, third, fourth byte, bits int) netip.Prefix {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{first, second, third, fourth}), bits)
}

// IsPublicAddress reports whether addr is a globally routable unicast address
// outside loopback, private, link-local, multicast, and reserved ranges.
func IsPublicAddress(addr netip.Addr) bool {
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range reservedNetworks {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// ValidateFeishuWebhookURL validates a production webhook URL. It requires
// https, an explicitly allowed host, no user info/query/fragment, a standard
// port, and a non-local host or public IP address.
func ValidateFeishuWebhookURL(raw string, allowedHosts []string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("notify: feishu webhook URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("notify: invalid feishu webhook URL")
	}
	if parsed.Scheme != "https" {
		return nil, errors.New("notify: feishu webhook URL must use https")
	}
	if parsed.User != nil {
		return nil, errors.New("notify: feishu webhook URL must not include user info")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("notify: feishu webhook URL must not include query or fragment")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errors.New("notify: feishu webhook URL has no host")
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return nil, errors.New("notify: feishu webhook URL must use port 443")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("notify: feishu webhook host is not allowed")
	}
	if addr, parseErr := netip.ParseAddr(host); parseErr == nil && !IsPublicAddress(addr) {
		return nil, errors.New("notify: feishu webhook host must not be loopback, private, or reserved")
	}
	allowed := false
	for _, entry := range allowedHosts {
		if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(entry), "."), host) {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errors.New("notify: feishu webhook host is not in the configured allowlist")
	}
	parsed.Scheme = "https"
	return parsed, nil
}

// FeishuSender delivers a rendered card message to a configured Feishu webhook.
// It is disabled unless both a URL and a non-empty host allowlist are set.
type FeishuSender struct {
	WebhookURL   string
	AllowedHosts []string
	Timeout      time.Duration
	// RateLimit bounds in-flight requests and requests per time window. Zero
	// fields use the bounded defaults; configure it before the first Send.
	RateLimit FeishuRateLimit
	// Transport and ResolveIP are optional injection points for tests.
	Transport http.RoundTripper
	ResolveIP func(ctx context.Context, host string) ([]net.IPAddr, error)

	rateMu   sync.Mutex
	limiter  *feishuRateLimiter
	rateNow  func() time.Time
	rateWait func(context.Context, time.Duration) error
}

func (s *FeishuSender) rateLimiter() (*feishuRateLimiter, error) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if s.limiter != nil {
		return s.limiter, nil
	}
	limiter, err := newFeishuRateLimiter(s.RateLimit, s.rateNow, s.rateWait)
	if err != nil {
		return nil, err
	}
	s.limiter = limiter
	return limiter, nil
}

// PermanentError marks a sender failure that a retry cannot fix. The outbox
// moves a message to the terminal failed state after the first such attempt.
type PermanentError interface {
	error
	PermanentFailure() bool
}

// FeishuRejectError reports a webhook response that Feishu accepted at the HTTP
// layer but rejected at the application layer. Feishu answers keyword,
// address allowlist, signature, and request errors with HTTP 200 and a non-zero
// code, so the HTTP status alone cannot prove delivery. Code is the numeric
// Feishu code; the response body is never carried in the error.
type FeishuRejectError struct {
	Code      int
	Permanent bool
}

func (e *FeishuRejectError) Error() string {
	return fmt.Sprintf("notify: feishu webhook rejected the message with code %d", e.Code)
}

// PermanentFailure reports whether a retry can change the outcome.
func (e *FeishuRejectError) PermanentFailure() bool { return e.Permanent }

// feishuPermanentRejectCodes are the documented configuration errors: invalid
// request body, signature or timestamp mismatch, address allowlist, and
// keyword mismatch. The rate-limit code and unknown codes stay retryable.
var feishuPermanentRejectCodes = map[int]bool{9499: true, 19021: true, 19022: true, 19024: true}

type feishuResponseBody struct {
	Code       *int `json:"code"`
	StatusCode *int `json:"StatusCode"`
}

// parseFeishuResponse decides delivery from the HTTP status and the bounded
// response body. Success requires a JSON body whose code is zero and whose
// optional legacy StatusCode is zero; anything else is a failure that names
// only the HTTP status or the numeric code.
func parseFeishuResponse(statusCode int, body []byte) error {
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("notify: feishu webhook returned HTTP %d", statusCode)
	}
	var response feishuResponseBody
	if err := json.Unmarshal(body, &response); err != nil || response.Code == nil {
		return errors.New("notify: feishu webhook returned an unexpected response")
	}
	if *response.Code != 0 {
		return &FeishuRejectError{Code: *response.Code, Permanent: feishuPermanentRejectCodes[*response.Code]}
	}
	if response.StatusCode != nil && *response.StatusCode != 0 {
		return &FeishuRejectError{Code: *response.StatusCode}
	}
	return nil
}

// Send posts one JSON message body to the configured webhook. It never includes
// the webhook URL, body, or credentials in returned errors.
func (s *FeishuSender) Send(ctx context.Context, msg Message) error {
	if s == nil {
		return errors.New("notify: feishu sender is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	parsed, err := ValidateFeishuWebhookURL(s.WebhookURL, s.AllowedHosts)
	if err != nil {
		return err
	}
	if strings.TrimSpace(msg.Body) == "" || !json.Valid([]byte(msg.Body)) {
		return errors.New("notify: feishu message body must be valid JSON")
	}
	if len(msg.Body) > MaxBodyBytes {
		return errors.New("notify: feishu message body exceeds limit")
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = FeishuDefaultTimeout
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if s.Transport != nil {
		client.Transport = s.Transport
	} else {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DialContext = s.dialContextFor(ctx, parsed)
		client.Transport = transport
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewBufferString(msg.Body))
	if err != nil {
		return errors.New("notify: build feishu request failed")
	}
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	request.Header.Set("User-Agent", "gpu-reconcile-alert")
	limiter, err := s.rateLimiter()
	if err != nil {
		return err
	}
	release, err := limiter.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	response, err := client.Do(request)
	if err != nil {
		return errors.New("notify: feishu delivery failed")
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, FeishuMaxResponseSize))
	return parseFeishuResponse(response.StatusCode, body)
}

func (s *FeishuSender) dialContextFor(ctx context.Context, parsed *url.URL) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: FeishuDefaultTimeout}
	return func(dialCtx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(host, parsed.Hostname()) {
			return nil, errors.New("notify: unexpected feishu dial target")
		}
		resolver := s.ResolveIP
		if resolver == nil {
			resolver = func(ctx context.Context, host string) ([]net.IPAddr, error) {
				return net.DefaultResolver.LookupIPAddr(ctx, host)
			}
		}
		addresses, err := resolver(dialCtx, host)
		if err != nil || len(addresses) == 0 {
			return nil, errors.New("notify: feishu host resolution failed")
		}
		selected := ""
		for _, address := range addresses {
			parsedAddr, ok := netip.AddrFromSlice(address.IP)
			if !ok {
				return nil, errors.New("notify: feishu host resolved to an invalid address")
			}
			if !IsPublicAddress(parsedAddr) {
				return nil, errors.New("notify: feishu host resolved to a non-public address")
			}
			if selected == "" {
				selected = parsedAddr.String()
			}
		}
		if selected == "" {
			return nil, errors.New("notify: feishu host has no usable address")
		}
		return dialer.DialContext(dialCtx, network, net.JoinHostPort(selected, port))
	}
}

func cleanAlertField(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	value = truncateAlertText(value, limit)
	return value
}

func truncateAlertText(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	cut := limit
	if cut > 3 {
		cut -= 3
	}
	for cut > 0 && value[cut]&0xc0 == 0x80 {
		cut--
	}
	if limit <= 3 {
		return value[:limit]
	}
	return value[:cut] + "..."
}

func redactAlertText(value string) string {
	value = feishuSecretValue.ReplaceAllString(value, "Bearer [redacted]")
	value = feishuSecretPair.ReplaceAllString(value, "${1}[redacted]")
	value = feishuURLValue.ReplaceAllString(value, "[redacted-url]")
	return value
}
