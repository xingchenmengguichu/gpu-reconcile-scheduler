package admission

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestNewHandlerRejectsDisabledGateWithStrictOptions(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Config{
		"freshness": {
			RequireFreshness: true,
			Gate:             reconcile.Gate{Disabled: true, MaxAgeMillis: 1000},
		},
		"fresh activation": {
			RequireFreshActivation: true,
			Gate:                   reconcile.Gate{Disabled: true, MaxAgeMillis: 1000},
			Cards:                  staticCards{{ID: "card-a", Node: "node-a"}},
		},
		"activation window": {
			RequireActivationWindow: true,
			Gate:                    reconcile.Gate{Disabled: true, MaxAgeMillis: 1000},
		},
		"slice accounting": {
			Gate: reconcile.Gate{Disabled: true, MaxAgeMillis: 1000, RequireSliceAccounting: true},
		},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			cfg.Store = store
			cfg.AllowRequestCards = false
			if cfg.Cards == nil {
				cfg.AllowRequestCards = true
			}
			if _, err := NewHandler(cfg); err == nil || !strings.Contains(err.Error(), "Gate.Disabled") {
				t.Fatalf("NewHandler error = %v, want Gate.Disabled rejection", err)
			}
		})
	}
}
