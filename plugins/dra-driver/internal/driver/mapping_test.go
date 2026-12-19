package driver

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

func mappedCardDevices() []dra.Device {
	return []dra.Device{
		{
			ID:      "gpu-0",
			Healthy: true,
			Card: model.Card{
				ID: "node-a/card-0", Node: testNode, UUID: "GPU-0000",
				PCIAddress: "0000:01:00.0", Form: model.FormWhole,
				MemoryMiB: 8192, SliceCount: 1,
			},
		},
		{
			ID:      "gpu-1",
			Healthy: true,
			Card: model.Card{
				ID: "node-a/card-1", Node: testNode, UUID: "GPU-1111",
				PCIAddress: "0000:02:00.0", Form: model.FormTimeSlice,
				MemoryMiB: 16384, SliceCount: 4,
			},
		},
	}
}

func mappedAllocatorAt(t *testing.T, generation int64, devices []dra.Device) *dra.Allocator {
	t.Helper()
	allocator, err := dra.New([]dra.Pool{{
		ID: testNode, Node: testNode, Generation: generation, Devices: append([]dra.Device(nil), devices...),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return allocator
}

func requireAttribute(t *testing.T, device resourceapi.Device, key resourceapi.QualifiedName, want string) {
	t.Helper()
	attribute, ok := device.Attributes[key]
	if !ok || attribute.StringValue == nil || *attribute.StringValue != want {
		t.Fatalf("device %q attribute %q = %+v, want %q", device.Name, key, attribute, want)
	}
}

func TestLegacyPublisherOutputUnchanged(t *testing.T) {
	sink := &fakeSink{}
	allocator := testAllocator(t)
	publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice := sink.slices[SliceName(testDriver, testNode)]
	if slice == nil || len(slice.Spec.Devices) != 2 {
		t.Fatalf("slice = %+v", slice)
	}
	for i, device := range slice.Spec.Devices {
		wantName := "gpu-" + string(rune('0'+i))
		if device.Name != wantName {
			t.Fatalf("device %d name = %q, want %q", i, device.Name, wantName)
		}
		if len(device.Attributes) != 4 {
			t.Fatalf("legacy device attributes = %+v, want type plus node/device/card identity", device.Attributes)
		}
		requireAttribute(t, device, resourceapi.QualifiedName("gpu-reconcile.io/type"), "fake-gpu")
		requireAttribute(t, device, attributeDeviceID, wantName)
		requireAttribute(t, device, attributeNode, testNode)
		requireAttribute(t, device, attributeCardID, wantName)
		for _, key := range []resourceapi.QualifiedName{
			"gpu-reconcile.io/card_uuid",
			"gpu-reconcile.io/card_pci_address", "gpu-reconcile.io/form",
		} {
			if _, present := device.Attributes[key]; present {
				t.Fatalf("legacy device %q publishes identity attribute %q", device.Name, key)
			}
		}
		capacity := device.Capacity[resourceapi.QualifiedName("mem")].Value
		if got := capacity.String(); got != "8Gi" {
			t.Fatalf("legacy capacity = %s, want 8Gi", got)
		}
	}
	// Replacing the pool for a legacy device-set change still reconstructs the
	// synthetic card identity gpu-<index> on node-a.
	changed := NewPublisher(testDriver, testNode, 3, 8192, allocator, sink, slog.Default())
	if err := changed.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	pool, ok := allocator.Pool(testNode)
	if !ok || pool.Generation != 2 || len(pool.Devices) != 3 {
		t.Fatalf("pool after legacy change = %+v, %v", pool, ok)
	}
	for _, device := range pool.Devices {
		if device.Card.ID != device.ID || device.Card.Node != testNode || device.Card.MemoryMiB != 8192 || device.Card.SliceCount != 1 {
			t.Fatalf("legacy replacement card = %+v", device.Card)
		}
	}
}

func TestMappedPublisherPublishesDeterministicIdentityAttributes(t *testing.T) {
	devices := mappedCardDevices()
	reversed := []dra.Device{devices[1], devices[0]}
	allocator := mappedAllocatorAt(t, 1, devices)
	sink := &fakeSink{}
	publisher := NewPublisherWithDevices(testDriver, testNode, reversed, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice := sink.slices[SliceName(testDriver, testNode)]
	if slice == nil || slice.Spec.Pool.Generation != 1 || len(slice.Spec.Devices) != 2 {
		t.Fatalf("slice = %+v", slice)
	}
	if slice.Spec.Devices[0].Name != "gpu-0" || slice.Spec.Devices[1].Name != "gpu-1" {
		t.Fatalf("device order = %q, %q; want sorted", slice.Spec.Devices[0].Name, slice.Spec.Devices[1].Name)
	}
	first := slice.Spec.Devices[0]
	if len(first.Attributes) != 7 {
		t.Fatalf("mapped attributes = %+v, want type, node, device, and four card identity attributes", first.Attributes)
	}
	requireAttribute(t, first, attributeType, "fake-gpu")
	requireAttribute(t, first, attributeDeviceID, "gpu-0")
	requireAttribute(t, first, attributeNode, testNode)
	requireAttribute(t, first, attributeCardID, "node-a/card-0")
	requireAttribute(t, first, attributeCardUUID, "GPU-0000")
	requireAttribute(t, first, attributeCardPCIAddress, "0000:01:00.0")
	requireAttribute(t, first, attributeForm, "whole")
	firstCapacity := first.Capacity[resourceapi.QualifiedName("mem")].Value
	if got := firstCapacity.String(); got != "8Gi" {
		t.Fatalf("mapped capacity = %s, want 8Gi", got)
	}
	second := slice.Spec.Devices[1]
	requireAttribute(t, second, attributeCardID, "node-a/card-1")
	requireAttribute(t, second, attributeCardUUID, "GPU-1111")
	requireAttribute(t, second, attributeCardPCIAddress, "0000:02:00.0")
	requireAttribute(t, second, attributeForm, "timeslice")
	secondCapacity := second.Capacity[resourceapi.QualifiedName("mem")].Value
	if got := secondCapacity.String(); got != "16Gi" {
		t.Fatalf("second capacity = %s, want 16Gi", got)
	}
	before, ok := canonicalDeviceSet(slice.Spec.Devices)
	if !ok {
		t.Fatal("canonical device set failed")
	}

	// A new publisher with the same mapped devices in the original order is
	// deterministic and keeps the generation.
	republished := NewPublisherWithDevices(testDriver, testNode, devices, allocator, sink, slog.Default())
	if err := republished.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice = sink.slices[SliceName(testDriver, testNode)]
	after, ok := canonicalDeviceSet(slice.Spec.Devices)
	if !ok || !bytes.Equal(before, after) {
		t.Fatalf("mapped device set is not deterministic: before=%s after=%s", before, after)
	}
	if slice.Spec.Pool.Generation != 1 {
		t.Fatalf("generation after identical republish = %d, want 1", slice.Spec.Pool.Generation)
	}
}

func TestMappedPublisherChangesBumpGenerationAndPreserveCardIdentity(t *testing.T) {
	allocator := mappedAllocatorAt(t, 1, mappedCardDevices())
	sink := &fakeSink{}
	initial := NewPublisherWithDevices(testDriver, testNode, mappedCardDevices(), allocator, sink, slog.Default())
	if err := initial.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}

	// A form-only change is a device-set change and bumps the generation.
	formChanged := mappedCardDevices()
	formChanged[0].Card.Form = model.FormVGPU
	formPublisher := NewPublisherWithDevices(testDriver, testNode, formChanged, allocator, sink, slog.Default())
	if err := formPublisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice := sink.slices[SliceName(testDriver, testNode)]
	if slice.Spec.Pool.Generation != 2 {
		t.Fatalf("generation after form change = %d, want 2", slice.Spec.Pool.Generation)
	}
	requireAttribute(t, slice.Spec.Devices[0], attributeForm, "vgpu")
	pool, ok := allocator.Pool(testNode)
	if !ok || pool.Devices[0].Card.Form != model.FormVGPU {
		t.Fatalf("pool card form after change = %+v, %v", pool, ok)
	}
	if pool.Devices[0].Card.ID != "node-a/card-0" || pool.Devices[0].Card.UUID != "GPU-0000" || pool.Devices[0].Card.PCIAddress != "0000:01:00.0" {
		t.Fatalf("mapped card identity not preserved: %+v", pool.Devices[0].Card)
	}

	// A canonical identity change bumps again and preserves the new identity
	// in the allocator pool as well as the slice attributes.
	identityChanged := mappedCardDevices()
	identityChanged[0].Card.Form = model.FormVGPU
	identityChanged[1].Card.ID = "node-a/card-9"
	identityChanged[1].Card.UUID = "GPU-9999"
	identityChanged[1].Card.PCIAddress = "0000:09:00.0"
	identityPublisher := NewPublisherWithDevices(testDriver, testNode, identityChanged, allocator, sink, slog.Default())
	if err := identityPublisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice = sink.slices[SliceName(testDriver, testNode)]
	if slice.Spec.Pool.Generation != 3 {
		t.Fatalf("generation after identity change = %d, want 3", slice.Spec.Pool.Generation)
	}
	requireAttribute(t, slice.Spec.Devices[1], attributeCardID, "node-a/card-9")
	requireAttribute(t, slice.Spec.Devices[1], attributeCardUUID, "GPU-9999")
	requireAttribute(t, slice.Spec.Devices[1], attributeCardPCIAddress, "0000:09:00.0")
	pool, _ = allocator.Pool(testNode)
	card := pool.Devices[1].Card
	if card.ID != "node-a/card-9" || card.UUID != "GPU-9999" || card.PCIAddress != "0000:09:00.0" || card.Form != model.FormTimeSlice {
		t.Fatalf("replacement mapped card = %+v", card)
	}

	// A slice_count-only change is not visible in ResourceSlice, but the
	// mapped card comparison still bumps the generation and replaces the pool.
	sliceCountChanged := identityChanged
	sliceCountChanged[1].Card.SliceCount = 8
	sliceCountPublisher := NewPublisherWithDevices(testDriver, testNode, sliceCountChanged, allocator, sink, slog.Default())
	if err := sliceCountPublisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 4 {
		t.Fatalf("generation after slice count change = %d, want 4", got)
	}
	pool, _ = allocator.Pool(testNode)
	if pool.Devices[1].Card.SliceCount != 8 {
		t.Fatalf("pool slice count = %d, want 8", pool.Devices[1].Card.SliceCount)
	}
}

func TestMappedPublisherRefusesIdentityChangeWithPreparedClaims(t *testing.T) {
	allocator := mappedAllocatorAt(t, 1, mappedCardDevices())
	sink := &fakeSink{}
	initial := NewPublisherWithDevices(testDriver, testNode, mappedCardDevices(), allocator, sink, slog.Default())
	if err := initial.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	changed := mappedCardDevices()
	changed[0].Card.Form = model.FormVGPU
	changed[0].Card.UUID = "GPU-CHANGED"
	changedPublisher := NewPublisherWithDevices(testDriver, testNode, changed, allocator, sink, slog.Default())
	changedPublisher.SetPreparedState(store)
	if err := changedPublisher.Publish(context.Background()); err == nil || !strings.Contains(err.Error(), "prepared claim") {
		t.Fatalf("Publish with prepared claim error = %v, want refusal", err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 1 {
		t.Fatalf("generation after refused mapped change = %d, want 1", got)
	}
	requireAttribute(t, sink.slices[SliceName(testDriver, testNode)].Spec.Devices[0], attributeForm, "whole")
	pool, _ := allocator.Pool(testNode)
	if pool.Devices[0].Card.UUID != "GPU-0000" || pool.Devices[0].Card.Form != model.FormWhole {
		t.Fatalf("allocator card changed during refused publish: %+v", pool.Devices[0].Card)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 1 {
		t.Fatalf("prepared state after refused publish = %+v, err=%v", entries, err)
	}
	if err := store.RemoveClaim("uid-1"); err != nil {
		t.Fatal(err)
	}
	if err := changedPublisher.Publish(context.Background()); err != nil {
		t.Fatalf("Publish after unprepare: %v", err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after mapped change = %d, want 2", got)
	}
	requireAttribute(t, sink.slices[SliceName(testDriver, testNode)].Spec.Devices[0], attributeForm, "vgpu")
}

func TestMappedPublisherRefusesMissingSliceRebuildWithPreparedClaims(t *testing.T) {
	allocator := mappedAllocatorAt(t, 1, mappedCardDevices())
	sink := &fakeSink{}
	initial := NewPublisherWithDevices(testDriver, testNode, mappedCardDevices(), allocator, sink, slog.Default())
	if err := initial.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	sliceName := SliceName(testDriver, testNode)
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	// Simulate kubelet removing the slice while prepared claims are recorded.
	delete(sink.slices, sliceName)

	// A changed mapping under the same device name would normally be
	// republished by the legacy missing-slice rebuild path; mapped publishers
	// must fail closed because StateEntry carries no mapped card identity.
	changedDevices := mappedCardDevices()
	changedDevices[0].Card.ID = "node-a/card-9"
	changedDevices[0].Card.UUID = "GPU-9999"
	changedDevices[0].Card.PCIAddress = "0000:09:00.0"
	changedDevices[0].Card.Form = model.FormVGPU
	changedDevices[0].Card.MemoryMiB = 4096
	changedAllocator := mappedAllocatorAt(t, 1, changedDevices)
	changedPublisher := NewPublisherWithDevices(testDriver, testNode, changedDevices, changedAllocator, sink, slog.Default())
	changedPublisher.SetPreparedState(store)
	err := changedPublisher.Publish(context.Background())
	if err == nil || !strings.Contains(err.Error(), "missing ResourceSlice for mapped pool") {
		t.Fatalf("mapped missing-slice rebuild error = %v, want refusal", err)
	}
	if _, present := sink.slices[sliceName]; present {
		t.Fatalf("mapped missing-slice rebuild published a slice: %+v", sink.slices[sliceName])
	}
	if entries, loadErr := store.Load(); loadErr != nil || len(entries) != 1 {
		t.Fatalf("prepared state after refused mapped rebuild = %+v, err=%v", entries, loadErr)
	}
	if pool, ok := changedAllocator.Pool(testNode); !ok || pool.Generation != 1 {
		t.Fatalf("allocator pool after refused mapped rebuild = %+v, %v", pool, ok)
	}

	// After unprepare clears the prepared state, publishing the changed
	// mapping is allowed and creates the slice with the new identity.
	if err := store.RemoveClaim("uid-1"); err != nil {
		t.Fatal(err)
	}
	if err := changedPublisher.Publish(context.Background()); err != nil {
		t.Fatalf("Publish after clearing mapped prepared state: %v", err)
	}
	rebuilt := sink.slices[sliceName]
	if rebuilt == nil || rebuilt.Spec.Pool.Generation != 1 || len(rebuilt.Spec.Devices) != 2 {
		t.Fatalf("rebuilt slice after clearing prepared state = %+v", rebuilt)
	}
	requireAttribute(t, rebuilt.Spec.Devices[0], attributeCardID, "node-a/card-9")
	requireAttribute(t, rebuilt.Spec.Devices[0], attributeCardUUID, "GPU-9999")
	requireAttribute(t, rebuilt.Spec.Devices[0], attributeForm, "vgpu")
}

func TestMappedServerPrepareAndRecoverFlow(t *testing.T) {
	devices := mappedCardDevices()
	allocator := mappedAllocatorAt(t, 1, devices)
	sink := &fakeSink{}
	publisher := NewPublisherWithDevices(testDriver, testNode, devices, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	claim := allocatedClaim("uid-mapped-1", driverResult("gpu-1"))
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	request := &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-mapped-1"}},
	}
	response, err := server.NodePrepareResources(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	prepared := response.Claims["uid-mapped-1"]
	if prepared == nil || prepared.Error != "" || len(prepared.Devices) != 1 {
		t.Fatalf("mapped prepare response = %+v", prepared)
	}
	if prepared.Devices[0].DeviceName != "gpu-1" || prepared.Devices[0].CdiDeviceIds[0] != testDriver+"/gpu=gpu-1" {
		t.Fatalf("mapped prepared device = %+v", prepared.Devices[0])
	}
	spec, err := os.ReadFile(writer.specPath("uid-mapped-1"))
	if err != nil || !strings.Contains(string(spec), "name: gpu-1") {
		t.Fatalf("mapped CDI spec = %q, err=%v", spec, err)
	}
	entries, err := store.Load()
	if err != nil || len(entries) != 1 || entries[0].Device != "gpu-1" || entries[0].Generation != 1 {
		t.Fatalf("mapped state entries = %+v, err=%v", entries, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("mapped allocator validate: %v", violations)
	}

	// A restart with the same mapping must recover the mapped device through
	// the pinned path without losing the claim or CDI spec.
	restartedAllocator := mappedAllocatorAt(t, 1, mappedCardDevices())
	restartedServer, err := NewServer(testDriver, testNode, restartedAllocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := restartedServer.Recover(); err != nil {
		t.Fatalf("mapped recovery: %v", err)
	}
	recovered, ok := restartedAllocator.Get("uid-mapped-1/gpu-1")
	if !ok || recovered.State != dra.ClaimAllocated || recovered.DeviceID != "gpu-1" ||
		recovered.Slices != 4 || recovered.MemoryMiB != 16384 {
		t.Fatalf("recovered mapped claim = %+v, %v", recovered, ok)
	}
	if violations := restartedAllocator.Validate(); len(violations) != 0 {
		t.Fatalf("restarted mapped allocator validate: %v", violations)
	}
	spec, err = os.ReadFile(writer.specPath("uid-mapped-1"))
	if err != nil || !strings.Contains(string(spec), "name: gpu-1") {
		t.Fatalf("recovered mapped CDI spec = %q, err=%v", spec, err)
	}
	if entries, err = store.Load(); err != nil || len(entries) != 1 {
		t.Fatalf("state after mapped recovery = %+v, err=%v", entries, err)
	}
	unresponse, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-mapped-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := unresponse.Claims["uid-mapped-1"]; got == nil || got.Error != "" {
		t.Fatalf("mapped unprepare response = %+v", got)
	}
	if entries, err = store.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state after mapped unprepare = %+v, err=%v", entries, err)
	}
}
