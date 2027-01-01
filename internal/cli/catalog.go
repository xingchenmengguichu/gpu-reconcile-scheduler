package cli

import (
	"bytes"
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
	"strings"
	"text/tabwriter"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
)

const (
	maxCatalogResponseBytes = 4 << 20
	catalogDefaultLimit     = 100
	catalogMaxLimit         = 500
	catalogDefaultTimeout   = 10 * time.Second
)

type catalogFilters struct {
	Node       string `json:"node,omitempty"`
	Zone       string `json:"zone,omitempty"`
	Status     string `json:"status,omitempty"`
	Difference string `json:"difference,omitempty"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

type catalogCLIResponse struct {
	Available          bool                 `json:"available"`
	State              string               `json:"state,omitempty"`
	Message            string               `json:"message,omitempty"`
	GeneratedAtMillis  int64                `json:"generated_at_millis"`
	Filters            catalogFilters       `json:"filters"`
	TotalEntries       int                  `json:"total_entries"`
	MatchedEntries     int                  `json:"matched_entries"`
	Entries            []catalog.Entry      `json:"entries"`
	TotalDifferences   int                  `json:"total_differences"`
	MatchedDifferences int                  `json:"matched_differences"`
	Differences        []catalog.Difference `json:"differences"`
	Summary            catalog.Summary      `json:"summary"`
}

type catalogWire struct {
	Catalog *catalog.Snapshot `json:"catalog"`
}

type catalogFlags struct {
	admissionURL  string
	tokenEnv      string
	caFile        string
	tokenFile     string
	timeout       time.Duration
	jsonOutput    bool
	node          string
	zone          string
	status        string
	difference    string
	limit         int
	offset        int
	operationsLog string
	actor         string
	role          string
	requestID     string
}

func runCatalog(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("catalog", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var options catalogFlags
	fs.StringVar(&options.admissionURL, "admission-url", "", "admission base URL (http:// or https://); required")
	fs.StringVar(&options.tokenEnv, "token-env", "ADMISSION_TOKEN", "environment variable holding the admission read-only bearer token")
	fs.StringVar(&options.caFile, "ca", "", "optional PEM CA bundle for an https admission URL")
	fs.StringVar(&options.tokenFile, "token-file", "", "optional file holding the admission read-only bearer token")
	fs.DurationVar(&options.timeout, "timeout", catalogDefaultTimeout, "request timeout; must be > 0")
	fs.BoolVar(&options.jsonOutput, "json", false, "print filtered catalog JSON")
	fs.StringVar(&options.node, "node", "", "filter entries and differences by exact node")
	fs.StringVar(&options.zone, "zone", "", "filter entries and differences by exact zone")
	fs.StringVar(&options.status, "status", "", "filter entries by status (ok, stale, missing_declared, missing_measured, conflict)")
	fs.StringVar(&options.difference, "difference", "", "filter differences by kind")
	fs.IntVar(&options.limit, "limit", catalogDefaultLimit, "maximum entries to print (1-500)")
	fs.IntVar(&options.offset, "offset", 0, "entry offset (>= 0)")
	fs.StringVar(&options.operationsLog, "operations-log", "", "optional append-only JSONL operation log path")
	fs.StringVar(&options.actor, "actor", "local-cli", "actor recorded in the operation log")
	fs.StringVar(&options.role, "role", "operator", "role recorded in the operation log")
	fs.StringVar(&options.requestID, "request-id", "", "optional request id recorded in the operation log")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "catalog: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if err := validateCatalogFlags(&options); err != nil {
		fmt.Fprintln(stderr, "catalog:", err)
		return 2
	}
	startedAt := time.Now().UTC()
	record := operations.Record{
		ID:          operations.NewRecordID("catalog", startedAt),
		Source:      "cli",
		RequestID:   strings.TrimSpace(options.requestID),
		Actor:       options.actor,
		Role:        options.role,
		Scope:       "catalog",
		Action:      "catalog.query",
		Command:     "catalog",
		StartedAtMS: startedAt.UnixMilli(),
	}
	if record.RequestID == "" {
		record.RequestID = record.ID
	}
	filters := catalogFilters{
		Node: options.node, Zone: options.zone, Status: options.status,
		Difference: options.difference, Limit: options.limit, Offset: options.offset,
	}
	target := strings.TrimSpace(options.node)
	if target == "" {
		target = strings.TrimSpace(options.zone)
	}
	if target != "" {
		record.Target = target
	}
	token, tokenErr := readCatalogToken(options.tokenFile, options.tokenEnv)
	if tokenErr != nil {
		message := tokenErr.Error()
		record.Status = "error"
		record.ExitStatus = intPointer(1)
		record.Error = operations.Redact(message, token)
		record.EndedAtMS = time.Now().UTC().UnixMilli()
		if writeErr := writeOperationRecord(options.operationsLog, record, token); writeErr != nil {
			fmt.Fprintln(stderr, "catalog: write operations log:", writeErr)
			return 1
		}
		fmt.Fprintln(stderr, "catalog:", message)
		return 1
	}
	output, err := executeCatalog(options, filters, token)
	if err != nil {
		record.Status = "error"
		record.ExitStatus = intPointer(1)
		record.Error = operations.Redact(err.Error(), token)
		record.EndedAtMS = time.Now().UTC().UnixMilli()
		if writeErr := writeOperationRecord(options.operationsLog, record, token); writeErr != nil {
			fmt.Fprintln(stderr, "catalog: write operations log:", writeErr)
			return 1
		}
		fmt.Fprintln(stderr, "catalog:", operations.Redact(err.Error(), token))
		return 1
	}
	record.Status = "ok"
	record.ExitStatus = intPointer(0)
	record.EndedAtMS = time.Now().UTC().UnixMilli()
	record.Output = outputLogLines(output)
	if writeErr := writeOperationRecord(options.operationsLog, record, token); writeErr != nil {
		fmt.Fprintln(stderr, "catalog: write operations log:", writeErr)
		return 1
	}
	if _, err := stdout.Write(output); err != nil {
		fmt.Fprintf(stderr, "catalog: write output: %v\n", err)
		return 1
	}
	return 0
}

func validateCatalogFlags(options *catalogFlags) error {
	if strings.TrimSpace(options.admissionURL) == "" {
		return fmt.Errorf("-admission-url is required")
	}
	if options.timeout <= 0 {
		return fmt.Errorf("-timeout must be > 0")
	}
	if options.limit < 1 || options.limit > catalogMaxLimit {
		return fmt.Errorf("-limit must be between 1 and %d", catalogMaxLimit)
	}
	if options.offset < 0 {
		return fmt.Errorf("-offset must be >= 0")
	}
	switch strings.TrimSpace(options.status) {
	case "", catalog.StatusOK, catalog.StatusStale, catalog.StatusMissingDeclared, catalog.StatusMissingMeasured, catalog.StatusConflict:
	default:
		return fmt.Errorf("-status must be ok, stale, missing_declared, missing_measured, or conflict")
	}
	switch strings.TrimSpace(options.difference) {
	case "", catalog.DifferenceConflictingSample, catalog.DifferenceUUIDMismatch, catalog.DifferencePCIMismatch,
		catalog.DifferenceOwnerMismatch, catalog.DifferenceZoneMismatch, catalog.DifferenceDuplicateUUID,
		catalog.DifferenceDuplicatePCI, catalog.DifferenceStaleDeclared, catalog.DifferenceStaleMeasured,
		catalog.DifferenceMissingDeclared, catalog.DifferenceMissingMeasured,
		catalog.DifferenceMeasuredExceedsLease, catalog.DifferenceLeaseExceedsMeasured, catalog.DifferenceOrphanLease:
	default:
		return fmt.Errorf("-difference is not a known catalog difference kind")
	}
	for label, value := range map[string]string{
		"node": options.node, "zone": options.zone, "actor": options.actor, "role": options.role,
	} {
		if len(value) > 256 || strings.ContainsAny(value, "\x00\r\n") {
			return fmt.Errorf("-%s must be at most 256 bytes without control characters", label)
		}
	}
	if strings.TrimSpace(options.role) == "" {
		return fmt.Errorf("-role must not be empty")
	}
	if strings.TrimSpace(options.actor) == "" {
		return fmt.Errorf("-actor must not be empty")
	}
	return nil
}

func readCatalogToken(tokenFile, tokenEnv string) (string, error) {
	if strings.TrimSpace(tokenFile) != "" {
		data, err := os.ReadFile(cleanCLIPath(tokenFile))
		if err != nil {
			return "", fmt.Errorf("read -token-file: %w", err)
		}
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("-token-file is empty")
		}
		if strings.ContainsAny(token, "\x00\r\n") {
			return "", fmt.Errorf("-token-file contains control characters")
		}
		return token, nil
	}
	if strings.TrimSpace(tokenEnv) == "" {
		return "", nil
	}
	token := strings.TrimSpace(os.Getenv(tokenEnv))
	if strings.ContainsAny(token, "\x00\r\n") {
		return "", fmt.Errorf("environment variable %s contains control characters", tokenEnv)
	}
	return token, nil
}

func executeCatalog(options catalogFlags, filters catalogFilters, token string) ([]byte, error) {
	base, err := prepareCatalogBaseURL(options.admissionURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(options.caFile) != "" && base.Scheme != "https" {
		return nil, fmt.Errorf("-ca requires an https -admission-url")
	}
	client, err := catalogHTTPClient(strings.TrimSpace(options.caFile), options.timeout)
	if err != nil {
		return nil, err
	}
	response, err := catalogGet(client, base, token)
	if err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, catalogAPIError(response, options.tokenEnv, token)
	}
	var wire catalogWire
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		return nil, fmt.Errorf("decode GET /catalog response: %w", err)
	}
	if wire.Catalog == nil {
		return nil, fmt.Errorf("GET /catalog response has no catalog snapshot")
	}
	snapshot := *wire.Catalog
	entries := snapshot.Entries
	if entries == nil {
		entries = []catalog.Entry{}
	}
	differences := snapshot.Differences
	if differences == nil {
		differences = []catalog.Difference{}
	}
	matchedEntries := make([]catalog.Entry, 0, len(entries))
	for _, entry := range entries {
		if filters.Node != "" && entry.Node != filters.Node {
			continue
		}
		if filters.Zone != "" && entry.Zone != filters.Zone {
			continue
		}
		if filters.Status != "" && entry.Status != filters.Status {
			continue
		}
		matchedEntries = append(matchedEntries, entry)
	}
	matchedDifferences := make([]catalog.Difference, 0, len(differences))
	allowedCards := make(map[string]struct{}, len(matchedEntries))
	for _, entry := range matchedEntries {
		allowedCards[entry.Cluster+"\x00"+entry.Node+"\x00"+entry.CardID] = struct{}{}
	}
	for _, difference := range differences {
		if filters.Node != "" && difference.Node != filters.Node {
			continue
		}
		if filters.Zone != "" {
			if difference.CardID == "" {
				continue
			}
			if _, ok := allowedCards[difference.Cluster+"\x00"+difference.Node+"\x00"+difference.CardID]; !ok {
				continue
			}
		}
		if filters.Difference != "" && difference.Kind != filters.Difference {
			continue
		}
		matchedDifferences = append(matchedDifferences, difference)
	}
	offset := filters.Offset
	if offset > len(matchedEntries) {
		offset = len(matchedEntries)
	}
	end := offset + filters.Limit
	if end > len(matchedEntries) {
		end = len(matchedEntries)
	}
	pagedEntries := append([]catalog.Entry{}, matchedEntries[offset:end]...)
	result := catalogCLIResponse{
		Available:          true,
		GeneratedAtMillis:  snapshot.GeneratedAtMillis,
		Filters:            filters,
		TotalEntries:       len(entries),
		MatchedEntries:     len(matchedEntries),
		Entries:            pagedEntries,
		TotalDifferences:   len(differences),
		MatchedDifferences: len(matchedDifferences),
		Differences:        matchedDifferences,
		Summary:            snapshot.Summary,
	}
	if options.jsonOutput {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			return nil, fmt.Errorf("encode catalog JSON: %w", err)
		}
		return buffer.Bytes(), nil
	}
	return renderCatalogTable(result), nil
}

func prepareCatalogBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("-admission-url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid -admission-url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("-admission-url must use http or https")
	}
	if parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("-admission-url must have a host and no user info")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("-admission-url must not include a query or fragment")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed, nil
}

func catalogHTTPClient(caFile string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read -ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("-ca file contains no certificates")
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

type catalogHTTPResponse struct {
	OK         bool
	StatusCode int
	Status     string
	Body       []byte
}

func catalogGet(client *http.Client, base *url.URL, token string) (catalogHTTPResponse, error) {
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + "/catalog"
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target.String(), nil)
	if err != nil {
		return catalogHTTPResponse{}, fmt.Errorf("build GET /catalog: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			return catalogHTTPResponse{}, fmt.Errorf("GET /catalog timed out")
		}
		return catalogHTTPResponse{}, fmt.Errorf("GET /catalog failed")
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogResponseBytes+1))
	if err != nil {
		return catalogHTTPResponse{}, fmt.Errorf("read GET /catalog response: %w", err)
	}
	if len(body) > maxCatalogResponseBytes {
		return catalogHTTPResponse{}, fmt.Errorf("GET /catalog response exceeds %d bytes", maxCatalogResponseBytes)
	}
	return catalogHTTPResponse{
		OK:         response.StatusCode >= 200 && response.StatusCode < 300,
		StatusCode: response.StatusCode,
		Status:     response.Status,
		Body:       body,
	}, nil
}

func catalogAPIError(response catalogHTTPResponse, tokenEnv, token string) error {
	detail := operations.TruncateText(strings.TrimSpace(string(response.Body)), 240)
	detail = operations.Redact(detail, token)
	if detail == "" {
		detail = response.Status
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("GET /catalog returned %s: %s (set environment variable %s to a valid admission read-only token; token flags are not accepted)", response.Status, detail, tokenEnv)
	case http.StatusForbidden:
		return fmt.Errorf("GET /catalog returned %s: %s (credential lacks catalog read access; use a read-only or owner caller)", response.Status, detail)
	default:
		return fmt.Errorf("GET /catalog returned %s: %s", response.Status, detail)
	}
}

func renderCatalogTable(result catalogCLIResponse) []byte {
	var buffer bytes.Buffer
	fmt.Fprintf(&buffer, "catalog: entries %d/%d (shown %d) differences %d/%d generated_at=%d\n",
		result.MatchedEntries, result.TotalEntries, len(result.Entries), result.MatchedDifferences,
		result.TotalDifferences, result.GeneratedAtMillis)
	fmt.Fprintf(&buffer, "summary: total=%d ok=%d stale=%d missing_declared=%d missing_measured=%d conflicts=%d available_free_mib=%d positive_gap_entries=%d\n",
		result.Summary.Total, result.Summary.OK, result.Summary.Stale, result.Summary.MissingDeclared,
		result.Summary.MissingMeasured, result.Summary.Conflicts, result.Summary.AvailableFreeMiB,
		result.Summary.PositiveGapEntries)
	entries := tabwriter.NewWriter(&buffer, 0, 4, 2, ' ', 0)
	fmt.Fprintln(entries, "CLUSTER\tNODE\tCARD\tZONE\tSTATUS\tDECLARED_FREE_MIB\tMEASURED_FREE_MIB\tGAP_MIB\tAVAILABLE_MIB\tLEASES\tCONFLICTS")
	for _, entry := range result.Entries {
		fmt.Fprintf(entries, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\n",
			catalogOrDash(entry.Cluster), catalogOrDash(entry.Node), catalogOrDash(entry.CardID),
			catalogOrDash(entry.Zone), entry.Status, entry.DeclaredFreeMiB, entry.MeasuredFreeMiB,
			entry.GapMiB, entry.AvailableFreeMiB, entry.LeaseMemoryMiB, catalogOrDash(strings.Join(entry.Conflicts, ",")))
	}
	if err := entries.Flush(); err != nil {
		return buffer.Bytes()
	}
	if len(result.Differences) > 0 {
		fmt.Fprintln(&buffer, "differences:")
		differences := tabwriter.NewWriter(&buffer, 0, 4, 2, ' ', 0)
		fmt.Fprintln(differences, "KIND\tCLUSTER\tNODE\tCARD\tLEASE\tRESOURCE\tCATALOG\tLEASE")
		for _, difference := range result.Differences {
			fmt.Fprintf(differences, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n",
				difference.Kind, catalogOrDash(difference.Cluster), catalogOrDash(difference.Node),
				catalogOrDash(difference.CardID), catalogOrDash(difference.LeaseID),
				catalogOrDash(difference.Resource), difference.Catalog, difference.Lease)
		}
		_ = differences.Flush()
	}
	return buffer.Bytes()
}

func catalogOrDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func writeOperationRecord(path string, record operations.Record, secrets ...string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return operations.Append(cleanCLIPath(path), record, operations.DefaultMaxLogBytes, secrets...)
}

func outputLogLines(data []byte) []string {
	lines := strings.Split(string(data), "\n")
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		result = append(result, line)
		if len(result) >= operations.MaxOutputLines {
			break
		}
	}
	return result
}

func intPointer(value int) *int { return &value }
