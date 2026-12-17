// Serving and kubelet registration. One unix socket hosts both the plugin
// registration service and the DRA plugin service: kubelet calls GetInfo on
// the socket it finds in the plugin directory, and because PluginInfo.Endpoint
// is empty it uses the same socket for NodePrepareResources and
// NodeUnprepareResources.
package driver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"google.golang.org/grpc"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
	registerapi "k8s.io/kubelet/pkg/apis/pluginregistration/v1"
)

// Serve listens on a unix socket and hosts both kubelet-facing services
// until ctx is canceled.
func Serve(ctx context.Context, server *Server, driverName, socketPath string, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o755); err != nil {
		return fmt.Errorf("driver: create plugin dir: %w", err)
	}
	// A stale socket from a crashed predecessor would fail net.Listen.
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("driver: remove stale socket: %w", err)
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("driver: listen on %s: %w", socketPath, err)
	}
	grpcServer := grpc.NewServer()
	drapb.RegisterDRAPluginServer(grpcServer, server)
	registerapi.RegisterRegistrationServer(grpcServer, &registrationServer{driverName: driverName})

	errCh := make(chan error, 1)
	go func() {
		if err := grpcServer.Serve(listener); err != nil {
			errCh <- err
		}
	}()
	log.Info("serving DRA plugin", "driver", driverName, "socket", socketPath)
	select {
	case <-ctx.Done():
		grpcServer.GracefulStop()
		return nil
	case err := <-errCh:
		return fmt.Errorf("driver: serve: %w", err)
	}
}

// registrationServer answers kubelet's GetInfo. SupportedVersions carries the
// gRPC service name the kubelet expects since Kubernetes 1.34 (v1.DRAPlugin),
// and an empty Endpoint tells kubelet to reuse this socket for the plugin API.
type registrationServer struct {
	registerapi.UnimplementedRegistrationServer
	driverName string
}

// GetInfo implements the registration service.
func (r *registrationServer) GetInfo(context.Context, *registerapi.InfoRequest) (*registerapi.PluginInfo, error) {
	return &registerapi.PluginInfo{
		Type:              registerapi.DRAPlugin,
		Name:              r.driverName,
		SupportedVersions: []string{drapb.DRAPluginService},
	}, nil
}

// NotifyRegistrationStatus logs the kubelet's decision.
func (r *registrationServer) NotifyRegistrationStatus(_ context.Context, status *registerapi.RegistrationStatus) (*registerapi.RegistrationStatusResponse, error) {
	if status != nil && status.Error != "" {
		slog.Error("kubelet registration failed", "driver", r.driverName, "error", status.Error)
	} else {
		slog.Info("kubelet registration succeeded", "driver", r.driverName)
	}
	return &registerapi.RegistrationStatusResponse{}, nil
}
