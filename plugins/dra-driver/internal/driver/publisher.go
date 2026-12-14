// Publisher keeps one ResourceSlice per node in sync with the local device
// set. The pool name is the node name so pools from different nodes cannot
// collide, and every device change bumps the pool generation, which invalidates
// allocations that were made against the previous generation.
package driver

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	resourceapi "k8s.io/api/resource/v1beta1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SliceSink persists one desired ResourceSlice. Current returns the stored
// slice or nil when it does not exist.
type SliceSink interface {
	Ensure(ctx context.Context, want *resourceapi.ResourceSlice) error
	Current(ctx context.Context, name string) (*resourceapi.ResourceSlice, error)
}

// Publisher owns the desired device set and its slice generation.
type Publisher struct {
	mu         sync.Mutex
	driverName string
	nodeName   string
	sliceName  string
	generation int64
	devices    []resourceapi.Device
	sink       SliceSink
	log        *slog.Logger
}

// NewPublisher seeds a publisher with count devices of the given memory. The
// first generation is 1; restoreFromExisting can continue a previous run's
// generation instead.
func NewPublisher(driverName, nodeName string, count int, deviceMemoryMiB int64, sink SliceSink, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	devices := make([]resourceapi.Device, 0, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("gpu-%d", i)
		devices = append(devices, resourceapi.Device{
			Name: name,
			Basic: &resourceapi.BasicDevice{
				Attributes: map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
					resourceapi.QualifiedName("gpu-reconcile.io/type"): {StringValue: ptrTo("fake-gpu")},
				},
				Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
					resourceapi.QualifiedName("mem"): {Value: *resource.NewQuantity(deviceMemoryMiB*1024*1024, resource.BinarySI)},
				},
			},
		})
	}
	return &Publisher{
		driverName: driverName,
		nodeName:   nodeName,
		sliceName:  SliceName(driverName, nodeName),
		generation: 1,
		devices:    devices,
		sink:       sink,
		log:        log,
	}
}

// SliceName maps a driver and node to the single ResourceSlice name this
// driver publishes per node.
func SliceName(driverName, nodeName string) string {
	name := driverName + "-" + nodeName
	out := make([]byte, 0, len(name))
	for _, char := range name {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' {
			out = append(out, byte(char))
		} else {
			out = append(out, '-')
		}
	}
	return string(out)
}

// RestoreGeneration adopts the stored slice's generation. Publishing an
// unchanged device set reuses that generation (same content, same
// generation, a legal no-op update); a changed set bumps it inside Publish.
func (p *Publisher) RestoreGeneration(current int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if current > p.generation {
		p.generation = current
	}
}

// Publish writes the desired slice through the sink. When the stored slice
// carries a different device set, the generation is bumped first: DRA treats
// a slice with unchanged generation as unchanged content, so republished
// devices at the same generation would not invalidate stale allocations.
func (p *Publisher) Publish(ctx context.Context) error {
	p.mu.Lock()
	generation := p.generation
	devices := append([]resourceapi.Device(nil), p.devices...)
	p.mu.Unlock()

	if existing, err := p.sink.Current(ctx, p.sliceName); err != nil {
		return fmt.Errorf("publisher: read slice %s: %w", p.sliceName, err)
	} else if existing != nil && !sameDeviceSet(existing.Spec.Devices, devices) {
		p.mu.Lock()
		p.generation++
		generation = p.generation
		p.mu.Unlock()
		p.log.Info("device set changed; bumping pool generation", "slice", p.sliceName, "generation", generation)
	}
	want := &resourceapi.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: p.sliceName},
		Spec: resourceapi.ResourceSliceSpec{
			Driver:   p.driverName,
			NodeName: p.nodeName,
			Pool:     resourceapi.ResourcePool{Name: p.nodeName, Generation: generation, ResourceSliceCount: 1},
			Devices:  devices,
		},
	}
	if err := p.sink.Ensure(ctx, want); err != nil {
		return fmt.Errorf("publisher: ensure slice %s: %w", p.sliceName, err)
	}
	p.log.Info("published ResourceSlice", "slice", p.sliceName, "node", p.nodeName, "generation", generation, "devices", len(devices))
	return nil
}

// sameDeviceSet compares device names and capacities, ignoring order and
// attributes.
func sameDeviceSet(existing, want []resourceapi.Device) bool {
	if len(existing) != len(want) {
		return false
	}
	key := func(device resourceapi.Device) string {
		parts := []string{device.Name}
		for _, cap := range device.Basic.Capacity {
			parts = append(parts, cap.Value.String())
		}
		return strings.Join(parts, "/")
	}
	seen := make(map[string]int, len(existing))
	for _, device := range existing {
		seen[key(device)]++
	}
	for _, device := range want {
		seen[key(device)]--
		if seen[key(device)] < 0 {
			return false
		}
	}
	return true
}

// Refresh bumps the generation and republishes. Claims allocated against the
// previous generation become stale.
func (p *Publisher) Refresh(ctx context.Context) error {
	p.mu.Lock()
	p.generation++
	p.mu.Unlock()
	return p.Publish(ctx)
}

// ClientSink applies slices through the Kubernetes API with conflict retries.
type ClientSink struct {
	// Slices is the ResourceSlice namespace-less client.
	Slices SliceClient
}

// SliceClient is the subset of the typed client the sink needs.
type SliceClient interface {
	Get(ctx context.Context, name string, opts metav1.GetOptions) (*resourceapi.ResourceSlice, error)
	Create(ctx context.Context, slice *resourceapi.ResourceSlice, opts metav1.CreateOptions) (*resourceapi.ResourceSlice, error)
	Update(ctx context.Context, slice *resourceapi.ResourceSlice, opts metav1.UpdateOptions) (*resourceapi.ResourceSlice, error)
}

// Current returns the stored slice, or nil when it does not exist.
func (c *ClientSink) Current(ctx context.Context, name string) (*resourceapi.ResourceSlice, error) {
	slice, err := c.Slices.Get(ctx, name, metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return slice, nil
}

// Ensure creates the slice when missing and updates it when the spec differs,
// retrying on API conflicts.
func (c *ClientSink) Ensure(ctx context.Context, want *resourceapi.ResourceSlice) error {
	for attempt := 0; attempt < 5; attempt++ {
		existing, err := c.Slices.Get(ctx, want.Name, metav1.GetOptions{})
		if errors.IsNotFound(err) {
			if _, err := c.Slices.Create(ctx, want, metav1.CreateOptions{}); err == nil || errors.IsAlreadyExists(err) {
				return nil
			} else {
				return err
			}
		}
		if err != nil {
			return err
		}
		if sliceEqual(existing, want) {
			return nil
		}
		updated := want.DeepCopy()
		updated.ResourceVersion = existing.ResourceVersion
		if _, err := c.Slices.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
			if errors.IsConflict(err) {
				continue
			}
			return err
		}
		return nil
	}
	return fmt.Errorf("ensure slice %s: too many conflicts", want.Name)
}

// sliceEqual compares the fields this driver owns.
func sliceEqual(existing, want *resourceapi.ResourceSlice) bool {
	if existing == nil {
		return false
	}
	return existing.Spec.Driver == want.Spec.Driver &&
		existing.Spec.NodeName == want.Spec.NodeName &&
		existing.Spec.Pool.Name == want.Spec.Pool.Name &&
		existing.Spec.Pool.Generation == want.Spec.Pool.Generation &&
		existing.Spec.Pool.ResourceSliceCount == want.Spec.Pool.ResourceSliceCount &&
		len(existing.Spec.Devices) == len(want.Spec.Devices)
}

func ptrTo(value string) *string { return &value }
