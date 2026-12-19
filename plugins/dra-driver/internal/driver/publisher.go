// Publisher keeps one ResourceSlice per node in sync with the local device
// set. The pool name is the node name so pools from different nodes cannot
// collide, and every device change bumps the pool generation, which invalidates
// allocations that were made against the previous generation.
package driver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ResourceSlice device attributes. Legacy publishers publish only the type
// attribute; mapped publishers add canonical card identity attributes when the
// corresponding identity value is present.
const (
	attributeType           = resourceapi.QualifiedName("gpu-reconcile.io/type")
	attributeCardID         = resourceapi.QualifiedName("gpu-reconcile.io/card-id")
	attributeCardUUID       = resourceapi.QualifiedName("gpu-reconcile.io/card-uuid")
	attributeCardPCIAddress = resourceapi.QualifiedName("gpu-reconcile.io/card-pci-address")
	attributeForm           = resourceapi.QualifiedName("gpu-reconcile.io/form")
	attributePartitionID    = resourceapi.QualifiedName("gpu-reconcile.io/partition-id")
)

// SliceSink persists one desired ResourceSlice. Current returns the stored
// slice or nil when it does not exist.
type SliceSink interface {
	Ensure(ctx context.Context, want *resourceapi.ResourceSlice) error
	Current(ctx context.Context, name string) (*resourceapi.ResourceSlice, error)
}

// Publisher keeps the desired device set and publishes it at the allocation
// core's pool generation. The allocator is the single source of truth: a
// device-set change replaces the pool at a newer generation, which marks
// claims against the old generation stale, and the slice mirrors that value.
//
// Publish and Refresh hold the allocator lifecycle lock shared with Server
// prepare/unprepare/recovery, so a generation bump cannot interleave with a
// prepare that allocated at the old generation and has not yet persisted its
// prepared state. When prepared-claim state is attached, the last published
// device/mapping digest is also persisted; a changed mapping fails closed
// until an operator drains claims and removes the persisted state file,
// because Kubernetes DeviceRequestAllocationResult carries no generation or
// card identity for allocated-but-unprepared claims.
type Publisher struct {
	mu          sync.Mutex
	driverName  string
	nodeName    string
	sliceName   string
	devices     []resourceapi.Device
	cardDevices []dra.Device
	mapped      bool
	allocator   *dra.Allocator
	sink        SliceSink
	state       *StateStore
	log         *slog.Logger
	// testHookBeforeLock, when non-nil, runs immediately before the publisher
	// acquires the allocator lifecycle lock. Tests use it to coordinate
	// deterministic interleavings with Server prepare/recovery.
	testHookBeforeLock func()
}

func (p *Publisher) acquireLifecycle() func() {
	p.mu.Lock()
	hook := p.testHookBeforeLock
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return p.allocator.LockLifecycle()
}

// SetPreparedState attaches the prepared-claim state store that Publish and
// Refresh consult before changing the pool generation. While any prepared
// claim is recorded, a device-set change or generation bump is refused because
// the previous containers may still hold those devices; the state and CDI
// specs are left intact until kubelet unprepares them.
func (p *Publisher) SetPreparedState(store *StateStore) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = store
}

func (p *Publisher) preparedState() *StateStore {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// NewPublisher seeds a publisher with count synthetic legacy devices of the
// given memory. The allocator must own the node's pool; its generation is
// authoritative. The published slice and replacement cards match the legacy
// synthetic identity exactly.
func NewPublisher(driverName, nodeName string, count int, deviceMemoryMiB int64, allocator *dra.Allocator, sink SliceSink, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	devices := make([]resourceapi.Device, 0, count)
	cardDevices := make([]dra.Device, 0, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("gpu-%d", i)
		cardDevices = append(cardDevices, dra.Device{
			ID:      name,
			Healthy: true,
			Card:    model.Card{ID: name, Node: nodeName, MemoryMiB: deviceMemoryMiB, SliceCount: 1},
		})
		devices = append(devices, resourceapi.Device{
			Name: name,
			Attributes: map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
				attributeType: {StringValue: ptrTo("fake-gpu")},
			},
			Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
				resourceapi.QualifiedName("mem"): {Value: *resource.NewQuantity(deviceMemoryMiB*1024*1024, resource.BinarySI)},
			},
		})
	}
	return &Publisher{
		driverName:  driverName,
		nodeName:    nodeName,
		sliceName:   SliceName(driverName, nodeName),
		devices:     devices,
		cardDevices: cardDevices,
		allocator:   allocator,
		sink:        sink,
		log:         log,
	}
}

// NewPublisherWithDevices seeds a publisher from explicit mapped devices. It
// preserves each Device.Card identity (node, canonical card ID, UUID, PCI
// address, form) and capacity for slice attributes and pool replacement.
// Enabling or changing a mapping changes the published device set and bumps
// the pool generation on publish; existing claims must be unprepared and the
// node drained before that generation change is allowed, because persisted
// prepared claims fail closed against a changed device set.
func NewPublisherWithDevices(driverName, nodeName string, cardDevices []dra.Device, allocator *dra.Allocator, sink SliceSink, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	copied := append([]dra.Device(nil), cardDevices...)
	sort.SliceStable(copied, func(i, j int) bool { return copied[i].ID < copied[j].ID })
	devices := make([]resourceapi.Device, 0, len(copied))
	for _, cardDevice := range copied {
		devices = append(devices, mappedSliceDevice(cardDevice))
	}
	return &Publisher{
		driverName:  driverName,
		nodeName:    nodeName,
		sliceName:   SliceName(driverName, nodeName),
		devices:     devices,
		cardDevices: copied,
		mapped:      true,
		allocator:   allocator,
		sink:        sink,
		log:         log,
	}
}

func mappedSliceDevice(device dra.Device) resourceapi.Device {
	attributes := map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
		attributeType: {StringValue: ptrTo("fake-gpu")},
	}
	if device.Card.ID != "" {
		attributes[attributeCardID] = resourceapi.DeviceAttribute{StringValue: ptrTo(device.Card.ID)}
	}
	if device.Card.UUID != "" {
		attributes[attributeCardUUID] = resourceapi.DeviceAttribute{StringValue: ptrTo(device.Card.UUID)}
	}
	if device.Card.PCIAddress != "" {
		attributes[attributeCardPCIAddress] = resourceapi.DeviceAttribute{StringValue: ptrTo(device.Card.PCIAddress)}
	}
	if device.Card.Form != "" {
		attributes[attributeForm] = resourceapi.DeviceAttribute{StringValue: ptrTo(string(device.Card.Form))}
	}
	if device.PartitionID != "" {
		attributes[attributePartitionID] = resourceapi.DeviceAttribute{StringValue: ptrTo(device.PartitionID)}
	}
	return resourceapi.Device{
		Name:       device.ID,
		Attributes: attributes,
		Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
			resourceapi.QualifiedName("mem"): {Value: *resource.NewQuantity(device.Card.MemoryMiB*1024*1024, resource.BinarySI)},
		},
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

// Publish writes the desired slice through the sink at the allocator's pool
// generation. A changed device set first replaces the allocator pool at a
// newer generation, which is what invalidates allocations against the old
// set; publishing the devices at the old generation would be a no-op to DRA.
// A stored slice ahead of the allocator is adopted so a restart never
// republishes an older generation.
//
// When prepared-claim state is attached, Publish fails closed before changing
// the pool or slice if any prepared claim exists and cannot be recovered at
// the target generation/device set. It never drops old-generation state or
// CDI specs to make a device-set change succeed. If kubelet removed the
// ResourceSlice after the plugin stayed deregistered (a normal DRA lifecycle),
// Publish rebuilds it at the common generation recorded by the prepared claims
// when the desired device set still contains every recorded device. That
// rebuild is refused for mapped publishers because StateEntry does not record
// mapped card identity, so a changed mapping under the same device name could
// otherwise be republished at the recorded generation while prepared claims
// still hold the old card.
func (p *Publisher) Publish(ctx context.Context) error {
	unlock := p.acquireLifecycle()
	defer unlock()
	return p.publishLocked(ctx)
}

// publishLocked is Publish with the allocator lifecycle lock already held.
func (p *Publisher) publishLocked(ctx context.Context) error {
	p.mu.Lock()
	devices := append([]resourceapi.Device(nil), p.devices...)
	cardDevices := append([]dra.Device(nil), p.cardDevices...)
	mapped := p.mapped
	state := p.state
	p.mu.Unlock()

	pool, ok := p.allocator.Pool(p.nodeName)
	if !ok {
		return fmt.Errorf("publisher: allocator has no pool %q", p.nodeName)
	}
	generation := pool.Generation
	existing, err := p.sink.Current(ctx, p.sliceName)
	if err != nil {
		return fmt.Errorf("publisher: read slice %s: %w", p.sliceName, err)
	}
	var entries []StateEntry
	if state != nil {
		entries, err = state.Load()
		if err != nil {
			return fmt.Errorf("publisher: load prepared claims before publish: %w", err)
		}
	}
	target := generation
	replace := false
	reason := ""
	if existing != nil {
		stored := existing.Spec.Pool.Generation
		switch {
		case !sameDeviceSet(existing.Spec.Devices, devices) || (mapped && !sameCardSet(pool.Devices, cardDevices)):
			if len(entries) > 0 {
				return fmt.Errorf("publisher: refusing to change the device set for pool %q: %d prepared claim(s) are still recorded; unprepare them before changing the device set", p.nodeName, len(entries))
			}
			target = stored + 1
			if target <= generation {
				target = generation + 1
			}
			replace = true
			reason = "device set changed; bumped pool generation"
		case stored > generation:
			target = stored
			replace = true
			reason = "adopted stored pool generation"
		}
	} else if len(entries) > 0 {
		if mapped {
			return fmt.Errorf("publisher: refusing to rebuild missing ResourceSlice for mapped pool %q: %d prepared claim(s) are still recorded; unprepare and drain before rebuilding because persisted state does not record mapped card identity", p.nodeName, len(entries))
		}
		recordedGeneration, err := preparedGeneration(entries)
		if err != nil {
			return err
		}
		if recordedGeneration < generation {
			return fmt.Errorf("publisher: %d prepared claim(s) are recorded at generation %d but the allocator is already at generation %d; refusing to rebuild a lower generation", len(entries), recordedGeneration, generation)
		}
		target = recordedGeneration
		if target > generation {
			replace = true
			reason = "rebuilt missing ResourceSlice at recorded generation"
		}
	}
	if len(entries) > 0 {
		if err := p.validatePreparedEntries(entries, target, devices); err != nil {
			return err
		}
	}
	digest := ""
	if state != nil {
		digest, err = p.checkMappingDigest(state)
		if err != nil {
			return err
		}
	}
	if replace {
		if err := p.replacePool(target); err != nil {
			return err
		}
		generation = target
		p.log.Info(reason, "slice", p.sliceName, "generation", generation)
	}
	want := &resourceapi.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: p.sliceName},
		Spec: resourceapi.ResourceSliceSpec{
			Driver:   p.driverName,
			NodeName: ptrTo(p.nodeName),
			Pool:     resourceapi.ResourcePool{Name: p.nodeName, Generation: generation, ResourceSliceCount: 1},
			Devices:  devices,
		},
	}
	if err := p.sink.Ensure(ctx, want); err != nil {
		return fmt.Errorf("publisher: ensure slice %s: %w", p.sliceName, err)
	}
	if state != nil {
		if err := state.RecordMappingDigest(digest); err != nil {
			return fmt.Errorf("publisher: record mapping digest for pool %q: %w", p.nodeName, err)
		}
	}
	p.log.Info("published ResourceSlice", "slice", p.sliceName, "node", p.nodeName, "generation", generation, "devices", len(devices))
	return nil
}

// checkMappingDigest computes the current mapping digest and rejects a change
// relative to the persisted baseline before any pool replacement or slice
// update.
func (p *Publisher) checkMappingDigest(state *StateStore) (string, error) {
	digest, err := p.mappingDigest()
	if err != nil {
		return "", err
	}
	storedDigest, err := state.MappingDigest()
	if err != nil {
		return "", fmt.Errorf("publisher: load mapping digest before publish: %w", err)
	}
	if storedDigest != "" && storedDigest != digest {
		return "", fmt.Errorf("publisher: refusing device/mapping change for pool %q: persisted mapping digest %s differs from current %s; drain allocated claims and remove %s to acknowledge a changed mapping", p.nodeName, storedDigest, digest, state.Path)
	}
	return digest, nil
}

// mappingDigest returns a stable SHA-256 digest of the published device set
// and mapped card identities/capacities. It is persisted with the prepared
// state so a later process with a different mapping fails closed even when no
// prepared claim exists yet: Kubernetes AllocationResult does not carry the
// pool generation or mapped card identity, so an allocated-but-unprepared
// claim could otherwise be prepared against a different card under the same
// device name.
func (p *Publisher) mappingDigest() (string, error) {
	p.mu.Lock()
	devices := append([]resourceapi.Device(nil), p.devices...)
	cardDevices := append([]dra.Device(nil), p.cardDevices...)
	mapped := p.mapped
	p.mu.Unlock()
	deviceSet, ok := canonicalDeviceSet(devices)
	if !ok {
		return "", fmt.Errorf("publisher: canonicalize devices for mapping digest")
	}
	type cardDigest struct {
		ID         string     `json:"id"`
		CardID     string     `json:"card_id"`
		Node       string     `json:"node"`
		UUID       string     `json:"uuid"`
		PCIAddress string     `json:"pci_address"`
		Form       model.Form `json:"form"`
		SliceCount int        `json:"slice_count"`
		MemoryMiB  int64      `json:"memory_mib"`
	}
	cards := make([]cardDigest, 0, len(cardDevices))
	for _, device := range cardDevices {
		cards = append(cards, cardDigest{
			ID: device.ID, CardID: device.Card.ID, Node: device.Card.Node,
			UUID: device.Card.UUID, PCIAddress: device.Card.PCIAddress,
			Form: device.Card.Form, SliceCount: device.Card.SliceCount,
			MemoryMiB: device.Card.MemoryMiB,
		})
	}
	sort.SliceStable(cards, func(i, j int) bool {
		if cards[i].ID != cards[j].ID {
			return cards[i].ID < cards[j].ID
		}
		if cards[i].CardID != cards[j].CardID {
			return cards[i].CardID < cards[j].CardID
		}
		return cards[i].Node < cards[j].Node
	})
	payload := struct {
		Mapped  bool            `json:"mapped"`
		Devices json.RawMessage `json:"devices"`
		Cards   []cardDigest    `json:"cards"`
	}{
		Mapped:  mapped,
		Devices: json.RawMessage(deviceSet),
		Cards:   cards,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("publisher: encode mapping digest: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// preparedGeneration returns the single positive generation shared by all
// prepared-claim entries. Mixed or non-positive generations cannot safely
// rebuild a missing pool.
func preparedGeneration(entries []StateEntry) (int64, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	generation := entries[0].Generation
	if generation <= 0 {
		return 0, fmt.Errorf("publisher: prepared claim %s has invalid generation %d; refusing to rebuild a missing ResourceSlice", entries[0].ClaimUID, generation)
	}
	for _, entry := range entries[1:] {
		if entry.Generation != generation {
			return 0, fmt.Errorf("publisher: prepared claims span generations %d and %d; refusing to rebuild a missing ResourceSlice", generation, entry.Generation)
		}
	}
	return generation, nil
}

func (p *Publisher) validatePreparedEntries(entries []StateEntry, generation int64, devices []resourceapi.Device) error {
	known := make(map[string]struct{}, len(devices))
	for _, device := range devices {
		known[device.Name] = struct{}{}
	}
	for _, entry := range entries {
		if entry.Pool != p.nodeName {
			return fmt.Errorf("publisher: prepared claim %s names pool %q, not node pool %q", entry.ClaimUID, entry.Pool, p.nodeName)
		}
		if _, ok := known[entry.Device]; !ok {
			return fmt.Errorf("publisher: prepared claim %s names device %q that is not in the desired device set", entry.ClaimUID, entry.Device)
		}
		if entry.Generation != generation {
			return fmt.Errorf("publisher: prepared claim %s is recorded at generation %d but the active pool generation is %d; refusing to publish over old-generation prepared devices", entry.ClaimUID, entry.Generation, generation)
		}
	}
	return nil
}

// sameDeviceSet compares names, capacities, and attributes independent of
// slice order. A canonical JSON encoding sorts device order and map keys so
// Go map iteration cannot make identical sets look different.
func sameDeviceSet(existing, want []resourceapi.Device) bool {
	if len(existing) != len(want) {
		return false
	}
	left, ok := canonicalDeviceSet(existing)
	if !ok {
		return false
	}
	right, ok := canonicalDeviceSet(want)
	if !ok {
		return false
	}
	return bytes.Equal(left, right)
}

func canonicalDeviceSet(devices []resourceapi.Device) ([]byte, bool) {
	sorted := append([]resourceapi.Device(nil), devices...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	data, err := json.Marshal(sorted)
	if err != nil {
		return nil, false
	}
	return data, true
}

// sameCardSet compares the desired mapped card identities and capacities with
// the allocator pool's cards independent of order. It catches card-only
// changes (for example slice_count, which ResourceSlice does not publish)
// while sameDeviceSet catches published attributes and capacity changes.
func sameCardSet(poolDevices, want []dra.Device) bool {
	if len(poolDevices) != len(want) {
		return false
	}
	left := append([]dra.Device(nil), poolDevices...)
	right := append([]dra.Device(nil), want...)
	sort.SliceStable(left, func(i, j int) bool { return left[i].ID < left[j].ID })
	sort.SliceStable(right, func(i, j int) bool { return right[i].ID < right[j].ID })
	for i := range left {
		leftCard, rightCard := left[i].Card, right[i].Card
		if left[i].ID != right[i].ID ||
			leftCard.ID != rightCard.ID ||
			leftCard.Node != rightCard.Node ||
			leftCard.UUID != rightCard.UUID ||
			leftCard.PCIAddress != rightCard.PCIAddress ||
			leftCard.Form != rightCard.Form ||
			leftCard.MemoryMiB != rightCard.MemoryMiB ||
			leftCard.SliceCount != rightCard.SliceCount {
			return false
		}
	}
	return true
}

// Refresh replaces the pool at a newer generation and republishes. Claims
// allocated against the previous generation become stale. It fails closed
// while prepared claims are recorded, because bumping the generation would
// let a new claim reuse a device a running container still holds. The
// allocator lifecycle lock is held across the state check, generation bump,
// and republish so Server prepare/unprepare/recovery cannot interleave.
func (p *Publisher) Refresh(ctx context.Context) error {
	unlock := p.acquireLifecycle()
	defer unlock()
	state := p.preparedState()
	if state != nil {
		entries, err := state.Load()
		if err != nil {
			return fmt.Errorf("publisher: load prepared claims before refresh: %w", err)
		}
		if len(entries) > 0 {
			return fmt.Errorf("publisher: refusing to change the device set for pool %q: %d prepared claim(s) are still recorded; unprepare them first", p.nodeName, len(entries))
		}
	}
	if state != nil {
		if _, err := p.checkMappingDigest(state); err != nil {
			return err
		}
	}
	generation, err := p.generation()
	if err != nil {
		return err
	}
	if err := p.replacePool(generation + 1); err != nil {
		return err
	}
	return p.publishLocked(ctx)
}

// generation reads the allocator's authoritative pool generation.
func (p *Publisher) generation() (int64, error) {
	pool, ok := p.allocator.Pool(p.nodeName)
	if !ok {
		return 0, fmt.Errorf("publisher: allocator has no pool %q", p.nodeName)
	}
	return pool.Generation, nil
}

// replacePool installs the desired devices at a newer generation. The
// allocator marks existing claims stale; kubelet re-prepares them. Mapped card
// identity is copied from the publisher's source devices rather than
// reconstructed from ResourceSlice attributes or capacity.
func (p *Publisher) replacePool(generation int64) error {
	pool := dra.Pool{ID: p.nodeName, Node: p.nodeName, Generation: generation}
	p.mu.Lock()
	pool.Devices = make([]dra.Device, 0, len(p.cardDevices))
	for _, device := range p.cardDevices {
		copied := device
		copied.Healthy = true
		if copied.Card.Node == "" {
			copied.Card.Node = p.nodeName
		}
		pool.Devices = append(pool.Devices, copied)
	}
	p.mu.Unlock()
	if _, err := p.allocator.ReplacePool(p.nodeName, pool); err != nil {
		return fmt.Errorf("publisher: replace pool %q at generation %d: %w", p.nodeName, generation, err)
	}
	return nil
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
			if _, err := c.Slices.Create(ctx, want, metav1.CreateOptions{}); err == nil {
				return nil
			} else if errors.IsAlreadyExists(err) {
				// Another writer created the slice between Get and Create.
				// Retry the loop so the stored generation/device set is
				// compared and updated instead of reporting false success.
				continue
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
		sameOptionalString(existing.Spec.NodeName, want.Spec.NodeName) &&
		existing.Spec.Pool.Name == want.Spec.Pool.Name &&
		existing.Spec.Pool.Generation == want.Spec.Pool.Generation &&
		existing.Spec.Pool.ResourceSliceCount == want.Spec.Pool.ResourceSliceCount &&
		sameDeviceSet(existing.Spec.Devices, want.Spec.Devices)
}

func sameOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func ptrTo(value string) *string { return &value }
