package model

import (
	"strings"
	"testing"
)

func TestValidateCardIdentity(t *testing.T) {
	valid := []Card{
		{ID: "card-0"},
		{ID: "card-0", UUID: "GPU-1234abcd-5678", PCIAddress: "0000:01:00.0"},
		{ID: "card-1", UUID: "MIG-abc_def", PCIAddress: "00000000:02:00.0"},
	}
	for _, card := range valid {
		if err := ValidateCardIdentity(card); err != nil {
			t.Fatalf("ValidateCardIdentity(%+v): %v", card, err)
		}
	}
	invalid := []Card{
		{ID: "card-0", UUID: " GPU-1"},
		{ID: "card-0", UUID: "GPU 1"},
		{ID: "card-0", UUID: "GPU-1\n"},
		{ID: "card-0", UUID: strings.Repeat("a", MaxCardIdentityBytes+1)},
		{ID: "card-0", PCIAddress: "0000:01:00.0 "},
		{ID: "card-0", PCIAddress: "0000\t:01:00.0"},
		{ID: "card-0", PCIAddress: strings.Repeat("a", MaxCardIdentityBytes+1)},
	}
	for _, card := range invalid {
		if err := ValidateCardIdentity(card); err == nil {
			t.Fatalf("ValidateCardIdentity accepted invalid card %+v", card)
		}
	}
}

func TestValidateCardIdentitiesRejectsDuplicatesAndConflicts(t *testing.T) {
	if err := ValidateCardIdentities([]Card{
		{ID: "node-a/card-0", Node: "node-a"},
		{ID: "node-b/card-0", Node: "node-b"},
	}); err != nil {
		t.Fatalf("legacy cards rejected: %v", err)
	}
	if err := ValidateCardIdentities([]Card{
		{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", PCIAddress: "0000:01:00.0"},
		{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-2", PCIAddress: "0000:02:00.0"},
	}); err != nil {
		t.Fatalf("distinct identities rejected: %v", err)
	}
	// PCI addresses are node-local; the same bus address on two hosts is valid.
	if err := ValidateCardIdentities([]Card{
		{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", PCIAddress: "0000:01:00.0"},
		{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-2", PCIAddress: "0000:01:00.0"},
	}); err != nil {
		t.Fatalf("node-local PCI reuse rejected: %v", err)
	}
	cases := []struct {
		name  string
		cards []Card
		want  string
	}{
		{
			name: "duplicate uuid across nodes",
			cards: []Card{
				{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1"},
				{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-1"},
			},
			want: "duplicate card uuid",
		},
		{
			name: "duplicate pci same node",
			cards: []Card{
				{ID: "node-a/card-0", Node: "node-a", PCIAddress: "0000:01:00.0"},
				{ID: "node-a/card-1", Node: "node-a", PCIAddress: "0000:01:00.0"},
			},
			want: "duplicate card pci address",
		},
		{
			name: "same id conflicting uuid",
			cards: []Card{
				{ID: "card-0", Node: "node-a", UUID: "GPU-1"},
				{ID: "card-0", Node: "node-a", UUID: "GPU-2"},
			},
			want: "conflicting identity",
		},
		{
			name: "same id conflicting pci",
			cards: []Card{
				{ID: "card-0", Node: "node-a", PCIAddress: "0000:01:00.0"},
				{ID: "card-0", Node: "node-a", PCIAddress: "0000:02:00.0"},
			},
			want: "conflicting identity",
		},
		{
			name: "duplicate id same identity",
			cards: []Card{
				{ID: "card-0", Node: "node-a", UUID: "GPU-1"},
				{ID: "card-0", Node: "node-a", UUID: "GPU-1"},
			},
			want: "duplicate card id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateCardIdentities(tc.cards); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateCardIdentities error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
