package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func runTelemetry(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, "usage: gpu-reconcile-scheduler telemetry collect -input <csv|-> -output <file> [-sampled-at <unix-ms>]")
		return 0
	}
	if len(args) == 0 || args[0] != "collect" {
		fmt.Fprintln(stderr, "usage: gpu-reconcile-scheduler telemetry collect -input <csv|-> -output <file> [-sampled-at <unix-ms>]")
		return 2
	}
	fs := flag.NewFlagSet("telemetry collect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "-", "nvidia-smi CSV file, or - for stdin")
	output := fs.String("output", "", "snapshot output file")
	node := fs.String("node", "", "node name")
	form := fs.String("form", "timeslice", "sharing form")
	slices := fs.Int("slice-count", 4, "slice count per card")
	sampledAt := fs.Int64("sampled-at", 0, "sample timestamp in Unix milliseconds; defaults to the current time captured before reading input")
	declaredFile := fs.String("declared-file", "", "optional allocator view: declared_free_mib and used_slices per card")
	declaredSource := fs.String("declared-source", "", "explicit declared-channel source: static-capacity or allocator; empty preserves declared-file or legacy source")
	dcgmURL := fs.String("dcgm-url", "", "optional Prometheus/DCGM exposition URL; replaces -input and requires -node")
	dcgmTokenEnv := fs.String("dcgm-token-env", "DCGM_HTTP_TOKEN", "environment variable holding the optional DCGM HTTP bearer token")
	dcgmCA := fs.String("dcgm-ca", "", "optional PEM CA bundle for an https -dcgm-url")
	dcgmTimeout := fs.Duration("dcgm-timeout", 10*time.Second, "DCGM HTTP request timeout")
	dcgmMaxBytes := fs.Int64("dcgm-max-bytes", 4<<20, "maximum DCGM HTTP response bytes")
	pushURL := fs.String("push-url", "", "admin telemetry endpoint; POST the snapshot after writing")
	pushCA := fs.String("push-ca", "", "optional PEM CA bundle for verifying an https -push-url")
	tokenEnv := fs.String("push-token-env", "EXTENDER_ADMIN_TOKEN", "environment variable holding the bearer token")
	pushTimeout := fs.Duration("push-timeout", 10*time.Second, "push request timeout")
	if err := fs.Parse(args[1:]); err != nil {
		return flagParseExit(err)
	}
	sampledAtSet := false
	inputSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "sampled-at":
			sampledAtSet = true
		case "input":
			inputSet = true
		}
	})
	if *dcgmURL != "" && inputSet {
		fmt.Fprintln(stderr, "telemetry collect: -dcgm-url cannot be combined with -input")
		return 2
	}
	if *dcgmURL != "" && sampledAtSet {
		fmt.Fprintln(stderr, "telemetry collect: -dcgm-url cannot be combined with -sampled-at")
		return 2
	}
	// Capture the default sample time before opening or reading the input so a
	// slow read can only overstate sample age, never make old data look fresh.
	capturedAt := time.Now().UnixMilli()
	stamp := capturedAt
	if sampledAtSet {
		if *sampledAt <= 0 {
			fmt.Fprintln(stderr, "telemetry collect: -sampled-at must be > 0")
			return 2
		}
		if *sampledAt > capturedAt {
			fmt.Fprintln(stderr, "telemetry collect: -sampled-at must not be in the future")
			return 2
		}
		stamp = *sampledAt
	}
	if *output == "" {
		fmt.Fprintln(stderr, "telemetry collect: -output is required")
		return 2
	}
	if *slices <= 0 {
		fmt.Fprintln(stderr, "telemetry collect: -slice-count must be > 0")
		return 2
	}
	if strings.TrimSpace(*node) == "" {
		fmt.Fprintln(stderr, "telemetry collect: -node is required")
		return 2
	}
	var push *preparedPush
	if *pushURL != "" {
		if *pushTimeout <= 0 {
			fmt.Fprintln(stderr, "telemetry collect: -push-timeout must be > 0")
			return 2
		}
		prepared, err := preparePush(*pushURL, *node, os.Getenv(*tokenEnv), *pushCA, *pushTimeout)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		push = prepared
	}
	var snapshot telemetry.Snapshot
	if *dcgmURL != "" {
		if *dcgmTimeout <= 0 {
			fmt.Fprintln(stderr, "telemetry collect: -dcgm-timeout must be > 0")
			return 2
		}
		client, err := telemetryHTTPClient(*dcgmCA, *dcgmTimeout)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		source, err := telemetry.NewHTTPSource(telemetry.HTTPSourceConfig{
			URL: *dcgmURL, Node: *node, Form: *form, SliceCount: *slices,
			Token: os.Getenv(*dcgmTokenEnv), Client: client,
			MaxBytes: *dcgmMaxBytes, NowMillis: capturedAt,
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_, snapshot, err = source.Fetch(context.Background())
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else {
		var reader io.Reader = os.Stdin
		if *input != "-" {
			file, err := os.Open(*input)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			defer file.Close()
			reader = file
		}
		data, err := io.ReadAll(io.LimitReader(reader, (4<<20)+1))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if len(data) > 4<<20 {
			fmt.Fprintln(stderr, "telemetry collect: input exceeds 4 MiB")
			return 1
		}
		snapshot, err = telemetry.ParseAt(string(data), *node, *form, *slices, stamp)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if *declaredFile != "" {
		view, err := telemetry.LoadDeclared(*declaredFile)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := telemetry.ApplyDeclared(&snapshot, view); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if *declaredSource != "" {
		if err := telemetry.ApplyDeclaredSource(&snapshot, *declaredSource); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if err := telemetry.WriteFile(*output, snapshot); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %d card(s) to %s\n", len(snapshot.Cards), *output)
	if push != nil {
		if err := push.send(snapshot); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "pushed %d card(s) to %s\n", len(snapshot.Cards), *pushURL)
	}
	return 0
}

func telemetryHTTPClient(caFile string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("telemetry collect: HTTP timeout must be > 0")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("telemetry collect: read CA: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("telemetry collect: CA file contains no certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Timeout: timeout, Transport: transport}, nil
}

type preparedPush struct {
	endpoint *url.URL
	node     string
	token    string
	roots    *x509.CertPool
	timeout  time.Duration
}

func preparePush(rawURL, node, token, caFile string, timeout time.Duration) (*preparedPush, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("telemetry collect: -push-timeout must be > 0")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("telemetry collect: invalid -push-url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("telemetry collect: -push-url must use http or https")
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("telemetry collect: -push-url has no host")
	}
	if caFile != "" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("telemetry collect: -push-ca requires an https -push-url")
	}
	node = strings.TrimSpace(node)
	if node == "" {
		return nil, fmt.Errorf("telemetry collect: -node is required with -push-url")
	}
	query := parsed.Query()
	if existing := strings.TrimSpace(query.Get("node")); existing != "" {
		if existing != node {
			return nil, fmt.Errorf("telemetry collect: -push-url node %q does not match -node %q", existing, node)
		}
	} else {
		query.Set("node", node)
		parsed.RawQuery = query.Encode()
	}
	var roots *x509.CertPool
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("telemetry collect: read -push-ca: %w", err)
		}
		roots, err = x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("telemetry collect: -push-ca %s contains no certificates", caFile)
		}
	}
	return &preparedPush{endpoint: parsed, node: node, token: token, roots: roots, timeout: timeout}, nil
}

func (p *preparedPush) send(snapshot telemetry.Snapshot) error {
	if p == nil || p.endpoint == nil {
		return fmt.Errorf("telemetry collect: push target is not configured")
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("telemetry collect: encode snapshot: %w", err)
	}
	request, err := http.NewRequest(http.MethodPost, p.endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("telemetry collect: build push request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if p.token != "" {
		request.Header.Set("Authorization", "Bearer "+p.token)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if p.roots != nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: p.roots, MinVersion: tls.VersionTLS12}
	}
	client := &http.Client{
		Timeout:   p.timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("telemetry collect: push: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("telemetry collect: push returned %s", response.Status)
	}
	return nil
}
