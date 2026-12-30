package extender

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func writeTestCertificate(t *testing.T, dir string) (string, string, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, cert
}

func TestServeAdminTLS(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, cert := writeTestCertificate(t, dir)
	handler := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	server := newAdminServer(addr, handler.AdminMux("secret"))
	errCh := make(chan error, 1)
	go func() { errCh <- serveAdmin(server, certPath, keyPath) }()
	defer func() { _ = server.Close() }()

	pool := x509.NewCertPool()
	pool.AddCert(cert)
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			ServerName: "127.0.0.1",
			MinVersion: tls.VersionTLS12,
		}},
	}
	var lastErr error
	ready := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("https://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("admin healthz status = %d", resp.StatusCode)
			}
			ready = true
			break
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		select {
		case serveErr := <-errCh:
			t.Fatalf("admin TLS server stopped: %v (last request error: %v)", serveErr, lastErr)
		default:
		}
		t.Fatalf("admin TLS did not become ready: %v", lastErr)
	}
	for _, path := range []string{"/healthz", "/ui"} {
		resp, err := client.Get("https://" + addr + path)
		if err != nil {
			t.Fatalf("admin TLS GET %s: %v", path, err)
		}
		resp.Body.Close()
		for header, want := range map[string]string{
			"Strict-Transport-Security":    "max-age=31536000",
			"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
			"Cross-Origin-Resource-Policy": "same-origin",
			"X-Content-Type-Options":       "nosniff",
		} {
			if got := resp.Header.Get(header); got != want {
				t.Errorf("TLS admin GET %s header %s = %q, want %q", path, header, got, want)
			}
		}
	}
	plain := &http.Client{Timeout: time.Second}
	if resp, err := plain.Get("http://" + addr + "/healthz"); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatal("plain HTTP request succeeded against the admin TLS listener")
		}
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunRejectsAdminTLSFlagErrors(t *testing.T) {
	if err := Run(Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminToken: "secret", AdminTLSCert: "cert.pem"}); err == nil {
		t.Fatal("Run accepted admin TLS cert without key")
	}
	if err := Run(Options{Addr: "127.0.0.1:0", AdminTLSCert: "cert.pem", AdminTLSKey: "key.pem"}); err == nil {
		t.Fatal("Run accepted admin TLS options without admin address")
	}
}
