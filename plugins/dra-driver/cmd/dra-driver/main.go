// Command dra-driver is a kubelet Dynamic Resource Allocation driver over the
// repository's allocation core. It registers with the kubelet plugin manager,
// publishes one ResourceSlice for its node, and prepares CDI devices for
// claims the scheduler allocated on this node.
//
// The driver is a conformance fixture for kind single-node clusters: devices
// are synthetic, each container mount is a read-only host file, and there is
// no real GPU behind a prepared device. See plugins/dra-driver/README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/dra-driver/internal/driver"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	if err := run(); err != nil {
		slog.Error("dra-driver exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		driverName              string
		nodeName                string
		deviceCount             int
		deviceMemoryMiB         int64
		deviceMapFile           string
		ownershipFile           string
		pluginDir               string
		cdiDir                  string
		deviceNodePrefix        string
		stateFile               string
		kubeconfig              string
		publish                 bool
		prepareDirs             bool
		admissionURL            string
		admissionTokenEnv       string
		admissionCA             string
		admissionTenant         string
		admissionTimeout        time.Duration
		requireTerminalEvidence bool
	)
	flag.StringVar(&driverName, "driver-name", "dra.gpu-reconcile.io", "DRA driver name (also the CDI vendor)")
	flag.StringVar(&nodeName, "node-name", os.Getenv("NODE_NAME"), "node this driver runs on (default $NODE_NAME)")
	flag.IntVar(&deviceCount, "device-count", 2, "number of synthetic GPU devices to publish when no device mapping is set")
	flag.Int64Var(&deviceMemoryMiB, "device-memory-mib", 8192, "memory capacity per legacy synthetic device, in MiB")
	flag.StringVar(&deviceMapFile, "device-map", "", "optional strict JSON file mapping DRA (pool, device) pairs to canonical card identity and capacity; enabling or changing it changes the device set and pool generation, so existing claims must be unprepared and the node drained before rollout")
	flag.StringVar(&ownershipFile, "ownership-file", "", "optional strict JSON ownership manifest; when set, every published card must be assigned to owner dra and match its identity")
	flag.StringVar(&pluginDir, "plugin-dir", "/var/lib/kubelet/plugins_registry", "kubelet plugin registration directory")
	flag.StringVar(&cdiDir, "cdi-dir", "/var/run/cdi", "CDI spec directory the container runtime scans")
	flag.StringVar(&deviceNodePrefix, "device-node-prefix", "/dev/gpu-reconcile-fake-", "path prefix of the node's stand-in character devices; device <d> uses <prefix><d>")
	flag.StringVar(&stateFile, "state-file", "/var/lib/kubelet/plugins_registry/dra.gpu-reconcile.io/state.json", "file persisting prepared claims across restarts")
	flag.StringVar(&kubeconfig, "kubeconfig", "", "kubeconfig path (empty means in-cluster config)")
	flag.BoolVar(&publish, "publish", true, "publish a ResourceSlice for the node")
	flag.BoolVar(&prepareDirs, "prepare-host-dirs", false, "create and chown the host plugin/CDI directories, then exit")
	flag.StringVar(&admissionURL, "admission-url", "", "optional admission service base URL; when set, prepare creates/activates exact-device leases before CDI and unprepare completes them")
	flag.StringVar(&admissionTokenEnv, "admission-token-env", "ADMISSION_TOKEN", "environment variable holding the admission bearer token; empty means open mode")
	flag.StringVar(&admissionCA, "admission-ca", "", "optional PEM CA bundle for an https -admission-url")
	flag.StringVar(&admissionTenant, "admission-tenant", "", "optional tenant metadata for leases created by the driver")
	flag.DurationVar(&admissionTimeout, "admission-timeout", 10*time.Second, "per-request admission timeout")
	flag.BoolVar(&requireTerminalEvidence, "require-terminal-evidence", false, "send caller-attested PodGone/DeviceReleased evidence when unprepare releases active/pending leases (requires -admission-url)")
	flag.Parse()

	if prepareDirs {
		if err := prepareHostDirs(pluginDir, cdiDir, 65532, 65532); err != nil {
			return err
		}
		return nil
	}
	if nodeName == "" {
		return fmt.Errorf("dra-driver: -node-name is required (or set $NODE_NAME)")
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	// The allocation core owns one pool named after the node. Its generation
	// is the single source of truth; the slice publisher mirrors it and bumps
	// it through ReplacePool when the device set changes.
	devices, mapped, err := loadDevices(nodeName, deviceCount, deviceMemoryMiB, deviceMapFile)
	if err != nil {
		return err
	}
	allocator, err := dra.New([]dra.Pool{{ID: nodeName, Node: nodeName, Generation: 1, Devices: devices}}, nil)
	if err != nil {
		return err
	}
	if err := checkStartupOwnership(allocator, nodeName, ownershipFile); err != nil {
		return err
	}

	config, err := loadConfig(kubeconfig)
	if err != nil {
		return err
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("dra-driver: build client: %w", err)
	}
	getClaim := func(ctx context.Context, namespace, name string) (*resourceapi.ResourceClaim, error) {
		return client.ResourceV1().ResourceClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	}

	cdiWriter := &driver.CDIWriter{
		Dir:              cdiDir,
		DriverName:       driverName,
		DeviceNodePrefix: deviceNodePrefix,
	}
	state := &driver.StateStore{Path: stateFile}
	server, err := driver.NewServer(driverName, nodeName, allocator, cdiWriter, state, getClaim, logger)
	if err != nil {
		return err
	}
	if admissionURL != "" {
		leaseClient, err := buildLeaseClient(admissionURL, os.Getenv(admissionTokenEnv), admissionCA, admissionTimeout)
		if err != nil {
			return err
		}
		server.SetLeaseClient(leaseClient, admissionTenant)
	}
	if requireTerminalEvidence && admissionURL == "" {
		return fmt.Errorf("dra-driver: -require-terminal-evidence requires -admission-url")
	}
	server.SetRequireTerminalEvidence(requireTerminalEvidence)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if publish {
		sink := &driver.ClientSink{Slices: client.ResourceV1().ResourceSlices()}
		var publisher *driver.Publisher
		if mapped {
			publisher = driver.NewPublisherWithDevices(driverName, nodeName, devices, allocator, sink, logger)
		} else {
			publisher = driver.NewPublisher(driverName, nodeName, deviceCount, deviceMemoryMiB, allocator, sink, logger)
		}
		publisher.SetPreparedState(state)
		// Publish adopts the stored slice's generation when the device set is
		// unchanged, and refuses a device-set change or generation bump while
		// persisted prepared claims still exist, so a restart never reuses a
		// device a pre-restart container may still hold.
		if err := publishWithRetry(ctx, publisher); err != nil {
			return err
		}
	}

	// Replay persisted prepared claims after the slice is in place: Recover
	// fails closed if any entry no longer matches the active generation/device
	// set instead of dropping old-generation state or CDI specs.
	if err := server.Recover(); err != nil {
		return err
	}

	socketPath := filepath.Join(pluginDir, driverName+"-reg.sock")
	if err := driver.Serve(ctx, server, driverName, socketPath, logger); err != nil {
		return err
	}
	if leaked := len(allocator.Claims()); leaked > 0 {
		logger.Warn("exiting with prepared claims; kubelet will re-register and retry", "claims", leaked)
	}
	return nil
}

// loadDevices builds the node pool's devices either from the strict mapping
// file or from the legacy synthetic gpu-N loop. A mapping changes the device
// set and pool generation; existing claims must be unprepared and the node
// drained before enabling or changing it.
func loadDevices(nodeName string, deviceCount int, deviceMemoryMiB int64, deviceMapFile string) ([]dra.Device, bool, error) {
	if deviceMapFile != "" {
		mapping, err := dra.LoadCardMappings(deviceMapFile)
		if err != nil {
			return nil, false, err
		}
		devices, err := mapping.Devices(nodeName, nodeName)
		if err != nil {
			return nil, false, err
		}
		return devices, true, nil
	}
	if deviceCount < 1 {
		return nil, false, fmt.Errorf("dra-driver: -device-count must be at least 1")
	}
	devices := make([]dra.Device, 0, deviceCount)
	for i := 0; i < deviceCount; i++ {
		id := fmt.Sprintf("gpu-%d", i)
		devices = append(devices, dra.Device{
			ID:      id,
			Healthy: true,
			Card:    model.Card{ID: id, Node: nodeName, MemoryMiB: deviceMemoryMiB, SliceCount: 1},
		})
	}
	return devices, false, nil
}

// checkStartupOwnership enforces the optional mutual-exclusion contract at
// startup: every card this driver publishes must be assigned to owner dra in
// the manifest with matching identity. The manifest is a static deployment
// contract, not a shared atomic occupancy authority; the admission/lease path
// must be configured with the complementary lease-owned cards.
func checkStartupOwnership(allocator *dra.Allocator, nodeName, ownershipFile string) error {
	if ownershipFile == "" {
		return nil
	}
	policy, err := cardownership.LoadPolicy(ownershipFile)
	if err != nil {
		return err
	}
	pool, ok := allocator.Pool(nodeName)
	if !ok {
		return fmt.Errorf("dra-driver: allocator has no pool %q", nodeName)
	}
	cards := make([]model.Card, 0, len(pool.Devices))
	for _, device := range pool.Devices {
		cards = append(cards, device.Card)
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return fmt.Errorf("dra-driver: %w", err)
	}
	for _, card := range cards {
		if err := policy.Check(card, cardownership.CardOwnerDRA); err != nil {
			return err
		}
	}
	return nil
}

// loadConfig prefers an explicit kubeconfig and falls back to in-cluster
// credentials, which is what the DaemonSet uses.
func loadConfig(kubeconfig string) (*rest.Config, error) {
	if kubeconfig != "" {
		return clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("dra-driver: in-cluster config: %w", err)
	}
	return config, nil
}

// publishWithRetry covers the window before the API service is reachable from
// a fresh node.
func publishWithRetry(ctx context.Context, publisher *driver.Publisher) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = publisher.Publish(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		}
	}
	return err
}
