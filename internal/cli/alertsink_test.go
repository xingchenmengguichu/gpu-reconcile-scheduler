package cli

import "testing"

func TestDecodeAlertPayloadFormats(t *testing.T) {
	legacy := []byte(`[{"status":"firing","labels":{"alertname":"Legacy"}}]`)
	alerts, err := decodeAlertPayload(legacy)
	if err != nil || len(alerts) != 1 || alerts[0]["labels"].(map[string]any)["alertname"] != "Legacy" {
		t.Fatalf("legacy payload = %#v, %v", alerts, err)
	}

	envelope := []byte(`{"status":"firing","alerts":[{"labels":{"alertname":"Webhook"}}]}`)
	alerts, err = decodeAlertPayload(envelope)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("envelope payload = %#v, %v", alerts, err)
	}
	if alerts[0]["status"] != "firing" {
		t.Fatalf("envelope status = %#v", alerts[0]["status"])
	}

	if _, err := decodeAlertPayload([]byte("")); err == nil {
		t.Fatal("empty payload should fail")
	}
	if _, err := decodeAlertPayload([]byte("{")); err == nil {
		t.Fatal("invalid JSON should fail")
	}
}
