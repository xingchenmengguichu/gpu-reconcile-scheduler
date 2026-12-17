package config

import (
	"testing"
	"time"
)

func TestValidateRejectsSubMillisecondMaxAge(t *testing.T) {
	cfg := Default()
	cfg.Telemetry.MaxAge = Duration(500 * time.Microsecond)
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted positive sub-millisecond max_age")
	}
	cfg.Telemetry.MaxAge = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero max_age should be valid: %v", err)
	}
}
