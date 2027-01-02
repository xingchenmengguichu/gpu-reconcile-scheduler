package panel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/qr"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	notifyBindingCodeLifetime = 60 * time.Second
	maxNotifyBindingCodes     = 8
	notifySecretFileVersion   = 1
	notifySecretKeyBytes      = 32
	notifySecretNonceBytes    = 12
	notifySecretAAD           = "gpu-reconcile-panel-notify-webhook-v1"
	notifyFingerprintHexBytes = 4
	maxNotifyWebhookBytes     = 512
	defaultBindRateLimit      = 10
	defaultBindRateWindow     = time.Minute
)

// notifyBindingAllowedHosts is the fixed Feishu webhook allowlist for bound
// values; there is no flag to widen it.
var notifyBindingAllowedHosts = []string{"open.feishu.cn", "open.larksuite.com"}

// NotifySenderFactory builds the delivery sender for a decrypted webhook. A
// nil factory uses the real Feishu sender; tests inject fakes so no network
// call is made.
type NotifySenderFactory func(webhookURL string) notify.Sender

type notifySecretRecord struct {
	Version       int    `json:"version"`
	Nonce         string `json:"nonce"`
	Ciphertext    string `json:"ciphertext"`
	Fingerprint   string `json:"fingerprint"`
	BoundAtMillis int64  `json:"bound_at_millis"`
	BoundBy       string `json:"bound_by"`
}

// NotifyBindingStatus is the only webhook information any route returns: the
// value itself is never echoed.
type NotifyBindingStatus struct {
	Bound           bool   `json:"bound"`
	Fingerprint     string `json:"fingerprint"`
	BoundAtMillis   int64  `json:"bound_at_millis"`
	BoundBy         string `json:"bound_by"`
	Enabled         bool   `json:"enabled"`
	DeliveryActive  bool   `json:"delivery_active"`
	ExternalBaseSet bool   `json:"external_base_set"`
}

type notifyBindingCode struct {
	Code        string
	SessionID   string
	UserName    string
	ExpiresAtMS int64
}

// notifyBinding holds the encrypted Feishu webhook store and the one-time QR
// binding codes. The webhook exists in memory only between decryption and
// sender construction and is never logged or returned.
type notifyBinding struct {
	mu             sync.Mutex
	storePath      string
	key            []byte
	codes          []notifyBindingCode
	record         *notifySecretRecord
	outbox         *notify.Outbox
	senderFactory  NotifySenderFactory
	now            func() time.Time
	random         func([]byte) error
	deliveryActive bool
}

// loadNotifySecretKey reads the AES-256 key from the restricted file named by
// PANEL_SECRET_KEY_FILE. The file must be a regular non-symlink file holding
// exactly 32 raw bytes or their base64 encoding, with POSIX mode 0600.
func loadNotifySecretKey(path string) ([]byte, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("notify secret key file must be an absolute path")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("notify secret key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("notify secret key file must be a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("notify secret key file permissions must not grant group or other access")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("notify secret key file: %w", err)
	}
	if len(data) > 256 {
		return nil, errors.New("notify secret key file is too large")
	}
	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == notifySecretKeyBytes {
		return []byte(trimmed), nil
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := encoding.DecodeString(trimmed); err == nil && len(decoded) == notifySecretKeyBytes {
			return decoded, nil
		}
	}
	return nil, errors.New("notify secret key file must hold exactly 32 bytes or their base64 encoding")
}

func realFeishuSenderFactory(webhookURL string) notify.Sender {
	return &notify.FeishuSender{WebhookURL: webhookURL, AllowedHosts: notifyBindingAllowedHosts}
}

// newNotifyBinding loads and decrypts an existing store. A store that cannot
// be decrypted fails closed so the operator notices instead of silently
// losing delivery.
func newNotifyBinding(storePath string, key []byte, outbox *notify.Outbox, factory NotifySenderFactory, now func() time.Time) (*notifyBinding, error) {
	if factory == nil {
		factory = realFeishuSenderFactory
	}
	binding := &notifyBinding{
		storePath:     strings.TrimSpace(storePath),
		key:           key,
		outbox:        outbox,
		senderFactory: factory,
		now:           now,
		random:        randomBytes,
	}
	if binding.storePath == "" || len(key) != notifySecretKeyBytes {
		return binding, nil
	}
	if err := binding.load(); err != nil {
		return nil, err
	}
	binding.installSenderLocked()
	return binding, nil
}

// enabled reports whether a webhook can be stored: a store path, a key, and
// an outbox must all exist.
func (b *notifyBinding) enabled() bool {
	return b != nil && b.storePath != "" && len(b.key) == notifySecretKeyBytes && b.outbox != nil
}

func (b *notifyBinding) load() error {
	data, err := os.ReadFile(b.storePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("notify secret store: %w", err)
	}
	var record notifySecretRecord
	if err := strictjson.Decode(data, &record); err != nil {
		return fmt.Errorf("notify secret store: %w", err)
	}
	if record.Version != notifySecretFileVersion {
		return fmt.Errorf("notify secret store: unsupported version %d", record.Version)
	}
	webhookURL, err := b.decrypt(&record)
	if err != nil {
		return err
	}
	if _, err := notify.ValidateFeishuWebhookURL(webhookURL, notifyBindingAllowedHosts); err != nil {
		return errors.New("notify secret store: the stored webhook is no longer valid")
	}
	b.record = &record
	return nil
}

func (b *notifyBinding) decrypt(record *notifySecretRecord) (string, error) {
	nonce, err := base64.StdEncoding.DecodeString(record.Nonce)
	if err != nil || len(nonce) != notifySecretNonceBytes {
		return "", errors.New("notify secret store: invalid nonce")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(record.Ciphertext)
	if err != nil || len(ciphertext) == 0 || len(ciphertext) > maxNotifyWebhookBytes+16 {
		return "", errors.New("notify secret store: invalid ciphertext")
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return "", errors.New("notify secret store: key rejected")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", errors.New("notify secret store: cipher rejected")
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, []byte(notifySecretAAD))
	if err != nil {
		return "", errors.New("notify secret store: the store cannot be decrypted with this key")
	}
	return string(plaintext), nil
}

// installSenderLocked swaps the outbox sender. Without a record the outbox
// returns to dry-run delivery.
func (b *notifyBinding) installSenderLocked() {
	if b.outbox == nil {
		return
	}
	if b.record == nil {
		b.outbox.SetSender(nil)
		b.deliveryActive = false
		return
	}
	webhookURL, err := b.decrypt(b.record)
	if err != nil {
		b.outbox.SetSender(nil)
		b.deliveryActive = false
		return
	}
	b.outbox.SetSender(b.senderFactory(webhookURL))
	b.deliveryActive = true
}

func notifyFingerprint(webhookURL string) string {
	sum := sha256.Sum256([]byte(webhookURL))
	return hex.EncodeToString(sum[:notifyFingerprintHexBytes])
}

func (b *notifyBinding) randomHex(count int) (string, error) {
	buffer := make([]byte, count)
	if err := b.random(buffer); err != nil {
		return "", fmt.Errorf("notify binding: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// bind validates, encrypts, and persists a webhook, then installs the sender.
func (b *notifyBinding) bind(identity Identity, webhookURL string) (NotifyBindingStatus, error) {
	webhookURL = strings.TrimSpace(webhookURL)
	if len(webhookURL) > maxNotifyWebhookBytes {
		return NotifyBindingStatus{}, errors.New("notify binding: webhook is too long")
	}
	if _, err := notify.ValidateFeishuWebhookURL(webhookURL, notifyBindingAllowedHosts); err != nil {
		return NotifyBindingStatus{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	nonce := make([]byte, notifySecretNonceBytes)
	if err := b.random(nonce); err != nil {
		return NotifyBindingStatus{}, fmt.Errorf("notify binding: %w", err)
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return NotifyBindingStatus{}, errors.New("notify binding: key rejected")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return NotifyBindingStatus{}, errors.New("notify binding: cipher rejected")
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(webhookURL), []byte(notifySecretAAD))
	record := notifySecretRecord{
		Version:       notifySecretFileVersion,
		Nonce:         base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:    base64.StdEncoding.EncodeToString(ciphertext),
		Fingerprint:   notifyFingerprint(webhookURL),
		BoundAtMillis: b.now().UnixMilli(),
		BoundBy:       identity.Name,
	}
	lock, err := filelock.Acquire(b.storePath + ".lock")
	if err != nil {
		return NotifyBindingStatus{}, fmt.Errorf("notify binding: %w", err)
	}
	defer func() { _ = lock.Release() }()
	if err := writePrivateJSON(b.storePath, record); err != nil {
		return NotifyBindingStatus{}, fmt.Errorf("notify binding: %w", err)
	}
	b.record = &record
	b.codes = nil
	b.installSenderLocked()
	return b.statusLocked(), nil
}

// mintCode creates a one-time binding code for an authenticated admin. The
// code records the minting session and user so that only another session of
// the same user, typically the phone, can redeem it.
func (b *notifyBinding) mintCode(sessionID, userName string) (notifyBindingCode, error) {
	if sessionID == "" || userName == "" {
		return notifyBindingCode{}, errors.New("notify binding: an admin session is required to bind")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	nowMillis := b.now().UnixMilli()
	kept := make([]notifyBindingCode, 0, len(b.codes))
	for _, code := range b.codes {
		if code.ExpiresAtMS > nowMillis {
			kept = append(kept, code)
		}
	}
	for len(kept) >= maxNotifyBindingCodes {
		kept = kept[1:]
	}
	value, err := b.randomHex(32)
	if err != nil {
		return notifyBindingCode{}, err
	}
	code := notifyBindingCode{Code: value, SessionID: sessionID, UserName: userName, ExpiresAtMS: nowMillis + notifyBindingCodeLifetime.Milliseconds()}
	b.codes = append(kept, code)
	return code, nil
}

// redeemCode consumes a live code. The redeeming session must belong to the
// user who minted it; a second use, an expired code, or another user fails.
func (b *notifyBinding) redeemCode(code, sessionID, userName string) bool {
	if !validBindingCode(code) || userName == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	nowMillis := b.now().UnixMilli()
	for index, candidate := range b.codes {
		if candidate.Code == code {
			b.codes = append(b.codes[:index], b.codes[index+1:]...)
			return candidate.ExpiresAtMS > nowMillis && candidate.UserName == userName
		}
	}
	return false
}

func validBindingCode(code string) bool {
	if len(code) != 64 {
		return false
	}
	_, err := hex.DecodeString(code)
	return err == nil
}

func (b *notifyBinding) status() NotifyBindingStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statusLocked()
}

func (b *notifyBinding) statusLocked() NotifyBindingStatus {
	status := NotifyBindingStatus{Enabled: b.enabled()}
	if b.record != nil {
		status.Bound = true
		status.Fingerprint = b.record.Fingerprint
		status.BoundAtMillis = b.record.BoundAtMillis
		status.BoundBy = b.record.BoundBy
	}
	status.DeliveryActive = b.deliveryActive
	return status
}

type bindPageData struct {
	Enabled         bool
	ExternalBaseSet bool
	BindURL         string
	QRSVG           template.HTML
	ExpiresAtMillis int64
	Status          NotifyBindingStatus
	Code            string
	HasCode         bool
	CSRFToken       string
	HasKey          bool
}

func (s *Server) notifyBindingEnabled() bool {
	return s.confirmationEnabled() && s.binding.enabled()
}

func (s *Server) bindRateLimiterKey(identity Identity, r *http.Request) string {
	return confirmationRateLimitKey(identity, r)
}

func (s *Server) rejectNotifyBinding(w http.ResponseWriter, r *http.Request, identity Identity, statusCode int, code, message string) {
	_ = s.auditScopedOperation(r, identity, "notify-binding", "notify.bind", "feishu-webhook", "", "denied", nil, message)
	writeJSONError(w, r, statusCode, code, message)
}

// handleBindPage renders the binding page. Only an admin session sees a QR;
// Basic-authenticated admins and sessions without an external base URL get
// the direct-entry form only.
func (s *Server) handleBindPage(w http.ResponseWriter, r *http.Request) {
	identity := requestIdentity(r)
	if s.identityRole(identity) != RoleAdmin {
		writeRaw(w, r, http.StatusForbidden, "text/plain; charset=utf-8", []byte("forbidden\n"))
		return
	}
	record, hasSession := requestSession(r)
	data := bindPageData{
		Enabled:         s.notifyBindingEnabled(),
		ExternalBaseSet: s.externalBaseURL != "",
		Status:          s.binding.status(),
		CSRFToken:       record.CSRFToken,
		HasKey:          len(s.binding.key) == notifySecretKeyBytes,
	}
	if code := strings.TrimSpace(r.URL.Query().Get("code")); validBindingCode(code) {
		data.Code = code
		data.HasCode = true
	}
	if data.Enabled && data.ExternalBaseSet && !data.HasCode && hasSession {
		if code, err := s.binding.mintCode(record.ID, record.Name); err == nil {
			data.BindURL = s.externalBaseURL + "/bind?code=" + code.Code
			data.ExpiresAtMillis = code.ExpiresAtMS
			if qrCode, err := qr.EncodeBytes([]byte(data.BindURL)); err == nil {
				if svg, err := qr.RenderSVG(qrCode, qr.DefaultModuleScale, qr.DefaultQuietZone); err == nil {
					data.QRSVG = template.HTML(svg)
				}
			}
		}
	}
	s.renderPage(w, r, http.StatusOK, pageData{
		Title:       "Feishu webhook",
		Heading:     "Bind the Feishu webhook",
		Description: "Bind the Feishu custom-bot webhook used to deliver confirmed alerts. The value is encrypted at rest, never shown again, and only its fingerprint is displayed.",
		Page:        "notify-bind",
		Content:     "notify-bind",
		Role:        roleLabel(identity),
		Session:     hasSession,
		SessionCSRF: record.CSRFToken,
		Bind:        &data,
	})
}

// handleNotifyWebhookPost binds a webhook through a one-time code from the
// phone flow or the session CSRF token from direct entry. The value is
// never echoed; only the fingerprint and binding time are returned.
func (s *Server) handleNotifyWebhookPost(w http.ResponseWriter, r *http.Request) {
	identity := requestIdentity(r)
	if !s.notifyBindingEnabled() {
		writeJSONError(w, r, http.StatusServiceUnavailable, "notify_binding_disabled", "webhook binding is not enabled on this panel")
		return
	}
	if s.identityRole(identity) != RoleAdmin {
		s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "forbidden", "the admin role is required to bind the webhook")
		return
	}
	if s.bindLimiter != nil {
		if allowed, retryAfter := s.bindLimiter.allow(s.bindRateLimiterKey(identity, r), s.now()); !allowed {
			w.Header().Set("Retry-After", formatRetryAfter(retryAfter))
			s.rejectNotifyBinding(w, r, identity, http.StatusTooManyRequests, "rate_limited", "too many binding requests; retry later")
			return
		}
	}
	if !requestSameOrigin(r) {
		s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "cross_origin_rejected", "cross-origin binding requests are rejected")
		return
	}
	values, ok := parseSessionForm(w, r, "code", "csrf_token", "webhook")
	if !ok {
		return
	}
	record, hasSession := requestSession(r)
	code := strings.TrimSpace(values["code"])
	csrfToken := strings.TrimSpace(values["csrf_token"])
	switch {
	case code != "" && csrfToken == "":
		if !hasSession {
			s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "session_required", "a logged-in admin session is required to redeem a binding code")
			return
		}
		if !s.binding.redeemCode(code, record.ID, record.Name) {
			s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "invalid_binding_code", "the binding code is invalid, expired, already used, or was minted for another user")
			return
		}
	case csrfToken != "" && code == "":
		if !hasSession {
			s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "session_required", "a logged-in admin session is required to bind directly")
			return
		}
		if !constantTimeEqual(record.CSRFToken, csrfToken) {
			s.rejectNotifyBinding(w, r, identity, http.StatusForbidden, "invalid_csrf", "binding CSRF token is missing or invalid")
			return
		}
	default:
		s.rejectNotifyBinding(w, r, identity, http.StatusBadRequest, "invalid_form", "exactly one of code or csrf_token is required")
		return
	}
	status, err := s.binding.bind(identity, values["webhook"])
	if err != nil {
		s.rejectNotifyBinding(w, r, identity, http.StatusBadRequest, "invalid_webhook", "the webhook must be an https Feishu or Lark URL on port 443 without query, fragment, or user info")
		return
	}
	output := []string{
		"fingerprint=" + status.Fingerprint,
		fmt.Sprintf("bound_at_millis=%d", status.BoundAtMillis),
		"delivery_active=" + fmt.Sprintf("%t", status.DeliveryActive),
	}
	if err := s.auditScopedOperation(r, identity, "notify-binding", "notify.bind", "feishu-webhook", "", "ok", output, ""); err != nil {
		writeJSONError(w, r, http.StatusInternalServerError, "audit_unavailable", "the webhook was bound but the operation audit record could not be appended")
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"status":          "bound",
		"fingerprint":     status.Fingerprint,
		"bound_at_millis": status.BoundAtMillis,
		"delivery_active": status.DeliveryActive,
	})
}

// handleNotifyWebhookStatus returns binding status without the value.
func (s *Server) handleNotifyWebhookStatus(w http.ResponseWriter, r *http.Request) {
	identity := requestIdentity(r)
	if s.identityRole(identity) != RoleAdmin {
		writeJSONError(w, r, http.StatusForbidden, "forbidden", "the admin role is required to read the webhook binding status")
		return
	}
	status := s.binding.status()
	status.ExternalBaseSet = s.externalBaseURL != ""
	writeJSON(w, r, http.StatusOK, status)
}

func constantTimeEqual(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}
