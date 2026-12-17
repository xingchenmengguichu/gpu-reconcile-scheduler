package preempt

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
)

const (
	defaultEvictionTimeout        = 10 * time.Second
	maxEvictionResponseBytes      = 64 << 10
	maxEvictionStatusTextBytes    = 512
	evictionAPIVersion            = "policy/v1"
	evictionKind                  = "Eviction"
	evictionRedactedTokenMarker   = "[REDACTED]"
	evictionUnsetTokenDescription = "unset"
)

var (
	// ErrInvalidEvictionConfig reports a rejected Eviction client configuration
	// such as an invalid base URL, timeout, bearer token, or CA bundle.
	ErrInvalidEvictionConfig = errors.New("preempt: invalid eviction client config")
	// ErrInvalidEvictionTarget reports an empty or non-Kubernetes namespace or
	// pod name (including path separators, dot segments, and traversal input).
	ErrInvalidEvictionTarget = errors.New("preempt: invalid eviction target")
	// ErrInvalidEvictionOptions reports an invalid Eviction request option such
	// as a negative grace period or an unknown propagation policy.
	ErrInvalidEvictionOptions = errors.New("preempt: invalid eviction options")
	// ErrEvictionRequestFailed reports a transport, context, or request build
	// failure before a usable HTTP response was received.
	ErrEvictionRequestFailed = errors.New("preempt: eviction request failed")
	// ErrEvictionNotFound maps HTTP 404 from the Eviction API. The pod may
	// already be gone.
	ErrEvictionNotFound = errors.New("preempt: eviction target not found")
	// ErrEvictionConflict maps HTTP 409 from the Eviction API.
	ErrEvictionConflict = errors.New("preempt: eviction conflict")
	// ErrEvictionTooManyRequests maps HTTP 429 from the Eviction API, commonly
	// a PodDisruptionBudget denial or API throttling.
	ErrEvictionTooManyRequests = errors.New("preempt: eviction throttled")
	// ErrEvictionUnexpectedStatus maps any other non-success HTTP status.
	ErrEvictionUnexpectedStatus = errors.New("preempt: unexpected eviction status")
)

// EvictionClientConfig configures the local Kubernetes Eviction API HTTP
// client.
//
// This is a small local client adapter over the public eviction endpoint. It
// does not read kubeconfig, service-account tokens, or API discovery, and no
// real-cluster conformance is claimed: callers supply the API server URL,
// bearer token, and optional CA bundle explicitly.
type EvictionClientConfig struct {
	// BaseURL is the API server root, for example https://127.0.0.1:6443 or a
	// reverse-proxy prefix such as https://127.0.0.1:8443/kube. Only http and
	// https URLs without user info, query, fragment, or dot path segments are
	// accepted.
	BaseURL string
	// BearerToken is sent as Authorization: Bearer <token> when non-empty. The
	// token must contain only printable ASCII without whitespace; it is never
	// included in errors or formatted client output.
	BearerToken string
	// CAPEM is an optional PEM encoded CA bundle used for https. It cannot be
	// combined with CAFile. System roots are kept alongside the supplied CA.
	CAPEM []byte
	// CAFile is an optional path to a PEM encoded CA bundle used for https.
	CAFile string
	// Timeout bounds the whole eviction HTTP request. Zero selects 10 seconds.
	Timeout time.Duration
}

// EvictionClient calls the Kubernetes Eviction API over HTTP.
type EvictionClient struct {
	baseURL *url.URL
	token   string
	http    *http.Client
}

// NewEvictionClient validates cfg and creates a local Eviction API client.
// Redirects are not followed so bearer credentials cannot be forwarded to
// another host; a redirect response is reported as an unexpected status.
func NewEvictionClient(cfg EvictionClientConfig) (*EvictionClient, error) {
	base, err := parseEvictionBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if cfg.Timeout < 0 {
		return nil, fmt.Errorf("%w: timeout must be >= 0", ErrInvalidEvictionConfig)
	}
	if err := validateEvictionToken(cfg.BearerToken); err != nil {
		return nil, err
	}
	if len(cfg.CAPEM) > 0 && cfg.CAFile != "" {
		return nil, fmt.Errorf("%w: CAPEM and CAFile are mutually exclusive", ErrInvalidEvictionConfig)
	}
	var caPEM []byte
	if len(cfg.CAPEM) > 0 {
		caPEM = cfg.CAPEM
	} else if cfg.CAFile != "" {
		data, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read CA file: %v", ErrInvalidEvictionConfig, err)
		}
		caPEM = data
	}
	var rootCAs *x509.CertPool
	if len(caPEM) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("%w: CA bundle contains no certificates", ErrInvalidEvictionConfig)
		}
		rootCAs = pool
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultEvictionTimeout
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	var roundTripper http.RoundTripper
	if ok {
		cloned := transport.Clone()
		var tlsConfig *tls.Config
		if cloned.TLSClientConfig != nil {
			tlsConfig = cloned.TLSClientConfig.Clone()
		} else {
			tlsConfig = &tls.Config{}
		}
		if tlsConfig.MinVersion < tls.VersionTLS12 {
			tlsConfig.MinVersion = tls.VersionTLS12
		}
		if rootCAs != nil {
			tlsConfig.RootCAs = rootCAs
		}
		cloned.TLSClientConfig = tlsConfig
		roundTripper = cloned
	} else {
		roundTripper = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    rootCAs,
			},
		}
	}
	httpClient := &http.Client{
		Timeout:   timeout,
		Transport: roundTripper,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &EvictionClient{baseURL: base, token: cfg.BearerToken, http: httpClient}, nil
}

// String returns a redacted description so accidental %v/%+v logging does not
// expose the bearer token.
func (c *EvictionClient) String() string {
	if c == nil {
		return "<nil>"
	}
	base := ""
	if c.baseURL != nil {
		base = c.baseURL.String()
	}
	token := evictionUnsetTokenDescription
	if c.token != "" {
		token = evictionRedactedTokenMarker
	}
	return fmt.Sprintf("preempt.EvictionClient{baseURL:%q, token:%s}", base, token)
}

// GoString returns a redacted Go-syntax description for %#v.
func (c *EvictionClient) GoString() string { return c.String() }

// PodRef identifies one Kubernetes pod by namespace and name.
type PodRef struct {
	Namespace string
	Name      string
}

// PodRefFromPodID parses a "namespace/name" model pod ID as produced by the
// kube-scheduler and extender adapters. It rejects UID-only, bare-name, or
// extra-slash IDs instead of guessing a namespace.
func PodRefFromPodID(podID string) (PodRef, error) {
	namespace, name, ok := strings.Cut(podID, "/")
	if !ok || namespace == "" || name == "" || strings.Contains(name, "/") {
		return PodRef{}, fmt.Errorf("%w: pod id must be namespace/name", ErrInvalidEvictionTarget)
	}
	if err := validateEvictionTarget(namespace, name); err != nil {
		return PodRef{}, err
	}
	return PodRef{Namespace: namespace, Name: name}, nil
}

// EvictionPreconditions optionally pins the eviction to the pod UID and/or
// resourceVersion observed by the caller. Empty fields are omitted.
type EvictionPreconditions struct {
	UID             string `json:"uid,omitempty"`
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

// EvictionOptions are the policy/v1 Eviction delete options sent with a
// request. Zero values omit deleteOptions from the body.
type EvictionOptions struct {
	// GracePeriodSeconds overrides the pod's termination grace period. A
	// non-nil zero is serialized as 0; nil omits the field.
	GracePeriodSeconds *int64
	// Preconditions optionally require the target pod UID or resourceVersion.
	Preconditions *EvictionPreconditions
	// PropagationPolicy is Background, Foreground, or Orphan when non-empty.
	PropagationPolicy string
	// DryRun passes the Kubernetes dry-run list, for example []string{"All"}.
	DryRun []string
}

type evictionMetadata struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type evictionDeleteOptions struct {
	GracePeriodSeconds *int64                 `json:"gracePeriodSeconds,omitempty"`
	Preconditions      *EvictionPreconditions `json:"preconditions,omitempty"`
	PropagationPolicy  string                 `json:"propagationPolicy,omitempty"`
	DryRun             []string               `json:"dryRun,omitempty"`
}

type evictionRequestBody struct {
	APIVersion    string                 `json:"apiVersion"`
	Kind          string                 `json:"kind"`
	Metadata      evictionMetadata       `json:"metadata"`
	DeleteOptions *evictionDeleteOptions `json:"deleteOptions,omitempty"`
}

// EvictionResult is the outcome of one successful Eviction API call. Any 2xx
// status is treated as success; the API server normally returns 200 or 201 for
// an accepted eviction.
type EvictionResult struct {
	StatusCode int
}

// EvictionStatusError is a non-success HTTP response from the Eviction API.
// Callers can inspect StatusCode with errors.As and classify it with errors.Is:
//
//	404 -> ErrEvictionNotFound
//	409 -> ErrEvictionConflict
//	429 -> ErrEvictionTooManyRequests
//	other non-2xx (including redirects) -> ErrEvictionUnexpectedStatus
type EvictionStatusError struct {
	StatusCode int
	Reason     string
	Message    string
}

func (e *EvictionStatusError) Error() string {
	if e == nil {
		return "preempt: eviction status error"
	}
	label := e.Reason
	if label == "" {
		label = http.StatusText(e.StatusCode)
	}
	switch {
	case label != "" && e.Message != "":
		return fmt.Sprintf("preempt: eviction HTTP %d (%s): %s", e.StatusCode, label, e.Message)
	case label != "":
		return fmt.Sprintf("preempt: eviction HTTP %d (%s)", e.StatusCode, label)
	case e.Message != "":
		return fmt.Sprintf("preempt: eviction HTTP %d: %s", e.StatusCode, e.Message)
	default:
		return fmt.Sprintf("preempt: eviction HTTP %d", e.StatusCode)
	}
}

// Unwrap exposes the status-class sentinel to errors.Is.
func (e *EvictionStatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.StatusCode {
	case http.StatusNotFound:
		return ErrEvictionNotFound
	case http.StatusConflict:
		return ErrEvictionConflict
	case http.StatusTooManyRequests:
		return ErrEvictionTooManyRequests
	default:
		return ErrEvictionUnexpectedStatus
	}
}

// EvictPod posts one policy/v1 Eviction to
// /api/v1/namespaces/{namespace}/pods/{name}/eviction. The namespace and pod
// name must be valid Kubernetes DNS names; invalid input is rejected before any
// HTTP request is made.
func (c *EvictionClient) EvictPod(ctx context.Context, namespace, podName string, opts EvictionOptions) (EvictionResult, error) {
	if c == nil || c.baseURL == nil || c.http == nil {
		return EvictionResult{}, fmt.Errorf("%w: client is not initialized", ErrInvalidEvictionConfig)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint, err := c.evictionURL(namespace, podName)
	if err != nil {
		return EvictionResult{}, err
	}
	if err := validateEvictionOptions(opts); err != nil {
		return EvictionResult{}, err
	}
	payload, err := json.Marshal(buildEvictionBody(namespace, podName, opts))
	if err != nil {
		return EvictionResult{}, fmt.Errorf("preempt: encode eviction request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return EvictionResult{}, fmt.Errorf("%w: build eviction request: %v", ErrEvictionRequestFailed, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return EvictionResult{}, fmt.Errorf("%w: evict pod %s/%s: %w", ErrEvictionRequestFailed, namespace, podName, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		// Drain a bounded amount so keep-alive connections can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxEvictionResponseBytes))
		return EvictionResult{StatusCode: resp.StatusCode}, nil
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxEvictionResponseBytes))
	return EvictionResult{}, c.statusError(resp.StatusCode, data)
}

func (c *EvictionClient) evictionURL(namespace, podName string) (*url.URL, error) {
	if err := validateEvictionTarget(namespace, podName); err != nil {
		return nil, err
	}
	escapedPath := strings.TrimRight(c.baseURL.EscapedPath(), "/") +
		"/api/v1/namespaces/" + url.PathEscape(namespace) +
		"/pods/" + url.PathEscape(podName) +
		"/eviction"
	decodedPath, err := url.PathUnescape(escapedPath)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base URL path", ErrInvalidEvictionConfig)
	}
	endpoint := *c.baseURL
	endpoint.Path = decodedPath
	endpoint.RawPath = escapedPath
	endpoint.RawQuery = ""
	endpoint.ForceQuery = false
	endpoint.Fragment = ""
	endpoint.RawFragment = ""
	return &endpoint, nil
}

func (c *EvictionClient) statusError(statusCode int, data []byte) *EvictionStatusError {
	statusErr := &EvictionStatusError{StatusCode: statusCode}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return statusErr
	}
	var decoded struct {
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	if json.Unmarshal(trimmed, &decoded) == nil && (decoded.Status != "" || decoded.Reason != "" || decoded.Message != "") {
		statusErr.Reason = c.truncateStatusText(c.redact(decoded.Reason))
		statusErr.Message = c.truncateStatusText(c.redact(decoded.Message))
		return statusErr
	}
	statusErr.Message = c.truncateStatusText(c.redact(string(trimmed)))
	return statusErr
}

func (c *EvictionClient) redact(text string) string {
	if c == nil || c.token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, c.token, evictionRedactedTokenMarker)
}

func (c *EvictionClient) truncateStatusText(text string) string {
	if len(text) <= maxEvictionStatusTextBytes {
		return text
	}
	cut := strings.ToValidUTF8(text[:maxEvictionStatusTextBytes], "")
	return cut + "..."
}

func buildEvictionBody(namespace, podName string, opts EvictionOptions) evictionRequestBody {
	body := evictionRequestBody{
		APIVersion: evictionAPIVersion,
		Kind:       evictionKind,
		Metadata:   evictionMetadata{Name: podName, Namespace: namespace},
	}
	var deleteOptions evictionDeleteOptions
	nonEmpty := false
	if opts.GracePeriodSeconds != nil {
		grace := *opts.GracePeriodSeconds
		deleteOptions.GracePeriodSeconds = &grace
		nonEmpty = true
	}
	if opts.Preconditions != nil {
		preconditions := *opts.Preconditions
		if preconditions.UID != "" || preconditions.ResourceVersion != "" {
			deleteOptions.Preconditions = &preconditions
			nonEmpty = true
		}
	}
	if opts.PropagationPolicy != "" {
		deleteOptions.PropagationPolicy = opts.PropagationPolicy
		nonEmpty = true
	}
	if len(opts.DryRun) > 0 {
		deleteOptions.DryRun = append([]string(nil), opts.DryRun...)
		nonEmpty = true
	}
	if nonEmpty {
		body.DeleteOptions = &deleteOptions
	}
	return body
}

func parseEvictionBaseURL(raw string) (*url.URL, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return nil, fmt.Errorf("%w: base URL is empty or has surrounding whitespace", ErrInvalidEvictionConfig)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f || raw[i] == '\\' {
			return nil, fmt.Errorf("%w: base URL contains whitespace, control, or backslash characters", ErrInvalidEvictionConfig)
		}
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, fmt.Errorf("%w: base URL must not include a query or fragment", ErrInvalidEvictionConfig)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" || parsed.Opaque != "" {
		return nil, fmt.Errorf("%w: invalid base URL", ErrInvalidEvictionConfig)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported URL scheme %q", ErrInvalidEvictionConfig, parsed.Scheme)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: base URL must not include user info", ErrInvalidEvictionConfig)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return nil, fmt.Errorf("%w: base URL must not include a query or fragment", ErrInvalidEvictionConfig)
	}
	if parsed.Path != "" {
		if !strings.HasPrefix(parsed.Path, "/") {
			return nil, fmt.Errorf("%w: base URL path must be absolute", ErrInvalidEvictionConfig)
		}
		for _, segment := range strings.Split(parsed.Path, "/") {
			if segment == "." || segment == ".." {
				return nil, fmt.Errorf("%w: base URL path must not contain dot segments", ErrInvalidEvictionConfig)
			}
		}
	}
	parsed.Scheme = scheme
	return parsed, nil
}

func validateEvictionToken(token string) error {
	for i := 0; i < len(token); i++ {
		if token[i] < 0x21 || token[i] > 0x7e {
			return fmt.Errorf("%w: bearer token contains invalid characters", ErrInvalidEvictionConfig)
		}
	}
	return nil
}

func validateEvictionTarget(namespace, podName string) error {
	if err := validateDNSLabel(namespace); err != nil {
		return fmt.Errorf("%w: namespace %v", ErrInvalidEvictionTarget, err)
	}
	if len(podName) == 0 {
		return fmt.Errorf("%w: pod name is empty", ErrInvalidEvictionTarget)
	}
	if len(podName) > 253 {
		return fmt.Errorf("%w: pod name exceeds 253 characters", ErrInvalidEvictionTarget)
	}
	for _, label := range strings.Split(podName, ".") {
		if err := validateDNSLabel(label); err != nil {
			return fmt.Errorf("%w: pod name label %v", ErrInvalidEvictionTarget, err)
		}
	}
	return nil
}

func validateDNSLabel(label string) error {
	if label == "" {
		return fmt.Errorf("is empty")
	}
	if len(label) > 63 {
		return fmt.Errorf("exceeds 63 characters")
	}
	if !isLowerAlphaNumeric(label[0]) || !isLowerAlphaNumeric(label[len(label)-1]) {
		return fmt.Errorf("must start and end with a lowercase letter or digit")
	}
	for i := 0; i < len(label); i++ {
		if !isLowerAlphaNumeric(label[i]) && label[i] != '-' {
			return fmt.Errorf("contains an invalid character")
		}
	}
	return nil
}

func isLowerAlphaNumeric(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func validateEvictionOptions(opts EvictionOptions) error {
	if opts.GracePeriodSeconds != nil && *opts.GracePeriodSeconds < 0 {
		return fmt.Errorf("%w: gracePeriodSeconds must be >= 0", ErrInvalidEvictionOptions)
	}
	switch opts.PropagationPolicy {
	case "", "Background", "Foreground", "Orphan":
	default:
		return fmt.Errorf("%w: unsupported propagationPolicy", ErrInvalidEvictionOptions)
	}
	for _, value := range opts.DryRun {
		if value == "" {
			return fmt.Errorf("%w: dryRun entries must not be empty", ErrInvalidEvictionOptions)
		}
	}
	return nil
}

// EvictionTargetResolver maps a lease ID from a preemption plan to the pod
// that should be evicted. Returning an error refuses the eviction.
type EvictionTargetResolver func(leaseID string) (PodRef, error)

// EvictionHookConfig configures NewEvictionHook.
type EvictionHookConfig struct {
	// Client is the local Eviction API client. It is required.
	Client *EvictionClient
	// Resolve maps a lease ID to the Kubernetes pod. When nil, the hook reads
	// the stored lease through the transaction's executor and parses PodID as
	// "namespace/name"; a bare-name or UID-only PodID fails closed.
	Resolve EvictionTargetResolver
	// Request is sent with each eviction request.
	Request EvictionOptions
	// Context is the base context for each request. Nil uses
	// context.Background(); the client timeout still applies.
	Context context.Context
	// OnResult, when non-nil, observes every hook attempt with the lease ID and
	// the error (nil only when both the remote eviction and the local lease
	// release succeeded). It must not mutate executor state.
	OnResult func(leaseID string, err error)
}

// NewEvictionHook builds ExecutionHooks whose Evict function calls the
// Eviction API client and, only after the API accepts the eviction, releases
// the local lease through tx.Evict. The returned hooks leave Bind unset for
// the in-memory executor; callers may set Bind before calling
// ExecuteWithHooks.
//
// Example:
//
//	client, err := preempt.NewEvictionClient(preempt.EvictionClientConfig{
//		BaseURL:     "https://127.0.0.1:6443",
//		BearerToken: token,
//		CAPEM:       caPEM,
//		Timeout:     5 * time.Second,
//	})
//	// ...
//	hooks, err := preempt.NewEvictionHook(preempt.EvictionHookConfig{
//		Client: client,
//		// Resolve may be omitted when lease PodID is "namespace/name".
//	})
//	// ...
//	result, err := preempt.ExecuteWithHooks(exec, req, plan, placement, nowMillis, hooks)
//
// This is a local client adapter, not a real-cluster conformance claim. The
// eviction call runs while the executor transaction lock is held (as required
// by ExecutionHooks), so use a bounded client timeout. If a later victim or
// bind fails, ExecuteWithHooks rolls back local lease state, but an eviction
// already accepted by the API server is not undone; callers should reconcile
// remote pod state after a failed transaction.
func NewEvictionHook(cfg EvictionHookConfig) (ExecutionHooks, error) {
	if cfg.Client == nil || cfg.Client.baseURL == nil || cfg.Client.http == nil {
		return ExecutionHooks{}, fmt.Errorf("%w: client is not initialized", ErrInvalidEvictionConfig)
	}
	if err := validateEvictionOptions(cfg.Request); err != nil {
		return ExecutionHooks{}, err
	}
	baseCtx := cfg.Context
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	client := cfg.Client
	resolve := cfg.Resolve
	request := cfg.Request
	onResult := cfg.OnResult
	hook := func(tx *execute.Tx, leaseID string, nowMillis int64) bool {
		report := func(err error) {
			if onResult != nil {
				onResult(leaseID, err)
			}
		}
		if tx == nil {
			report(fmt.Errorf("%w: eviction hook requires a transaction", ErrInvalidEvictionTarget))
			return false
		}
		if leaseID == "" {
			report(fmt.Errorf("%w: lease id is empty", ErrInvalidEvictionTarget))
			return false
		}
		var target PodRef
		var err error
		if resolve != nil {
			target, err = resolve(leaseID)
		} else {
			target, err = leasePodTarget(tx, leaseID)
		}
		if err != nil {
			report(err)
			return false
		}
		if _, err := client.EvictPod(baseCtx, target.Namespace, target.Name, request); err != nil {
			report(err)
			return false
		}
		if !tx.Evict(leaseID, "preempt", nowMillis) {
			report(fmt.Errorf("preempt: remote eviction succeeded but local lease %q was not released", leaseID))
			return false
		}
		report(nil)
		return true
	}
	return ExecutionHooks{Evict: hook}, nil
}

func leasePodTarget(tx *execute.Tx, leaseID string) (PodRef, error) {
	exec := tx.Executor()
	if exec == nil || exec.Leases == nil {
		return PodRef{}, fmt.Errorf("%w: executor lease store is unavailable", ErrInvalidEvictionTarget)
	}
	lease, ok := exec.Leases.Get(leaseID)
	if !ok {
		return PodRef{}, fmt.Errorf("%w: lease %q not found", ErrInvalidEvictionTarget, leaseID)
	}
	return PodRefFromPodID(lease.PodID)
}
