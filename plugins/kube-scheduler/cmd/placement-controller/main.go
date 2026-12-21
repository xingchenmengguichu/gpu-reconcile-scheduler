// Command placement-controller preallocates one exact DRA device for a
// workload request: it computes placement with the shared placement kernel,
// reserves a pending admission lease bound to the ResourceClaim identity, then
// creates a ResourceClaim with an exact selector (and optionally a Pod
// referencing it). It is a one-shot local/Job command, not a daemon.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	typedcore "k8s.io/client-go/kubernetes/typed/core/v1"
	typedresource "k8s.io/client-go/kubernetes/typed/resource/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const maxRequestBytes = 1 << 20

type filePod struct {
	ID             string `json:"id"`
	PodUID         string `json:"pod_uid,omitempty"`
	Slices         int    `json:"slices"`
	MemoryMiB      int64  `json:"memory_mib"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	DeadlineMillis int64  `json:"deadline_ms,omitempty"`
	Priority       int    `json:"priority,omitempty"`
	Tenant         string `json:"tenant,omitempty"`
	Sensitive      bool   `json:"sensitive,omitempty"`
}

type fileRequest struct {
	ID                  string              `json:"id"`
	Namespace           string              `json:"namespace,omitempty"`
	ClaimName           string              `json:"claim_name,omitempty"`
	PodName             string              `json:"pod_name,omitempty"`
	Pod                 filePod             `json:"pod"`
	EarliestStartMillis int64               `json:"earliest_start_millis,omitempty"`
	DurationMillis      int64               `json:"duration_millis"`
	TopologyConstraint  topology.Constraint `json:"topology_constraint,omitempty"`
	PodImage            string              `json:"pod_image,omitempty"`
	PodCommand          []string            `json:"pod_command,omitempty"`
	Tolerations         []corev1.Toleration `json:"tolerations,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("placement-controller", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	admissionURL := fs.String("admission-url", "", "admission service base URL (required)")
	tokenEnv := fs.String("admission-token-env", "ADMISSION_TOKEN", "environment variable holding the admission bearer token; empty means open mode")
	caFile := fs.String("admission-ca", "", "optional PEM CA bundle for an https admission URL")
	admissionTimeout := fs.Duration("admission-timeout", 10*time.Second, "per-request admission timeout")
	kubeconfig := fs.String("kubeconfig", "", "explicit kubeconfig path; empty uses in-cluster config")
	requestFile := fs.String("request-file", "", "strict JSON workload request file (required)")
	namespaceOverride := fs.String("namespace", "", "optional namespace override for the request file")
	snapshotPath := fs.String("telemetry-snapshot", "", "card telemetry snapshot JSON (required)")
	topologyFile := fs.String("topology-file", "", "optional topology JSON file")
	deviceMapFile := fs.String("device-map", "", "strict DRA device mapping file supplying exact device candidates (required)")
	driverName := fs.String("driver-name", "dra.gpu-reconcile.io", "DRA driver name used in the exact selector")
	deviceClass := fs.String("device-class", "gpu-reconcile", "DeviceClass name used in the ResourceClaim")
	attributeDomain := fs.String("attribute-domain", "gpu-reconcile.io", "ResourceSlice attribute domain used by the exact selector")
	deviceType := fs.String("device-type", "fake-gpu", "ResourceSlice type attribute value used by the exact selector")
	marginMiB := fs.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := fs.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables the age check")
	interferenceWeight := fs.Float64("interference-weight", 1, "scoring interference weight")
	gapWeight := fs.Float64("gap-weight", 1, "scoring gap weight")
	packingWeight := fs.Float64("packing-weight", 0.5, "scoring packing weight")
	createPod := fs.Bool("create-pod", false, "also create the Pod referencing the ResourceClaim")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *admissionURL == "" || *requestFile == "" || *snapshotPath == "" || *deviceMapFile == "" {
		return errors.New("placement-controller: -admission-url, -request-file, -telemetry-snapshot, and -device-map are required")
	}
	if *marginMiB < 0 || *maxAge < 0 {
		return errors.New("placement-controller: -margin-mib and -max-age must be >= 0")
	}
	if *admissionTimeout <= 0 {
		return errors.New("placement-controller: -admission-timeout must be > 0")
	}
	weights := scoring.Weights{Interference: *interferenceWeight, Gap: *gapWeight, Packing: *packingWeight}
	if !validWeights(weights) {
		return errors.New("placement-controller: scoring weights must be finite, >= 0, and sum to > 0")
	}
	req, err := loadRequest(*requestFile)
	if err != nil {
		return err
	}
	if *namespaceOverride != "" {
		req.Namespace = *namespaceOverride
	}
	now := time.Now().UnixMilli()
	cards, _, err := telemetry.Load(*snapshotPath, now, maxAge.Milliseconds())
	if err != nil {
		return fmt.Errorf("placement-controller: load snapshot: %w", err)
	}
	var topo *topology.Topology
	if *topologyFile != "" {
		spec, err := topology.LoadSpec(*topologyFile)
		if err != nil {
			return fmt.Errorf("placement-controller: topology file: %w", err)
		}
		loaded, err := topology.New(spec)
		if err != nil {
			return fmt.Errorf("placement-controller: topology file: %w", err)
		}
		topo = loaded
	}
	set, err := dra.LoadCardMappings(*deviceMapFile)
	if err != nil {
		return fmt.Errorf("placement-controller: device map: %w", err)
	}
	devices := make([]placement.Device, 0, len(set.Mappings()))
	for _, mapping := range set.Mappings() {
		devices = append(devices, placement.Device{
			PoolID: mapping.Pool, DeviceID: mapping.Device, PartitionID: mapping.PartitionID,
			CardID: mapping.CardID, CapacitySlices: mapping.SliceCount, CapacityMemoryMiB: mapping.MemoryMiB,
			Healthy: true,
		})
	}
	leaseClient, err := buildAdmissionClient(*admissionURL, os.Getenv(*tokenEnv), *caFile, *admissionTimeout)
	if err != nil {
		return fmt.Errorf("placement-controller: %w", err)
	}
	leases, err := leaseClient.StatusLeases(context.Background())
	if err != nil {
		return fmt.Errorf("placement-controller: list admission leases: %w", err)
	}
	kubeClient, err := buildKubeClient(*kubeconfig)
	if err != nil {
		return fmt.Errorf("placement-controller: %w", err)
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = "default"
	}
	prealloc := &claim.Preallocator{
		Admission:  leaseClient,
		Claims:     kubeClient.ResourceV1().ResourceClaims(namespace),
		DriverName: *driverName, DeviceClassName: *deviceClass,
		AttributeDomain: *attributeDomain, DeviceType: *deviceType,
	}
	if *createPod {
		prealloc.Pods = kubeClient.CoreV1().Pods(namespace)
	}
	result, err := prealloc.Preallocate(context.Background(), req.claimRequest(), claim.PlacementInputs{
		NowMillis: now,
		Gate:      reconcile.Gate{MarginMiB: *marginMiB, MaxAgeMillis: maxAge.Milliseconds()},
		Checker:   feasibility.Checker{},
		Policy:    scheduling.Policy{Base: scoring.Scorer{Weights: weights}},
		Topology:  topo,
		Inventory: cards,
		Leases:    leases,
		Devices:   devices,
	})
	if err != nil {
		return err
	}
	summary := struct {
		LeaseID     string `json:"lease_id"`
		LeaseState  string `json:"lease_state"`
		ClaimName   string `json:"claim_name"`
		PodName     string `json:"pod_name,omitempty"`
		Node        string `json:"node"`
		CardID      string `json:"card_id"`
		PoolID      string `json:"pool_id"`
		DeviceID    string `json:"device_id"`
		PartitionID string `json:"partition_id,omitempty"`
	}{
		LeaseID: result.Lease.ID, LeaseState: result.Lease.State,
		ClaimName: result.Target.ClaimName, PodName: result.Target.PodName,
		Node: result.Target.Node, CardID: result.Target.CardID, PoolID: result.Target.PoolID,
		DeviceID: result.Target.DeviceID, PartitionID: result.Target.PartitionID,
	}
	if result.Pod == nil {
		summary.PodName = ""
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(summary)
}

func (r fileRequest) claimRequest() claim.Request {
	return claim.Request{
		ID: r.ID, Namespace: r.Namespace, ClaimName: r.ClaimName, PodName: r.PodName,
		Pod: model.Pod{
			ID: r.Pod.ID, PodUID: r.Pod.PodUID, Slices: r.Pod.Slices, MemoryMiB: r.Pod.MemoryMiB,
			DurationMillis: r.Pod.DurationMillis, DeadlineMillis: r.Pod.DeadlineMillis,
			Priority: r.Pod.Priority, Tenant: r.Pod.Tenant, Sensitive: r.Pod.Sensitive,
		},
		EarliestStartMillis: r.EarliestStartMillis, DurationMillis: r.DurationMillis,
		TopologyConstraint: r.TopologyConstraint, PodImage: r.PodImage, PodCommand: r.PodCommand,
		Tolerations: append([]corev1.Toleration(nil), r.Tolerations...),
	}
}

func loadRequest(path string) (fileRequest, error) {
	var req fileRequest
	file, err := os.Open(path)
	if err != nil {
		return req, fmt.Errorf("placement-controller: request file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxRequestBytes+1))
	if err != nil {
		return req, fmt.Errorf("placement-controller: read request: %w", err)
	}
	if len(data) > maxRequestBytes {
		return req, errors.New("placement-controller: request file exceeds 1 MiB")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return req, fmt.Errorf("placement-controller: decode request: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return req, errors.New("placement-controller: request file must contain one JSON object")
	}
	return req, nil
}

func validWeights(weights scoring.Weights) bool {
	total := 0.0
	for _, value := range []float64{weights.Interference, weights.Gap, weights.Packing} {
		if value < 0 || value != value || value > 1e308 {
			return false
		}
		total += value
	}
	return total > 0 && total <= 1e308
}

func buildAdmissionClient(rawURL, token, caFile string, timeout time.Duration) (*admissionclient.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read -admission-ca: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("-admission-ca contains no certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	httpClient := &http.Client{Timeout: timeout, Transport: transport}
	return admissionclient.NewWithConfig(admissionclient.Config{BaseURL: rawURL, Token: token, HTTPClient: httpClient})
}

func buildKubeClient(kubeconfig string) (kubernetes.Interface, error) {
	var (
		cfg *rest.Config
		err error
	)
	if kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	} else {
		cfg, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("build Kubernetes config: %w", err)
	}
	return kubernetes.NewForConfig(cfg)
}

var (
	_ claim.ClaimClient = (typedresource.ResourceClaimInterface)(nil)
	_ claim.PodClient   = (typedcore.PodInterface)(nil)
)
