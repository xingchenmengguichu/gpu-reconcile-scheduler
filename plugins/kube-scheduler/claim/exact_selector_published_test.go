package claim

import (
	"context"
	"testing"

	resourceapi "k8s.io/api/resource/v1"
	dracel "k8s.io/dynamic-resource-allocation/cel"
)

// publishedDevice mirrors the attributes published by
// plugins/dra-driver/internal/driver/sliceDevice for a synthetic or mapped
// device. The claim package must match ResourceSlice attributes by name and
// value; a mismatch here would make an exact selector match nothing or more
// than one device.
func publishedDevice(deviceName, node, cardID, cardUUID, pciAddress string) dracel.Device {
	attributes := map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
		"gpu-reconcile.io/type":             stringAttribute("fake-gpu"),
		"gpu-reconcile.io/device_id":        stringAttribute(deviceName),
		"gpu-reconcile.io/node":             stringAttribute(node),
		"gpu-reconcile.io/card_id":          stringAttribute(cardID),
		"gpu-reconcile.io/card_uuid":        stringAttribute(cardUUID),
		"gpu-reconcile.io/card_pci_address": stringAttribute(pciAddress),
		"gpu-reconcile.io/form":             stringAttribute("whole"),
	}
	return dracel.Device{Driver: "dra.gpu-reconcile.io", Attributes: attributes}
}

func TestExactSelectorSelectsOnlyTargetAmongPublishedDevices(t *testing.T) {
	target := Target{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		Namespace: "default", ClaimName: "claim-gpu-0",
		Node: "node-a", PoolID: "node-a", CardID: "node-a/card-0",
		DeviceID: "gpu-0",
	}
	selector, err := ExactSelector(target)
	if err != nil {
		t.Fatal(err)
	}
	compiled := dracel.GetCompiler(dracel.Features{}).CompileCELExpression(selector, dracel.Options{})
	if compiled.Error != nil {
		t.Fatalf("selector compile error: %v\nselector: %s", compiled.Error, selector)
	}
	devices := []dracel.Device{
		publishedDevice("gpu-0", "node-a", "node-a/card-0", "GPU-0000", "0000:01:00.0"),
		publishedDevice("gpu-1", "node-a", "node-a/card-1", "GPU-0001", "0000:02:00.0"),
		publishedDevice("gpu-0", "node-b", "node-b/card-0", "GPU-0002", "0000:03:00.0"),
	}
	matches := make([]bool, len(devices))
	for index, device := range devices {
		ok, _, err := compiled.DeviceMatches(context.Background(), device)
		if err != nil {
			t.Fatalf("device %d match error: %v", index, err)
		}
		matches[index] = ok
	}
	if !matches[0] || matches[1] || matches[2] {
		t.Fatalf("selector %q matched %v across devices [target, other card, other node], want [true false false]", selector, matches)
	}

	// A selector naming a card that does not own the device and a selector
	// naming a different device on the target card must both match nothing.
	wrongCard := target
	wrongCard.CardID = "node-a/card-1"
	wrongDevice := target
	wrongDevice.DeviceID = "gpu-1"
	for name, candidate := range map[string]Target{"wrong card": wrongCard, "wrong device": wrongDevice} {
		claim, err := BuildResourceClaim(candidate)
		if err != nil {
			t.Fatalf("%s claim: %v", name, err)
		}
		expression := claim.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression
		compiled := dracel.GetCompiler(dracel.Features{}).CompileCELExpression(expression, dracel.Options{})
		if compiled.Error != nil {
			t.Fatalf("%s compile error: %v", name, compiled.Error)
		}
		for index, device := range devices {
			ok, _, err := compiled.DeviceMatches(context.Background(), device)
			if err != nil {
				t.Fatalf("%s device %d match error: %v", name, index, err)
			}
			if ok {
				t.Fatalf("%s selector %q unexpectedly matched device %d", name, expression, index)
			}
		}
	}
}
