package client

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestClientActivationRejectionHelpers(t *testing.T) {
	server := responseServer(t, http.StatusConflict, `{"error":"activation: gate: stale_telemetry","code":"activation_rejected"}`)
	_, err := server.ActivateWithRequestID(context.Background(), "lease-1", "activate-1")
	if err == nil {
		t.Fatal("ActivateWithRequestID succeeded on 409 activation_rejected")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusConflict || !apiErr.IsActivationRejected() || !apiErr.IsRejection() {
		t.Fatalf("APIError = %+v, want 409 activation rejection", apiErr)
	}
	if !IsActivationRejected(err) || IsActivationCardSourceUnavailable(err) {
		t.Fatalf("IsActivationRejected(err) = %v, want true", IsActivationRejected(err))
	}

	unavailable := responseServer(t, http.StatusServiceUnavailable, `{"error":"activation: card source: unavailable","code":"activation_card_source_unavailable"}`)
	_, err = unavailable.ActivateWithRequestID(context.Background(), "lease-1", "activate-1")
	if err == nil || !IsActivationCardSourceUnavailable(err) || IsActivationRejected(err) {
		t.Fatalf("card source unavailable error = %v, want activation_card_source_unavailable", err)
	}
	if IsRejection(err) {
		t.Fatalf("card source unavailable error classified as scheduling rejection: %v", err)
	}

	window := responseServer(t, http.StatusConflict, `{"error":"activation after scheduled end","code":"activation_window_elapsed"}`)
	_, err = window.ActivateWithRequestID(context.Background(), "lease-1", "activate-window")
	if err == nil || !IsActivationWindowElapsed(err) {
		t.Fatalf("activation window error = %v, want activation_window_elapsed", err)
	}
	if IsActivationRejected(err) || IsActivationCardSourceUnavailable(err) {
		t.Fatalf("activation window error confused with freshness rejection: %v", err)
	}
}
