package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

const (
	maxStatusResponseBytes = 4 << 20
	maxStatusDetailBytes   = 240
)

// statusLeaseView is the subset of the admission /status lease view needed
// for the diagnostic table. Unknown fields are ignored and transition_history
// is optional so older admission processes remain readable.
type statusLeaseView struct {
	ID                string             `json:"id"`
	PodID             string             `json:"pod_id"`
	PodUID            string             `json:"pod_uid"`
	Node              string             `json:"node"`
	CardID            string             `json:"card_id"`
	State             string             `json:"state"`
	TransitionHistory []statusTransition `json:"transition_history"`
}

// statusTransition matches the transition_history entry contract.
type statusTransition struct {
	Sequence  int    `json:"sequence"`
	FromState string `json:"from_state"`
	ToState   string `json:"to_state"`
	Operation string `json:"operation"`
	AtMillis  int64  `json:"at_millis"`
	RequestID string `json:"request_id"`
}

type statusResponse struct {
	Epoch         uint64            `json:"epoch"`
	Revision      uint64            `json:"revision"`
	Holder        string            `json:"holder"`
	AuditSequence uint64            `json:"audit_sequence"`
	Live          int               `json:"live"`
	Terminal      int               `json:"terminal"`
	Leases        []statusLeaseView `json:"leases"`
}

type statusHTTPResponse struct {
	OK         bool
	StatusCode int
	Status     string
	Body       []byte
}

// runStatus is the read-only admission diagnostic command. It only performs
// GET /readyz and GET /status; it has no token flag and never calls a mutation
// route.
func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	admissionURL := fs.String("admission-url", "", "admission base URL (http:// or https://); required")
	tokenEnv := fs.String("token-env", "ADMISSION_TOKEN", "environment variable holding the admission bearer token; token flags are not accepted")
	caFile := fs.String("ca", "", "optional PEM CA bundle for an https -admission-url")
	jsonOutput := fs.Bool("json", false, "print the raw /status JSON response")
	timeout := fs.Duration("timeout", 10*time.Second, "request timeout; must be > 0")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "status: -timeout must be > 0")
		return 2
	}
	base, err := prepareStatusBaseURL(*admissionURL)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *caFile != "" && base.Scheme != "https" {
		fmt.Fprintln(stderr, "status: -ca requires an https -admission-url")
		return 2
	}
	client, err := statusHTTPClient(*caFile, *timeout)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	token := ""
	if strings.TrimSpace(*tokenEnv) != "" {
		token = os.Getenv(*tokenEnv)
	}

	readyResponse, err := statusGet(client, base, "/readyz", token)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	statusResponseRaw, err := statusGet(client, base, "/status", token)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if !statusResponseRaw.OK {
		fmt.Fprintln(stderr, statusAPIError("status", *tokenEnv, statusResponseRaw))
		return 1
	}
	var decoded statusResponse
	if err := json.Unmarshal(statusResponseRaw.Body, &decoded); err != nil {
		fmt.Fprintf(stderr, "status: decode GET /status response: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if _, err := stdout.Write(statusResponseRaw.Body); err != nil {
			fmt.Fprintf(stderr, "status: write output: %v\n", err)
			return 1
		}
		return 0
	}

	readyLine := "true"
	if !readyResponse.OK {
		detail := boundedStatusDetail(string(readyResponse.Body))
		if detail == "" {
			detail = readyResponse.Status
		}
		readyLine = fmt.Sprintf("false (%s: %s)", readyResponse.Status, detail)
	}
	fmt.Fprintf(stdout, "ready: %s\n", readyLine)
	fmt.Fprintf(stdout, "epoch: %d revision: %d live: %d terminal: %d\n", decoded.Epoch, decoded.Revision, decoded.Live, decoded.Terminal)
	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tSTATE\tPOD\tNODE\tCARD\tSEQUENCE\tHISTORY")
	for _, lease := range decoded.Leases {
		pod := lease.PodID
		if pod == "" {
			pod = lease.PodUID
		}
		sequence, history := statusLeaseHistory(lease.TransitionHistory)
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			statusOrDash(lease.ID), statusOrDash(lease.State), statusOrDash(pod),
			statusOrDash(lease.Node), statusOrDash(lease.CardID), sequence, history)
	}
	if err := writer.Flush(); err != nil {
		fmt.Fprintf(stderr, "status: write output: %v\n", err)
		return 1
	}
	return 0
}

func prepareStatusBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("status: -admission-url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("status: invalid -admission-url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("status: -admission-url must use http or https")
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("status: -admission-url has no host")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("status: -admission-url must not include a query or fragment")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed, nil
}

func statusHTTPClient(caFile string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("status: read -ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("status: -ca file contains no certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func statusGet(client *http.Client, base *url.URL, path, token string) (statusHTTPResponse, error) {
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + path
	request, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		return statusHTTPResponse{}, fmt.Errorf("status: build GET %s: %w", path, err)
	}
	request.Header.Set("Accept", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			return statusHTTPResponse{}, fmt.Errorf("status: GET %s timed out: %w", path, err)
		}
		return statusHTTPResponse{}, fmt.Errorf("status: GET %s failed: %w", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxStatusResponseBytes+1))
	if err != nil {
		return statusHTTPResponse{}, fmt.Errorf("status: read GET %s response: %w", path, err)
	}
	if len(body) > maxStatusResponseBytes {
		return statusHTTPResponse{}, fmt.Errorf("status: GET %s response exceeds %d bytes", path, maxStatusResponseBytes)
	}
	return statusHTTPResponse{
		OK:         response.StatusCode >= 200 && response.StatusCode < 300,
		StatusCode: response.StatusCode,
		Status:     response.Status,
		Body:       body,
	}, nil
}

func statusAPIError(path, tokenEnv string, response statusHTTPResponse) error {
	detail := boundedStatusDetail(string(response.Body))
	if detail == "" {
		detail = response.Status
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		hint := "set the admission bearer token"
		if strings.TrimSpace(tokenEnv) != "" {
			hint = fmt.Sprintf("set environment variable %s to a valid admission bearer token", tokenEnv)
		}
		return fmt.Errorf("status: GET %s returned %s: %s (%s; token flags are not accepted)", path, response.Status, detail, hint)
	case http.StatusForbidden:
		return fmt.Errorf("status: GET %s returned %s: %s (credential lacks read access; use a read-only or owner caller)", path, response.Status, detail)
	default:
		return fmt.Errorf("status: GET %s returned %s: %s", path, response.Status, detail)
	}
}

func statusLeaseHistory(entries []statusTransition) (string, string) {
	if len(entries) == 0 {
		return "-", "-"
	}
	labels := make([]string, 0, len(entries))
	lastSequence := 0
	for _, entry := range entries {
		label := strings.TrimSpace(entry.Operation)
		if label == "" {
			label = strings.TrimSpace(entry.ToState)
		}
		if label != "" {
			labels = append(labels, label)
		}
		if entry.Sequence > lastSequence {
			lastSequence = entry.Sequence
		}
	}
	if len(labels) == 0 {
		return "-", "-"
	}
	sequence := "-"
	if lastSequence > 0 {
		sequence = strconv.Itoa(lastSequence)
	}
	return sequence, strings.Join(labels, ">")
}

func boundedStatusDetail(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= maxStatusDetailBytes {
		return text
	}
	return strings.TrimSpace(text[:maxStatusDetailBytes])
}

func statusOrDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}
