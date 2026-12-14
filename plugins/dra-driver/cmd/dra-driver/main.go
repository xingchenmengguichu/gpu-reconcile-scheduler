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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/dra-driver/internal/driver"
	resourceapi "k8s.io/api/resource/v1beta1"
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
		driverName       string
		nodeName         string
		deviceCount      int
		deviceMemoryMiB  int64
		pluginDir        string
		cdiDir           string
		deviceNodePrefix string
		stateFile        string
		kubeconfig       string
		publish          bool
	)
	flag.StringVar(&driverName, "driver-name", "dra.gpu-reconcile.io", "DRA driver name (also the CDI vendor)")
	flag.StringVar(&nodeName, "node-name", os.Getenv("NODE_NAME"), "node this driver runs on (default $NODE_NAME)")
	flag.IntVar(&deviceCount, "device-count", 2, "number of synthetic GPU devices to publish")
	flag.Int64Var(&deviceMemoryMiB, "device-memory-mib", 8192, "memory capacity per device, in MiB")
	flag.StringVar(&pluginDir, "plugin-dir", "/var/lib/kubelet/plugins_registry", "kubelet plugin registration directory")
	flag.StringVar(&cdiDir, "cdi-dir", "/var/run/cdi", "CDI spec directory the container runtime scans")
	flag.StringVar(&deviceNodePrefix, "device-node-prefix", "/dev/gpu-reconcile-fake-", "path prefix of the node's stand-in character devices; device <d> uses <prefix><d>")
	flag.StringVar(&stateFile, "state-file", "/var/lib/kubelet/plugins_registry/dra.gpu-reconcile.io/state.json", "file persisting prepared claims across restarts")
	flag.StringVar(&kubeconfig, "kubeconfig", "", "kubeconfig path (empty means in-cluster config)")
	flag.BoolVar(&publish, "publish", true, "publish a ResourceSlice for the node")
	flag.Parse()

	if nodeName == "" {
		return fmt.Errorf("dra-driver: -node-name is required (or set $NODE_NAME)")
	}
	if deviceCount < 1 {
		return fmt.Errorf("dra-driver: -device-count must be at least 1")
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	// The allocation core owns one pool named after the node. Its generation
	// stays 1 for the process lifetime; the slice publisher mirrors it.
	devices := make([]dra.Device, 0, deviceCount)
	for i := 0; i < deviceCount; i++ {
		id := fmt.Sprintf("gpu-%d", i)
		devices = append(devices, dra.Device{
			ID:      id,
			Healthy: true,
			Card:    model.Card{ID: id, Node: nodeName, MemoryMiB: deviceMemoryMiB, SliceCount: 1},
		})
	}
	allocator, err := dra.New([]dra.Pool{{ID: nodeName, Node: nodeName, Generation: 1, Devices: devices}}, nil)
	if err != nil {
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
		return client.ResourceV1beta1().ResourceClaims(namespace).Get(ctx, name, metav1.GetOptions{})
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if publish {
		sink := &driver.ClientSink{Slices: client.ResourceV1beta1().ResourceSlices()}
		publisher := driver.NewPublisher(driverName, nodeName, deviceCount, deviceMemoryMiB, sink, logger)
		// Continue the previous run's generation so a restarted driver never
		// republishes a generation that existing allocations reference. A
		// changed device set bumps the generation inside Publish.
		if existing, err := client.ResourceV1beta1().ResourceSlices().Get(ctx, driver.SliceName(driverName, nodeName), metav1.GetOptions{}); err == nil {
			publisher.RestoreGeneration(existing.Spec.Pool.Generation)
		}
		if err := publishWithRetry(ctx, publisher); err != nil {
			return err
		}
	}

	// Replay persisted prepared claims after the slice is in place: entries
	// whose generation no longer matches are dropped there.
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
