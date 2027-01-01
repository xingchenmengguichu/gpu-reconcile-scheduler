package notify

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
)

var (
	ErrConfirmationNotFound = errors.New("notify: alert confirmation not found")
	ErrConfirmationExpired  = errors.New("notify: alert confirmation expired")
	ErrConfirmationUsed     = errors.New("notify: alert confirmation already used")
	ErrConfirmationRole     = errors.New("notify: role cannot confirm this alert")
)

const confirmationDefaultTTLMillis int64 = 5 * 60 * 1000

// Confirmation is one short-lived, single-use alert confirmation record. The
// raw handle is returned once to the caller and only its SHA-256 hash is
// persisted in the local confirmation file.
type Confirmation struct {
	HandleHash        string `json:"handle_hash"`
	Alert             Alert  `json:"alert"`
	RequiredRole      string `json:"required_role"`
	IdempotencyKey    string `json:"idempotency_key"`
	CreatedAtMillis   int64  `json:"created_at_millis"`
	ExpiresAtMillis   int64  `json:"expires_at_millis"`
	Status            string `json:"status"`
	ConfirmedBy       string `json:"confirmed_by,omitempty"`
	ConfirmedAtMillis int64  `json:"confirmed_at_millis,omitempty"`
	OutboxEnqueued    bool   `json:"outbox_enqueued,omitempty"`
}

type confirmationFile struct {
	Records []Confirmation `json:"records"`
}

var confirmationMu sync.Mutex

func hashConfirmationHandle(handle string) string {
	digest := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(digest[:])
}

func loadConfirmations(path string) ([]Confirmation, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("notify: confirmation file path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Confirmation{}, nil
		}
		return nil, fmt.Errorf("notify: read confirmation file: %w", err)
	}
	var file confirmationFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("notify: decode confirmation file: %w", err)
	}
	if file.Records == nil {
		file.Records = []Confirmation{}
	}
	return file.Records, nil
}

func saveConfirmations(path string, records []Confirmation) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("notify: confirmation file path is required")
	}
	data, err := json.MarshalIndent(confirmationFile{Records: records}, "", "  ")
	if err != nil {
		return fmt.Errorf("notify: encode confirmation file: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("notify: create confirmation directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, "confirmations-*.json.tmp")
	if err != nil {
		return fmt.Errorf("notify: create confirmation temp: %w", err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("notify: chmod confirmation temp: %w", err)
	}
	if _, err := temp.Write(append(data, '\n')); err != nil {
		cleanup()
		return fmt.Errorf("notify: write confirmation file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("notify: sync confirmation file: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("notify: close confirmation file: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		cleanup()
		return fmt.Errorf("notify: replace confirmation file: %w", err)
	}
	if err := fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("notify: sync confirmation directory: %w", err)
	}
	return nil
}

func lockConfirmationStore(path string) (*filelock.Lock, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("notify: confirmation file path is required")
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("notify: lock confirmation store: %w", err)
	}
	return lock, nil
}

// CreateConfirmation generates a short-lived opaque action handle for an alert.
// The handle is not stored in plaintext; only its hash and the credential-free
// alert preview are persisted. ttlMillis <= 0 uses five minutes.
func CreateConfirmation(path string, alert Alert, requiredRole string, ttlMillis, nowMillis int64) (Confirmation, string, error) {
	alert.Normalize()
	if err := alert.Validate(); err != nil {
		return Confirmation{}, "", err
	}
	if nowMillis <= 0 {
		return Confirmation{}, "", errors.New("notify: confirmation time must be positive")
	}
	requiredRole = strings.ToLower(strings.TrimSpace(requiredRole))
	if requiredRole == "" {
		requiredRole = "operator"
	}
	switch requiredRole {
	case "viewer", "operator", "admin":
	default:
		return Confirmation{}, "", fmt.Errorf("notify: invalid required role %q", requiredRole)
	}
	if ttlMillis <= 0 {
		ttlMillis = confirmationDefaultTTLMillis
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Confirmation{}, "", fmt.Errorf("notify: generate confirmation handle: %w", err)
	}
	handle := base64.RawURLEncoding.EncodeToString(raw)
	record := Confirmation{
		HandleHash:      hashConfirmationHandle(handle),
		Alert:           alert,
		RequiredRole:    requiredRole,
		IdempotencyKey:  alert.EffectiveDedupeKey(),
		CreatedAtMillis: nowMillis,
		ExpiresAtMillis: nowMillis + ttlMillis,
		Status:          "pending",
	}
	confirmationMu.Lock()
	defer confirmationMu.Unlock()
	lock, err := lockConfirmationStore(path)
	if err != nil {
		return Confirmation{}, "", err
	}
	defer func() { _ = lock.Release() }()
	records, err := loadConfirmations(path)
	if err != nil {
		return Confirmation{}, "", err
	}
	records = append(records, record)
	if err := saveConfirmations(path, records); err != nil {
		return Confirmation{}, "", err
	}
	return record, handle, nil
}

// ConfirmationURL builds the panel confirmation URL for a QR payload. The URL
// contains only the opaque action handle; it never contains webhook or
// admission credentials.
func ConfirmationURL(baseURL, handle string) (string, error) {
	handle = strings.TrimSpace(handle)
	if handle == "" || len(handle) > 128 || strings.ContainsAny(handle, "\x00\r\n") {
		return "", errors.New("notify: invalid confirmation handle")
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("notify: invalid confirmation base URL")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/alerts/confirm"
	query := url.Values{}
	query.Set("action", handle)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// ConfirmationPreview is the credential-free view of one pending confirmation.
// It excludes the persisted handle hash and is safe to return to an
// authenticated panel preview after role authorization.
type ConfirmationPreview struct {
	Alert           Alert  `json:"alert"`
	RequiredRole    string `json:"required_role"`
	IdempotencyKey  string `json:"idempotency_key"`
	CreatedAtMillis int64  `json:"created_at_millis"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
	Status          string `json:"status"`
}

// PreviewConfirmationDetails resolves a handle without consuming it. It returns
// the alert, required role, idempotency key, and expiry metadata; unknown,
// expired, or used handles are rejected.
func PreviewConfirmationDetails(path, handle string, nowMillis int64) (ConfirmationPreview, error) {
	if nowMillis <= 0 {
		return ConfirmationPreview{}, errors.New("notify: confirmation time must be positive")
	}
	confirmationMu.Lock()
	defer confirmationMu.Unlock()
	lock, err := lockConfirmationStore(path)
	if err != nil {
		return ConfirmationPreview{}, err
	}
	defer func() { _ = lock.Release() }()
	records, err := loadConfirmations(path)
	if err != nil {
		return ConfirmationPreview{}, err
	}
	index := findConfirmation(records, handle)
	if index < 0 {
		return ConfirmationPreview{}, ErrConfirmationNotFound
	}
	record := records[index]
	if record.Status != "pending" {
		return ConfirmationPreview{}, ErrConfirmationUsed
	}
	if nowMillis >= record.ExpiresAtMillis {
		return ConfirmationPreview{}, ErrConfirmationExpired
	}
	return ConfirmationPreview{
		Alert:           record.Alert,
		RequiredRole:    record.RequiredRole,
		IdempotencyKey:  record.IdempotencyKey,
		CreatedAtMillis: record.CreatedAtMillis,
		ExpiresAtMillis: record.ExpiresAtMillis,
		Status:          record.Status,
	}, nil
}

// PreviewConfirmation resolves a handle without consuming it. It returns a
// copy of the alert preview and rejects unknown, expired, or used handles.
func PreviewConfirmation(path, handle string, nowMillis int64) (Alert, error) {
	preview, err := PreviewConfirmationDetails(path, handle, nowMillis)
	if err != nil {
		return Alert{}, err
	}
	return preview.Alert, nil
}

// ConfirmAlert consumes a pending handle once after validating role rank and
// queues the Feishu card into the local outbox. Duplicate confirmations and
// expired handles are rejected; the outbox dedupe key prevents double enqueue.
func ConfirmAlert(path, handle, actor, role string, nowMillis int64, outbox *Outbox) (Confirmation, error) {
	if nowMillis <= 0 {
		return Confirmation{}, errors.New("notify: confirmation time must be positive")
	}
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 128 || strings.ContainsAny(actor, "\x00\r\n") {
		return Confirmation{}, errors.New("notify: confirmation actor is required")
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if roleRank(role) == 0 {
		return Confirmation{}, ErrConfirmationRole
	}
	if outbox == nil {
		return Confirmation{}, errors.New("notify: outbox is required")
	}
	confirmationMu.Lock()
	defer confirmationMu.Unlock()
	lock, err := lockConfirmationStore(path)
	if err != nil {
		return Confirmation{}, err
	}
	defer func() { _ = lock.Release() }()
	records, err := loadConfirmations(path)
	if err != nil {
		return Confirmation{}, err
	}
	index := findConfirmation(records, handle)
	if index < 0 {
		return Confirmation{}, ErrConfirmationNotFound
	}
	record := &records[index]
	if record.Status != "pending" {
		return Confirmation{}, ErrConfirmationUsed
	}
	if nowMillis >= record.ExpiresAtMillis {
		return Confirmation{}, ErrConfirmationExpired
	}
	if roleRank(role) < roleRank(record.RequiredRole) {
		return Confirmation{}, ErrConfirmationRole
	}
	enqueued, err := QueueFeishuAlert(outbox, record.Alert)
	if err != nil {
		return Confirmation{}, err
	}
	record.Status = "confirmed"
	record.ConfirmedBy = actor
	record.ConfirmedAtMillis = nowMillis
	record.OutboxEnqueued = enqueued
	if err := saveConfirmations(path, records); err != nil {
		return Confirmation{}, err
	}
	result := *record
	return result, nil
}

func findConfirmation(records []Confirmation, handle string) int {
	if strings.TrimSpace(handle) == "" {
		return -1
	}
	hash := hashConfirmationHandle(handle)
	for index := range records {
		if records[index].HandleHash == hash {
			return index
		}
	}
	return -1
}

func roleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "viewer":
		return 1
	case "operator":
		return 2
	case "admin":
		return 3
	default:
		return 0
	}
}

// ConfirmationQRPayload returns the URL that a QR renderer should encode. It
// intentionally accepts only an opaque handle and base URL; no secret or
// credential argument exists in this API.
func ConfirmationQRPayload(baseURL, handle string) (string, error) {
	return ConfirmationURL(baseURL, handle)
}
