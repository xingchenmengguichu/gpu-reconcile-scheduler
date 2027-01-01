package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func testIPv4(first, second, third, fourth byte) string {
	return netip.AddrFrom4([4]byte{first, second, third, fourth}).String()
}

func sampleAlert() Alert {
	return Alert{
		ID: "alert-catalog-1", Type: "catalog_conflict", Severity: "critical", Status: "firing",
		DedupeKey: "catalog:local:node-a:card-a", Source: "catalog", Cluster: "local", Zone: "zone-a",
		Node: "node-a", CardID: "node-a/card-a", LeaseID: "lease-1", ObservedAtMillis: 1700000000000,
		Summary: "Declared and measured capacity disagree", Detail: "Gap is 1024 MiB; token=topsecret",
		RunbookRef: "runbooks/catalog-conflict",
	}
}

func TestRenderFeishuCardDeterministicAndSafe(t *testing.T) {
	alert := sampleAlert()
	first, err := RenderFeishuCard(alert)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderFeishuCard(alert)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("Feishu card rendering is not deterministic")
	}
	var decoded struct {
		MsgType string `json:"msg_type"`
		Card    struct {
			Header struct {
				Template string                   `json:"template"`
				Title    struct{ Content string } `json:"title"`
			} `json:"header"`
			Elements []struct {
				Text struct{ Content string } `json:"text"`
			} `json:"elements"`
		} `json:"card"`
	}
	if err := json.Unmarshal(first, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.MsgType != "interactive" || decoded.Card.Header.Template != "red" ||
		!strings.Contains(decoded.Card.Header.Title.Content, "[CRITICAL] catalog_conflict") {
		t.Fatalf("card envelope = %s", first)
	}
	body := string(first)
	for _, want := range []string{"node-a/card-a", "lease-1", "runbooks/catalog-conflict", "v1", "[redacted]"} {
		if !strings.Contains(body, want) {
			t.Fatalf("card missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "topsecret") {
		t.Fatalf("card leaked secret: %s", body)
	}

	resolved := alert
	resolved.Status = "resolved"
	resolved.Severity = "info"
	resolvedCard, err := RenderFeishuCard(resolved)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resolvedCard), `"template":"green"`) || !strings.Contains(string(resolvedCard), `Status: resolved`) {
		t.Fatalf("resolved card = %s", resolvedCard)
	}

	for _, bad := range []Alert{
		{ID: "x", Type: "t", Severity: "critical", Source: "catalog", ObservedAtMillis: 1},
		{ID: "x", Type: "t", Severity: "bad", Source: "catalog", ObservedAtMillis: 1, Summary: "s"},
		{ID: "x", Type: "t", Severity: "warning", Source: "catalog", ObservedAtMillis: 1, Summary: "s", TemplateVersion: "v9"},
		{ID: "x", Type: "t", Severity: "warning", Source: "catalog", ObservedAtMillis: 1, Summary: "bad\nsummary"},
	} {
		if _, err := RenderFeishuCard(bad); err == nil {
			t.Fatalf("invalid alert accepted: %+v", bad)
		}
	}
}

func TestFeishuOutboxDryRunReplayAndRequest(t *testing.T) {
	outboxPath := filepath.Join(t.TempDir(), "outbox.json")
	outbox, err := NewOutbox(outboxPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	alert := sampleAlert()
	enqueued, err := QueueFeishuAlert(outbox, alert)
	if err != nil || !enqueued {
		t.Fatalf("enqueue = %t, %v", enqueued, err)
	}
	enqueued, err = QueueFeishuAlert(outbox, alert)
	if err != nil || enqueued {
		t.Fatalf("duplicate enqueue = %t, %v", enqueued, err)
	}
	delivered, failed := outbox.Flush(context.Background())
	if delivered != 1 || failed != 0 {
		t.Fatalf("dry-run flush = %d/%d", delivered, failed)
	}
	messages := outbox.Messages()
	if len(messages) != 1 || messages[0].State != "dry_run" || messages[0].Body == "" || messages[0].Subject == "" {
		t.Fatalf("dry-run messages = %+v", messages)
	}
	if strings.Contains(messages[0].Body, "topsecret") {
		t.Fatal("outbox message leaked secret")
	}

	var capturedMethod, capturedContentType, capturedBody string
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		capturedMethod = request.Method
		capturedContentType = request.Header.Get("Content-Type")
		data, _ := io.ReadAll(request.Body)
		capturedBody = string(data)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
			Header:     make(http.Header),
		}, nil
	})
	sender := &FeishuSender{
		WebhookURL:   "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token",
		AllowedHosts: []string{"open.feishu.cn"},
		Transport:    transport,
	}
	fakeOutbox, err := NewOutbox(filepath.Join(t.TempDir(), "fake-outbox.json"), sender)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := QueueFeishuAlert(fakeOutbox, alert); err != nil {
		t.Fatal(err)
	}
	delivered, failed = fakeOutbox.Flush(context.Background())
	if delivered != 1 || failed != 0 {
		t.Fatalf("fake flush = %d/%d", delivered, failed)
	}
	if capturedMethod != http.MethodPost || !strings.Contains(capturedContentType, "application/json") {
		t.Fatalf("request = %s %s", capturedMethod, capturedContentType)
	}
	if !strings.Contains(capturedBody, "catalog_conflict") || strings.Contains(capturedBody, "topsecret") {
		t.Fatalf("request body = %s", capturedBody)
	}
	if messages := fakeOutbox.Messages(); len(messages) != 1 || messages[0].State != "sent" {
		t.Fatalf("sent outbox = %+v", messages)
	}
}

func TestValidateFeishuWebhookURLAndReservedAddresses(t *testing.T) {
	validURL := "https://open.feishu.cn/open-apis/bot/v2/hook/not-a-real-token"
	if parsed, err := ValidateFeishuWebhookURL(validURL, []string{"open.feishu.cn"}); err != nil || parsed.Hostname() != "open.feishu.cn" {
		t.Fatalf("valid url = %v, %v", parsed, err)
	}
	privateAddress := testIPv4(10, 0, 0, 5)
	documentationAddress := testIPv4(192, 0, 2, 10)
	linkLocalAddress := testIPv4(169, 254, 1, 1)
	cases := []struct {
		name  string
		raw   string
		hosts []string
	}{
		{"http", "http://open.feishu.cn/hook", []string{"open.feishu.cn"}},
		{"not allowlisted", validURL, []string{"other.example"}},
		{"empty allowlist", validURL, nil},
		{"loopback host", "https://localhost/hook", []string{"localhost"}},
		{"loopback ip", "https://127.0.0.1/hook", []string{"127.0.0.1"}},
		{"private ip", "https://" + privateAddress + "/hook", []string{privateAddress}},
		{"link local", "https://" + linkLocalAddress + "/hook", []string{linkLocalAddress}},
		{"reserved documentation", "https://" + documentationAddress + "/hook", []string{documentationAddress}},
		{"userinfo", "https://user:pass@open.feishu.cn/hook", []string{"open.feishu.cn"}},
		{"query", validURL + "?token=x", []string{"open.feishu.cn"}},
		{"fragment", validURL + "#x", []string{"open.feishu.cn"}},
		{"port", "https://open.feishu.cn:8443/hook", []string{"open.feishu.cn"}},
		{"internal suffix", "https://bot.internal/hook", []string{"bot.internal"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := ValidateFeishuWebhookURL(testCase.raw, testCase.hosts); err == nil {
				t.Fatalf("accepted invalid url %q", testCase.raw)
			}
		})
	}
	for _, address := range []string{
		"127.0.0.1", testIPv4(10, 1, 2, 3), testIPv4(172, 16, 0, 1), testIPv4(192, 168, 1, 1),
		testIPv4(169, 254, 1, 1), testIPv4(100, 64, 0, 1), testIPv4(192, 0, 2, 1),
		"::1", "fc00::1", "fe80::1", "2001:db8::1",
	} {
		if IsPublicAddress(netip.MustParseAddr(address)) {
			t.Fatalf("address %s considered public", address)
		}
	}
	if !IsPublicAddress(netip.MustParseAddr("93.184.216.34")) || !IsPublicAddress(netip.MustParseAddr("2606:4700:4700::1111")) {
		t.Fatal("public addresses were rejected")
	}
}

func TestFeishuSenderRejectsLoopbackResolutionAndRedactsErrors(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(strings.NewReader("webhook secret-token echoed")),
			Header:     make(http.Header),
		}, nil
	})
	sender := &FeishuSender{
		WebhookURL:   "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token",
		AllowedHosts: []string{"open.feishu.cn"},
		Transport:    transport,
	}
	msg := Message{Body: `{"msg_type":"interactive"}`}
	err := sender.Send(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "open.feishu.cn") {
		t.Fatalf("error leaked webhook details: %v", err)
	}
	if err := sender.Send(context.Background(), Message{Body: "not json"}); err == nil {
		t.Fatal("invalid JSON body accepted")
	}

	resolverSender := &FeishuSender{
		WebhookURL:   "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token",
		AllowedHosts: []string{"open.feishu.cn"},
		ResolveIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		},
		Timeout: 200 * time.Millisecond,
	}
	err = resolverSender.Send(context.Background(), msg)
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("loopback resolution error = %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "open.feishu.cn") {
		t.Fatalf("sender error leaked webhook details: %v", err)
	}
}
