// Command eviction-smoke probes a Kubernetes API server's policy/v1 Eviction
// endpoint through pkg/preempt's explicit HTTP client and NewEvictionHook
// bridge. It is a local smoke helper for a kind or test API server, not a real
// cluster conformance claim.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	actionEvict = "evict"
	actionHook  = "hook"

	expectAccepted  = "accepted"
	expectThrottled = "throttled"
	expectPDB       = "pdb"

	defaultProbeTimeout = 10 * time.Second
	maxProbeTimeout     = 2 * time.Minute
	maxTokenFileBytes   = 16 << 10

	hookCardID = "eviction-smoke-card"
	hookNode   = "eviction-smoke-node"
)

type options struct {
	Action    string
	APIURL    string
	Namespace string
	Pod       string
	Token     string
	TokenFile string
	CAFile    string
	Expect    string
	Timeout   time.Duration
}

func defaultOptions() options {
	return options{Expect: expectAccepted, Timeout: defaultProbeTimeout}
}

func (o options) validate() error {
	switch o.Action {
	case actionEvict, actionHook:
	default:
		return fmt.Errorf("eviction-smoke: -action must be evict or hook")
	}
	if o.APIURL == "" {
		return fmt.Errorf("eviction-smoke: -api-url is required")
	}
	if o.Namespace == "" || o.Pod == "" {
		return fmt.Errorf("eviction-smoke: -namespace and -pod are required")
	}
	if _, err := preempt.PodRefFromPodID(o.Namespace + "/" + o.Pod); err != nil {
		return fmt.Errorf("eviction-smoke: invalid target: %w", err)
	}
	if (o.Token != "") == (o.TokenFile != "") {
		return fmt.Errorf("eviction-smoke: set exactly one of -token or -token-file")
	}
	if o.Timeout <= 0 || o.Timeout > maxProbeTimeout {
		return fmt.Errorf("eviction-smoke: -timeout must be > 0 and <= %s", maxProbeTimeout)
	}
	switch o.Expect {
	case expectAccepted, expectThrottled, expectPDB:
	default:
		return fmt.Errorf("eviction-smoke: -expect must be accepted, throttled, or pdb")
	}
	if o.Action == actionHook && o.Expect != expectAccepted {
		return fmt.Errorf("eviction-smoke: hook action only supports -expect accepted")
	}
	return nil
}

func parseOptions(args []string) (options, error) {
	cfg := defaultOptions()
	flags := flag.NewFlagSet("eviction-smoke", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&cfg.Action, "action", "", "probe action: evict or hook")
	flags.StringVar(&cfg.APIURL, "api-url", "", "explicit Kubernetes API base URL")
	flags.StringVar(&cfg.Namespace, "namespace", "", "target namespace")
	flags.StringVar(&cfg.Pod, "pod", "", "target pod name")
	flags.StringVar(&cfg.Token, "token", "", "explicit bearer token (never read from kubeconfig)")
	flags.StringVar(&cfg.TokenFile, "token-file", "", "path to a file containing the bearer token")
	flags.StringVar(&cfg.CAFile, "ca-file", "", "optional PEM CA bundle for the API server")
	flags.StringVar(&cfg.Expect, "expect", cfg.Expect, "expected outcome: accepted, throttled, or pdb")
	flags.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "request timeout")
	if err := flags.Parse(args); err != nil {
		return options{}, fmt.Errorf("eviction-smoke: parse flags: %v", err)
	}
	if flags.NArg() != 0 {
		return options{}, fmt.Errorf("eviction-smoke: unexpected positional arguments")
	}
	if err := cfg.validate(); err != nil {
		return options{}, err
	}
	return cfg, nil
}

func resolveToken(cfg options) (string, error) {
	if cfg.Token != "" {
		return cfg.Token, nil
	}
	info, err := os.Stat(cfg.TokenFile)
	if err != nil {
		return "", fmt.Errorf("eviction-smoke: read token file: %v", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("eviction-smoke: token file is not a regular file")
	}
	if info.Size() <= 0 {
		return "", fmt.Errorf("eviction-smoke: token file is empty")
	}
	if info.Size() > maxTokenFileBytes {
		return "", fmt.Errorf("eviction-smoke: token file exceeds %d bytes", maxTokenFileBytes)
	}
	data, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		return "", fmt.Errorf("eviction-smoke: read token file: %v", err)
	}
	if len(data) > maxTokenFileBytes {
		return "", fmt.Errorf("eviction-smoke: token file exceeds %d bytes", maxTokenFileBytes)
	}
	token := strings.TrimRight(string(data), "\r\n")
	if token == "" {
		return "", fmt.Errorf("eviction-smoke: token file is empty")
	}
	return token, nil
}

func redact(text, token string) string {
	if token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "[REDACTED]")
}

func runProbe(ctx context.Context, cfg options) (string, error) {
	token, err := resolveToken(cfg)
	if err != nil {
		return "", err
	}
	client, err := preempt.NewEvictionClient(preempt.EvictionClientConfig{
		BaseURL:     cfg.APIURL,
		BearerToken: token,
		CAFile:      cfg.CAFile,
		Timeout:     cfg.Timeout,
	})
	if err != nil {
		return "", fmt.Errorf("eviction-smoke: %s", redact(err.Error(), token))
	}
	var summary string
	switch cfg.Action {
	case actionEvict:
		summary, err = runEvictProbe(ctx, cfg, client)
	case actionHook:
		summary, err = runHookProbe(ctx, cfg, client)
	default:
		err = fmt.Errorf("%w: unsupported action", preempt.ErrInvalidEvictionConfig)
	}
	if err != nil {
		return "", fmt.Errorf("eviction-smoke: %s", redact(err.Error(), token))
	}
	return redact(summary, token), nil
}

func classifyEvictionError(err error) (outcome string, statusCode int, reason, message string) {
	var statusErr *preempt.EvictionStatusError
	if errors.As(err, &statusErr) {
		statusCode = statusErr.StatusCode
		reason = statusErr.Reason
		message = statusErr.Message
		switch {
		case errors.Is(err, preempt.ErrEvictionTooManyRequests):
			return "throttled", statusCode, reason, message
		case errors.Is(err, preempt.ErrEvictionConflict):
			return "conflict", statusCode, reason, message
		case errors.Is(err, preempt.ErrEvictionNotFound):
			return "not-found", statusCode, reason, message
		default:
			return "unexpected", statusCode, reason, message
		}
	}
	switch {
	case errors.Is(err, preempt.ErrEvictionRequestFailed):
		return "request-failed", 0, "", err.Error()
	case errors.Is(err, preempt.ErrInvalidEvictionConfig),
		errors.Is(err, preempt.ErrInvalidEvictionTarget),
		errors.Is(err, preempt.ErrInvalidEvictionOptions):
		return "invalid", 0, "", err.Error()
	default:
		return "error", 0, "", err.Error()
	}
}

func runEvictProbe(ctx context.Context, cfg options, client *preempt.EvictionClient) (string, error) {
	result, err := client.EvictPod(ctx, cfg.Namespace, cfg.Pod, preempt.EvictionOptions{})
	if err == nil {
		if cfg.Expect != expectAccepted {
			return "", fmt.Errorf("eviction accepted with HTTP %d for pod %s/%s, want %s",
				result.StatusCode, cfg.Namespace, cfg.Pod, cfg.Expect)
		}
		return fmt.Sprintf("action=evict pod=%s/%s expect=%s outcome=accepted status=%d",
			cfg.Namespace, cfg.Pod, cfg.Expect, result.StatusCode), nil
	}
	outcome, statusCode, reason, message := classifyEvictionError(err)
	matched := false
	switch cfg.Expect {
	case expectThrottled:
		matched = errors.Is(err, preempt.ErrEvictionTooManyRequests)
	case expectPDB:
		matched = errors.Is(err, preempt.ErrEvictionTooManyRequests) &&
			strings.Contains(strings.ToLower(message), "disruption budget")
	case expectAccepted:
		matched = false
	}
	if !matched {
		return "", fmt.Errorf("eviction for pod %s/%s failed: outcome=%s status=%d reason=%q message=%q; want %s",
			cfg.Namespace, cfg.Pod, outcome, statusCode, reason, message, cfg.Expect)
	}
	if cfg.Expect == expectPDB {
		outcome = expectPDB
	}
	return fmt.Sprintf("action=evict pod=%s/%s expect=%s outcome=%s status=%d reason=%q message=%q",
		cfg.Namespace, cfg.Pod, cfg.Expect, outcome, statusCode, reason, message), nil
}

func runHookProbe(ctx context.Context, cfg options, client *preempt.EvictionClient) (string, error) {
	ref, err := preempt.PodRefFromPodID(cfg.Namespace + "/" + cfg.Pod)
	if err != nil {
		return "", err
	}
	dir := directory.New([]model.Card{{
		ID: hookCardID, Node: hookNode, SliceCount: 1, MemoryMiB: 1024,
		DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024,
	}})
	exec := &execute.Executor{Directory: dir, Leases: lease.New()}
	placement := model.Placement{Node: hookNode, CardID: hookCardID}
	nowMillis := time.Now().UnixMilli()
	victimPodID := ref.Namespace + "/" + ref.Name
	victim := exec.Bind(model.Pod{ID: victimPodID, Slices: 1, MemoryMiB: 1024}, placement, nowMillis)
	if victim.ID == "" {
		return "", fmt.Errorf("local victim lease bind failed")
	}
	card, ok := dir.Card(hookCardID)
	if !ok {
		return "", fmt.Errorf("local card %q missing", hookCardID)
	}
	req := preempt.Request{
		Pod:  model.Pod{ID: "eviction-smoke/incoming", Slices: 1, MemoryMiB: 1024},
		Card: card,
		Victims: []preempt.Victim{{
			LeaseID: victim.ID, PodID: victim.PodID, CardID: hookCardID,
			MemoryMiB: victim.MemoryMiB, Slices: victim.Slices,
		}},
		Gate: reconcile.Gate{Disabled: true},
	}
	plan := preempt.Plan(req)
	if !plan.Feasible || len(plan.Order) != 1 || plan.Order[0] != victim.ID {
		return "", fmt.Errorf("local victim plan = %+v, want [%s]", plan, victim.ID)
	}
	var hookLeaseID string
	var hookErr error
	hooks, err := preempt.NewEvictionHook(preempt.EvictionHookConfig{
		Client:  client,
		Context: ctx,
		OnResult: func(leaseID string, err error) {
			hookLeaseID = leaseID
			hookErr = err
		},
	})
	if err != nil {
		return "", err
	}
	result, err := preempt.ExecuteWithHooks(exec, req, plan, placement, nowMillis, hooks)
	if err != nil {
		details := "hook did not report an error"
		if hookErr != nil {
			outcome, statusCode, reason, message := classifyEvictionError(hookErr)
			details = fmt.Sprintf("outcome=%s status=%d reason=%q message=%q", outcome, statusCode, reason, message)
		}
		return "", fmt.Errorf("hook probe for pod %s/%s failed: %v (%s)", ref.Namespace, ref.Name, err, details)
	}
	if hookErr != nil {
		return "", fmt.Errorf("hook reported an error after success: %v", hookErr)
	}
	if hookLeaseID != victim.ID {
		return "", fmt.Errorf("hook reported lease %q, want %q", hookLeaseID, victim.ID)
	}
	if len(result.Evicted) != 1 || result.Evicted[0] != victim.ID {
		return "", fmt.Errorf("hook evicted %v, want [%s]", result.Evicted, victim.ID)
	}
	victimLease, ok := exec.Leases.Get(victim.ID)
	if !ok || victimLease.State != model.LeaseFailed {
		return "", fmt.Errorf("local victim lease state = %+v (present=%v), want failed", victimLease, ok)
	}
	incomingLease, ok := exec.Leases.Get(result.LeaseID)
	if !ok || incomingLease.State != model.LeaseActive || incomingLease.PodID != "eviction-smoke/incoming" {
		return "", fmt.Errorf("local incoming lease = %+v (present=%v), want active", incomingLease, ok)
	}
	return fmt.Sprintf("action=hook pod=%s/%s expect=%s outcome=accepted victim_state=%s incoming_state=%s",
		ref.Namespace, ref.Name, cfg.Expect, victimLease.State, incomingLease.State), nil
}

func main() {
	cfg, err := parseOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()
	summary, err := runProbe(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(summary)
}
