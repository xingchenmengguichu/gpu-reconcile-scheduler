package notify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const liveFeishuMaxSecretBytes = 4096

func readRestrictedOwnerSecretFile(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return nil, os.ErrInvalid
	}
	unified := strings.ReplaceAll(raw, "\\", "/")
	for _, part := range strings.Split(unified, "/") {
		if part == ".." {
			return nil, os.ErrInvalid
		}
	}
	if !filepath.IsAbs(raw) {
		return nil, os.ErrPermission
	}
	cleaned := filepath.Clean(raw)
	rootDirectory := filepath.Dir(cleaned)
	name := filepath.Base(cleaned)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(rootDirectory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, os.ErrPermission
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, liveFeishuMaxSecretBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > liveFeishuMaxSecretBytes {
		return nil, os.ErrInvalid
	}
	return data, nil
}

func loadLiveFeishuWebhook(t *testing.T) string {
	t.Helper()
	if filePath := strings.TrimSpace(os.Getenv("FEISHU_TEST_WEBHOOK_FILE")); filePath != "" {
		data, err := readRestrictedOwnerSecretFile(filePath)
		if err != nil {
			t.Fatalf("FEISHU_TEST_WEBHOOK_FILE is not an acceptable restricted regular file: %v", err)
		}
		value := strings.TrimSpace(string(data))
		if value == "" || strings.ContainsAny(value, "\x00\r\n") {
			t.Fatal("FEISHU_TEST_WEBHOOK_FILE contains an invalid value")
		}
		return value
	}
	value := strings.TrimSpace(os.Getenv("FEISHU_TEST_WEBHOOK_URL"))
	if strings.ContainsAny(value, "\x00\r\n") {
		t.Fatal("FEISHU_TEST_WEBHOOK_URL contains a control character")
	}
	return value
}

func liveFeishuAllowedHosts() []string {
	raw := strings.TrimSpace(os.Getenv("FEISHU_TEST_ALLOWED_HOSTS"))
	if raw == "" {
		return []string{"open.feishu.cn", "open.larksuite.com"}
	}
	hosts := make([]string, 0, 4)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			hosts = append(hosts, entry)
		}
	}
	return hosts
}

// TestFeishuLiveOwnerGated performs one controlled real Feishu delivery only
// when the owner injects FEISHU_TEST_WEBHOOK_URL or a restricted
// FEISHU_TEST_WEBHOOK_FILE. Without either input it skips explicitly. It uses
// FeishuSender validation, allowlist, public-address, redirect, timeout,
// response-size, and local rate limits; it never logs the webhook value or
// response body.
func TestFeishuLiveOwnerGated(t *testing.T) {
	webhook := loadLiveFeishuWebhook(t)
	if webhook == "" {
		t.Skip("owner-gated live Feishu test skipped: set FEISHU_TEST_WEBHOOK_URL or FEISHU_TEST_WEBHOOK_FILE")
	}
	allowedHosts := liveFeishuAllowedHosts()
	if len(allowedHosts) == 0 {
		t.Fatal("FEISHU_TEST_ALLOWED_HOSTS contains no hosts")
	}
	sender := &FeishuSender{
		WebhookURL:   webhook,
		AllowedHosts: allowedHosts,
		Timeout:      10 * time.Second,
		RateLimit: FeishuRateLimit{
			RequestsPerWindow: 2,
			Window:            time.Minute,
			MaxConcurrent:     1,
		},
	}
	if _, err := ValidateFeishuWebhookURL(webhook, allowedHosts); err != nil {
		t.Fatalf("webhook validation failed before send: %v", err)
	}
	nowMillis := time.Now().UTC().UnixMilli()
	alert := Alert{
		ID:               "owner-gated-feishu-verification",
		Type:             "operation_failure",
		Severity:         "info",
		Status:           "firing",
		DedupeKey:        "owner-gated-feishu-verification",
		Source:           "operations",
		Cluster:          "local-verification",
		ObservedAtMillis: nowMillis,
		Summary:          "Owner-gated Feishu connectivity verification",
		Detail:           "Single controlled local verification message; no production alert.",
		RunbookRef:       "docs/operations/local-gpu-and-feishu-validation.md",
	}
	message, err := BuildFeishuMessage(alert)
	if err != nil {
		t.Fatalf("build verification message: %v", err)
	}
	t.Logf("owner-gated Feishu test: allowlist_count=%d target_host_validated=true single_send=true", len(allowedHosts))
	started := time.Now()
	sendErr := sender.Send(context.Background(), message)
	elapsed := time.Since(started).Milliseconds()
	if sendErr != nil {
		t.Fatalf("owner-gated Feishu delivery failed after %dms: %v", elapsed, sendErr)
	}
	t.Logf("owner-gated Feishu delivery succeeded in %dms; no URL or response body recorded", elapsed)
}
