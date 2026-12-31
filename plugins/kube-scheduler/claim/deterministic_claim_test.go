package claim

import (
	"testing"

	"k8s.io/apimachinery/pkg/util/validation"
)

func TestDeterministicClaimNameIsStableDNSLabel(t *testing.T) {
	name := DeterministicClaimName("default", "gpu-pod")
	if name == "" {
		t.Fatal("DeterministicClaimName returned an empty name")
	}
	if problems := validation.IsDNS1123Label(name); len(problems) > 0 {
		t.Fatalf("DeterministicClaimName(%q) = %q is not a DNS-1123 label: %v", "default/gpu-pod", name, problems)
	}
	if len(name) > 63 {
		t.Fatalf("claim name %q exceeds 63 characters", name)
	}
	if again := DeterministicClaimName("default", "gpu-pod"); again != name {
		t.Fatalf("claim name is not deterministic: %q != %q", name, again)
	}
	if otherNamespace := DeterministicClaimName("other", "gpu-pod"); otherNamespace == name {
		t.Fatalf("claim name %q collides across namespaces", name)
	}
	if otherName := DeterministicClaimName("default", "other-pod"); otherName == name {
		t.Fatalf("claim name %q collides across pod names", name)
	}
	if DeterministicClaimName("", "gpu-pod") != "" || DeterministicClaimName("default", "") != "" {
		t.Fatal("empty namespace or pod name must not derive a claim name")
	}
}

func TestResourceClaimMatchesExactTemplate(t *testing.T) {
	target := Target{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		Namespace: "default", ClaimName: "claim-multi",
		Node: "node-a", PoolID: "node-a", CardID: "card-a", DeviceID: "gpu-0",
		AllocationID: "allocation-1", LeaseID: "lease-1", RequestedSlices: 1, RequestedMemoryMiB: 1024,
	}
	want, err := BuildResourceClaim(target)
	if err != nil {
		t.Fatal(err)
	}
	if !ResourceClaimMatches(want.DeepCopy(), want) {
		t.Fatal("identical claim did not match")
	}
	changed := want.DeepCopy()
	changed.Annotations[AnnotationAllocationID] = "allocation-2"
	if ResourceClaimMatches(changed, want) {
		t.Fatal("claim with another allocation unexpectedly matched")
	}
	changed = want.DeepCopy()
	changed.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression += ` && device.attributes["gpu-reconcile.io"]["card_id"] == "other"`
	if ResourceClaimMatches(changed, want) {
		t.Fatal("claim with another selector unexpectedly matched")
	}
}
