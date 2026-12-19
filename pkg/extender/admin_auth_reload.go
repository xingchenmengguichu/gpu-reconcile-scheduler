package extender

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const defaultAdminAuthReloadInterval = 2 * time.Second

type adminCredentialSnapshot struct {
	credentials []adminCredential
}

type adminAuthFileState struct {
	kind    string
	sum     [32]byte
	errText string
}

// adminAuthReloader holds the active admin credentials behind an immutable
// atomic snapshot. Reload reads are serialized; requests only load the
// snapshot, so a successful reload swaps identities atomically and a rejected
// reload leaves the previous identities serving.
type adminAuthReloader struct {
	path        string
	adminToken  string
	ingestToken string

	mu          sync.Mutex
	snapshot    atomic.Pointer[adminCredentialSnapshot]
	hasObserved bool
	observed    adminAuthFileState
}

func newAdminAuthReloader(path, adminToken, ingestToken string) (*adminAuthReloader, error) {
	data, err := readAdminAuthConfigFile(path)
	if err != nil {
		return nil, err
	}
	config, err := ParseAdminAuthConfig(data)
	if err != nil {
		return nil, err
	}
	credentials, err := buildAdminCredentials(adminToken, ingestToken, config)
	if err != nil {
		return nil, err
	}
	reloader := &adminAuthReloader{
		path:        path,
		adminToken:  adminToken,
		ingestToken: ingestToken,
	}
	reloader.snapshot.Store(&adminCredentialSnapshot{credentials: credentials})
	reloader.observed = adminAuthFileState{kind: "content", sum: sha256.Sum256(data)}
	reloader.hasObserved = true
	return reloader, nil
}

func (r *adminAuthReloader) credentials() []adminCredential {
	snapshot := r.snapshot.Load()
	if snapshot == nil {
		return nil
	}
	return snapshot.credentials
}

// reloadIfChanged reads the configured file and applies a new identity set
// only when the observed content/error state changed. Invalid, missing, or
// unchanging content does not modify the active snapshot. Error messages never
// include token values.
func (r *adminAuthReloader) reloadIfChanged() (bool, error) {
	if r == nil {
		return false, fmt.Errorf("extender: admin auth reloader is nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	data, readErr := readAdminAuthConfigFile(r.path)
	var state adminAuthFileState
	if readErr != nil {
		state = adminAuthFileState{kind: "error", errText: readErr.Error()}
	} else {
		state = adminAuthFileState{kind: "content", sum: sha256.Sum256(data)}
	}
	if r.hasObserved && r.observed == state {
		return false, nil
	}
	r.observed = state
	r.hasObserved = true
	if readErr != nil {
		return true, readErr
	}
	config, err := ParseAdminAuthConfig(data)
	if err != nil {
		return true, err
	}
	credentials, err := buildAdminCredentials(r.adminToken, r.ingestToken, config)
	if err != nil {
		return true, err
	}
	r.snapshot.Store(&adminCredentialSnapshot{credentials: credentials})
	return true, nil
}

func (h *Handler) adminMuxWithReloadableAuthConfig(reloader *adminAuthReloader) http.Handler {
	return h.adminMux(reloader.credentials)
}

// watchAdminAuthConfig polls the admin auth config for content changes until
// ctx is canceled. Polling handles atomic Secret/ConfigMap remounts on hosts
// without relying on a platform-specific signal.
func watchAdminAuthConfig(ctx context.Context, reloader *adminAuthReloader, interval time.Duration) {
	if interval <= 0 {
		interval = defaultAdminAuthReloadInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			changed, err := reloader.reloadIfChanged()
			if err != nil {
				log.Printf("extender: admin auth config reload rejected; keeping previous identities: %v", err)
			} else if changed {
				log.Printf("extender: admin auth config reloaded")
			}
		}
	}
}
