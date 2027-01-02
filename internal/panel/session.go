package panel

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	sessionCookieName  = "gpu_reconcile_panel_session"
	sessionLifetime    = 8 * time.Hour
	maxSessions        = 64
	maxSessionForm     = 4 << 10
	sessionFileVer     = 1
	sessionIDBytes     = 32
	defaultLoginRate   = 5
	defaultLoginWindow = time.Minute
	overviewPath       = "/overview"
	bindPath           = "/bind"
)

// randomBytes fills buffer from the cryptographic random source.
func randomBytes(buffer []byte) error {
	_, err := rand.Read(buffer)
	return err
}

type sessionRecord struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Role            string `json:"role"`
	CSRFToken       string `json:"csrf_token"`
	CreatedAtMillis int64  `json:"created_at_millis"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
}

type sessionFile struct {
	Version  int             `json:"version"`
	Sessions []sessionRecord `json:"sessions"`
}

type sessionContextKey struct{}

// sessionStore keeps opaque browser sessions in a 0600 file so that logout
// and expiry survive a restart. The file is credential-equivalent to the RBAC
// file: anyone who can read it can use the cookies it lists. Sessions are
// single-host, single-process state.
type sessionStore struct {
	mu      sync.Mutex
	path    string
	now     func() time.Time
	random  func([]byte) error
	records []sessionRecord
}

func newSessionStore(path string, now func() time.Time) (*sessionStore, error) {
	store := &sessionStore{path: path, now: now, random: randomBytes}
	if path == "" {
		return nil, nil
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	defer func() { _ = lock.Release() }()
	records, err := store.readFile()
	if err != nil {
		return nil, err
	}
	store.records = pruneSessions(records, now().UnixMilli())
	if err := store.writeFile(); err != nil {
		return nil, err
	}
	return store, nil
}

func pruneSessions(records []sessionRecord, nowMillis int64) []sessionRecord {
	kept := make([]sessionRecord, 0, len(records))
	for _, record := range records {
		if record.ExpiresAtMillis > nowMillis && validSessionID(record.ID) && record.Name != "" {
			kept = append(kept, record)
		}
	}
	return kept
}

func validSessionID(id string) bool {
	if len(id) != sessionIDBytes*2 {
		return false
	}
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == sessionIDBytes
}

// readFile parses the session file. A missing file is an empty store; any
// other read, decode, or version error fails closed.
func (s *sessionStore) readFile() ([]sessionRecord, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("session store: %w", err)
	}
	var file sessionFile
	if err := strictjson.Decode(data, &file); err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	if file.Version != sessionFileVer {
		return nil, fmt.Errorf("session store: unsupported version %d", file.Version)
	}
	for _, record := range file.Sessions {
		if !validSessionID(record.ID) {
			return nil, errors.New("session store: invalid session identifier")
		}
	}
	return file.Sessions, nil
}

// writeFile replaces the session file atomically with mode 0600.
func (s *sessionStore) writeFile() error {
	if s.path == "" {
		return nil
	}
	if err := writePrivateJSON(s.path, sessionFile{Version: sessionFileVer, Sessions: s.records}); err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	return nil
}

func (s *sessionStore) randomHex() (string, error) {
	buffer := make([]byte, sessionIDBytes)
	if err := s.random(buffer); err != nil {
		return "", fmt.Errorf("session store: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// create mints a session for an authenticated identity, evicting expired and
// then the oldest sessions above the bound.
func (s *sessionStore) create(identity Identity) (sessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowMillis := s.now().UnixMilli()
	s.records = pruneSessions(s.records, nowMillis)
	for len(s.records) >= maxSessions {
		s.records = s.records[1:]
	}
	id, err := s.randomHex()
	if err != nil {
		return sessionRecord{}, err
	}
	csrfToken, err := s.randomHex()
	if err != nil {
		return sessionRecord{}, err
	}
	record := sessionRecord{
		ID:              id,
		Name:            identity.Name,
		Role:            roleLabel(identity),
		CSRFToken:       csrfToken,
		CreatedAtMillis: nowMillis,
		ExpiresAtMillis: nowMillis + sessionLifetime.Milliseconds(),
	}
	s.records = append(s.records, record)
	if err := s.writeFile(); err != nil {
		s.records = s.records[:len(s.records)-1]
		return sessionRecord{}, err
	}
	return record, nil
}

// lookup returns the live session behind a cookie value.
func (s *sessionStore) lookup(id string) (sessionRecord, bool) {
	if !validSessionID(id) {
		return sessionRecord{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nowMillis := s.now().UnixMilli()
	for _, record := range s.records {
		if subtle.ConstantTimeCompare([]byte(record.ID), []byte(id)) == 1 {
			if record.ExpiresAtMillis <= nowMillis {
				return sessionRecord{}, false
			}
			return record, true
		}
	}
	return sessionRecord{}, false
}

// delete removes one session; a missing session is not an error.
func (s *sessionStore) delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]sessionRecord, 0, len(s.records))
	for _, record := range s.records {
		if record.ID != id {
			kept = append(kept, record)
		}
	}
	s.records = kept
	return s.writeFile()
}

func (s *sessionStore) current(r *http.Request) (sessionRecord, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return sessionRecord{}, false
	}
	return s.lookup(cookie.Value)
}

func withSession(ctx context.Context, record sessionRecord) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, record)
}

func requestSession(r *http.Request) (sessionRecord, bool) {
	record, ok := r.Context().Value(sessionContextKey{}).(sessionRecord)
	return record, ok
}

func identityFromSession(record sessionRecord) Identity {
	return Identity{Name: record.Name, Role: Role(record.Role)}
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    id,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

// validSessionNext accepts only a local /bind path for the post-login target
// and falls back to the overview page.
func validSessionNext(next string) string {
	next = strings.TrimSpace(next)
	if next == bindPath || strings.HasPrefix(next, bindPath+"?") {
		if !strings.ContainsAny(next, "\r\n\\") && !strings.Contains(next, "//") {
			return next
		}
	}
	return overviewPath
}

func (s *Server) sessionsEnabled() bool {
	return s.sessions != nil && s.rbac != nil
}

// auditSessionOperation records login and logout attempts in the operations
// log under the panel-session scope.
func (s *Server) auditSessionOperation(r *http.Request, identity Identity, action, status string, output []string, errText string) error {
	return s.auditScopedOperation(r, identity, "panel-session", action, "session", "", status, output, errText)
}

func parseSessionForm(w http.ResponseWriter, r *http.Request, allowed ...string) (map[string]string, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		writeJSONError(w, r, http.StatusUnsupportedMediaType, "invalid_content_type", "session requests must use application/x-www-form-urlencoded")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSessionForm)
	if err := r.ParseForm(); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeJSONError(w, r, http.StatusRequestEntityTooLarge, "form_too_large", "session form is too large")
		} else {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_form", "session form could not be decoded")
		}
		return nil, false
	}
	permitted := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		permitted[name] = struct{}{}
	}
	values := make(map[string]string, len(r.PostForm))
	for name, entries := range r.PostForm {
		if _, ok := permitted[name]; !ok || len(entries) != 1 {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_form", "session form contains an unknown or repeated field")
			return nil, false
		}
		values[name] = entries[0]
	}
	return values, true
}

// handleSessionLoginPage serves the only unauthenticated page. An existing
// session continues to the overview, except that a valid bind target is served
// directly, so no request value ever reaches a Location header.
func (s *Server) handleSessionLoginPage(w http.ResponseWriter, r *http.Request) {
	if !s.sessionsEnabled() {
		s.serveNotFound(w, r)
		return
	}
	if record, ok := s.sessions.current(r); ok {
		target := r.URL.Query().Get("next")
		if validSessionNext(target) == target && strings.HasPrefix(target, bindPath) {
			r = r.WithContext(withSession(withIdentity(r.Context(), identityFromSession(record)), record))
			r.URL.Path = bindPath
			r.URL.RawQuery = strings.TrimPrefix(target[len(bindPath):], "?")
			s.handleBindPage(w, r)
			return
		}
		w.Header().Set("Location", overviewPath)
		writeRaw(w, r, http.StatusSeeOther, "text/plain; charset=utf-8", []byte("redirect\n"))
		return
	}
	next := validSessionNext(r.URL.Query().Get("next"))
	s.renderPage(w, r, http.StatusOK, pageData{
		Title:       "Log in",
		Heading:     "Log in",
		Description: "Enter the local panel user name and password. The session lasts eight hours, is HttpOnly and SameSite=Strict, and can be ended from the navigation bar.",
		Page:        "session-login",
		Content:     "session-login",
		Role:        "anonymous",
		LoginNext:   next,
	})
}

// handleSessionLogin verifies the posted name and password, mints a session,
// and answers JSON so the browser script can navigate.
func (s *Server) handleSessionLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sessionsEnabled() {
		s.serveNotFound(w, r)
		return
	}
	anonymous := Identity{Name: "anonymous", Role: Role("anonymous")}
	if !requestSameOrigin(r) {
		_ = s.auditSessionOperation(r, anonymous, "session.login", "denied", nil, "cross-origin login request")
		writeJSONError(w, r, http.StatusForbidden, "cross_origin_rejected", "cross-origin login requests are rejected")
		return
	}
	if s.loginLimiter != nil {
		if allowed, retryAfter := s.loginLimiter.allow("login|"+requestClientHost(r), s.now()); !allowed {
			w.Header().Set("Retry-After", formatRetryAfter(retryAfter))
			_ = s.auditSessionOperation(r, anonymous, "session.login", "denied", nil, "login rate limited")
			writeJSONError(w, r, http.StatusTooManyRequests, "rate_limited", "too many login attempts; retry later")
			return
		}
	}
	values, ok := parseSessionForm(w, r, "name", "password", "next")
	if !ok {
		return
	}
	name := strings.TrimSpace(values["name"])
	identity, verified := s.rbac.VerifyPassword(name, values["password"])
	if !verified {
		_ = s.auditSessionOperation(r, Identity{Name: s.redact(sanitizeDetail(name, 128)), Role: "anonymous"}, "session.login", "denied", nil, "invalid credentials")
		writeJSONError(w, r, http.StatusUnauthorized, "invalid_credentials", "the user name or password is incorrect")
		return
	}
	record, err := s.sessions.create(identity)
	if err != nil {
		_ = s.auditSessionOperation(r, identity, "session.login", "error", nil, "session store unavailable")
		writeJSONError(w, r, http.StatusServiceUnavailable, "session_unavailable", "the session store is unavailable")
		return
	}
	setSessionCookie(w, r, record.ID, int(sessionLifetime/time.Second))
	if err := s.auditSessionOperation(r, identity, "session.login", "ok", []string{"expires_at_millis=" + fmt.Sprintf("%d", record.ExpiresAtMillis)}, ""); err != nil {
		writeJSONError(w, r, http.StatusInternalServerError, "audit_unavailable", "the session was created but the operation audit record could not be appended")
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"status": "ok", "next": validSessionNext(values["next"]), "role": string(identity.Role)})
}

// handleSessionLogout revokes the current session after checking its CSRF
// token and clears the cookie.
func (s *Server) handleSessionLogout(w http.ResponseWriter, r *http.Request) {
	if !s.sessionsEnabled() {
		s.serveNotFound(w, r)
		return
	}
	record, ok := requestSession(r)
	if !ok {
		writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "no active session")
		return
	}
	identity := identityFromSession(record)
	if !requestSameOrigin(r) {
		_ = s.auditSessionOperation(r, identity, "session.logout", "denied", nil, "cross-origin logout request")
		writeJSONError(w, r, http.StatusForbidden, "cross_origin_rejected", "cross-origin logout requests are rejected")
		return
	}
	values, ok := parseSessionForm(w, r, "csrf_token")
	if !ok {
		return
	}
	if subtle.ConstantTimeCompare([]byte(record.CSRFToken), []byte(strings.TrimSpace(values["csrf_token"]))) != 1 {
		_ = s.auditSessionOperation(r, identity, "session.logout", "denied", nil, "invalid csrf token")
		writeJSONError(w, r, http.StatusForbidden, "invalid_csrf", "logout CSRF token is missing or invalid")
		return
	}
	if err := s.sessions.delete(record.ID); err != nil {
		_ = s.auditSessionOperation(r, identity, "session.logout", "error", nil, "session store unavailable")
		writeJSONError(w, r, http.StatusServiceUnavailable, "session_unavailable", "the session store is unavailable")
		return
	}
	setSessionCookie(w, r, "", -1)
	_ = s.auditSessionOperation(r, identity, "session.logout", "ok", nil, "")
	writeJSON(w, r, http.StatusOK, map[string]any{"status": "logged_out"})
}
