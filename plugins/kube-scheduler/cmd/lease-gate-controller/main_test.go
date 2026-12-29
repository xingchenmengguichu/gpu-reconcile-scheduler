package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunValidatesRequiredFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "no mode", want: "-admission-url or -webhook-listen is required"},
		{name: "controller without card", args: []string{"-admission-url", "http://127.0.0.1:1"}, want: "-card is required"},
		{name: "webhook without tls certificate", args: []string{"-webhook-listen", "127.0.0.1:0"}, want: "-webhook-cert"},
		{name: "webhook without tls key", args: []string{"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem"}, want: "-webhook-key"},
		{name: "retry base exceeds max", args: []string{"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-retry-base", "2s", "-retry-max", "1s"}, want: "-retry-base"},
		{name: "once with webhook", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-once",
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
		}, want: "-once cannot be combined"},
		{name: "negative unscheduled timeout", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-unscheduled-timeout=-1s",
		}, want: "-unscheduled-timeout must be >= 0"},
		{name: "sub-millisecond unscheduled timeout", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-unscheduled-timeout=1ns",
		}, want: "at least 1ms"},
		{name: "unscheduled timeout in webhook-only mode", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-unscheduled-timeout=1s",
		}, want: "requires controller mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run(%v) error = %v, want substring %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestServeWebhookRejectsMissingTLSFiles(t *testing.T) {
	dir := t.TempDir()
	err := serveWebhook(context.Background(), "127.0.0.1:0", filepath.Join(dir, "missing.crt"), filepath.Join(dir, "missing.key"))
	if err == nil || !strings.Contains(err.Error(), "webhook TLS certificate") {
		t.Fatalf("serveWebhook error = %v, want TLS certificate error", err)
	}
}

func TestConvertPodRejectsInvalidGPUAnnotations(t *testing.T) {
	pod := gatedGPUPod("gpu-pod", "uid-convert")
	pod.Annotations["gpu-reconcile/slices"] = "-1"
	if _, err := convertPod(pod); err == nil {
		t.Fatal("convertPod accepted a negative slices annotation")
	}
}
