package leaseagent

import (
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Annotation constants written by the scheduling gate controller to correlate
// a Pod with its admission lease.
const (
	AnnotationLeaseID     = "gpu-reconcile/lease-id"
	AnnotationLeaseCardID = "gpu-reconcile/lease-card-id"
	AnnotationLeaseNode   = "gpu-reconcile/lease-node"
)

// DeviceReleaseObservation is an independent observation that the device or
// claim bound to a lease has been released. ObservedAtMillis zero means the
// observation was taken at the planning clock; a nonzero value is checked
// against the lease lifetime by the admission contract.
type DeviceReleaseObservation struct {
	Released         bool
	ObservedAtMillis int64
}

// DeviceReleaseSource supplies independent device-release observations. A
// source must not derive release from Pod lifecycle state: Pod-gone and
// device-release are separate facts.
type DeviceReleaseSource interface {
	ObserveDeviceRelease(record model.Lease) (DeviceReleaseObservation, error)
}

type deviceReleaseObserverFunc func(model.Lease) bool

func (f deviceReleaseObserverFunc) ObserveDeviceRelease(record model.Lease) (DeviceReleaseObservation, error) {
	return DeviceReleaseObservation{Released: f(record)}, nil
}

// StaticDeviceReleaseSource is an explicit in-memory source for tests and
// synthetic functional runs. Entries are keyed by lease ID; a missing entry is
// not released.
type StaticDeviceReleaseSource struct {
	mu           sync.Mutex
	observations map[string]DeviceReleaseObservation
}

// NewStaticDeviceReleaseSource creates an empty static release source.
func NewStaticDeviceReleaseSource() *StaticDeviceReleaseSource {
	return &StaticDeviceReleaseSource{observations: make(map[string]DeviceReleaseObservation)}
}

// SetRelease records a released observation for leaseID. observedAtMillis zero
// uses the planning clock.
func (s *StaticDeviceReleaseSource) SetRelease(leaseID string, observedAtMillis int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observations == nil {
		s.observations = make(map[string]DeviceReleaseObservation)
	}
	s.observations[leaseID] = DeviceReleaseObservation{Released: true, ObservedAtMillis: observedAtMillis}
}

// Clear removes any observation for leaseID.
func (s *StaticDeviceReleaseSource) Clear(leaseID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.observations, leaseID)
}

// ObserveDeviceRelease returns the configured observation for the lease.
func (s *StaticDeviceReleaseSource) ObserveDeviceRelease(record model.Lease) (DeviceReleaseObservation, error) {
	if s == nil {
		return DeviceReleaseObservation{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observations[record.ID], nil
}
