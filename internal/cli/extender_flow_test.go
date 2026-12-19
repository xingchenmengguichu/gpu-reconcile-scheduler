package cli

import (
	"testing"
	"time"
)

func TestBuildFlowConfigWiresTimeoutForFileSources(t *testing.T) {
	cfg, err := buildFlowConfig("", "", "", 7*time.Second, "reservations.json", "notifications.json", "topology.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.Timeout != 7*time.Second || cfg.Leases != nil {
		t.Fatalf("config=%+v", cfg)
	}
	if _, err := buildFlowConfig("", "", "", 0, "reservations.json", "", ""); err == nil {
		t.Fatal("zero flow timeout accepted")
	}
	cfg, err = buildFlowConfig("", "", "", time.Second, "", "", "")
	if err != nil || cfg != nil {
		t.Fatalf("empty flow config=%+v err=%v", cfg, err)
	}
}
