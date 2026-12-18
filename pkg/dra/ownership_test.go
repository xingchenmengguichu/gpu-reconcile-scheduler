package dra

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const disjointOwnershipDocument = `{
  "cards": [
    {
      "node": "node-a",
      "card_id": "node-a/card-0",
      "uuid": "GPU-1111",
      "pci_address": "0000:01:00.0",
      "owner": "dra"
    },
    {
      "node": "node-a",
      "card_id": "node-a/card-1",
      "uuid": "GPU-2222",
      "pci_address": "0000:02:00.0",
      "owner": "lease"
    },
    {
      "node": "node-b",
      "card_id": "node-b/card-0",
      "pci_address": "0000:01:00.0",
      "owner": "lease"
    }
  ]
}`

func TestParseOwnershipManifestAcceptsDisjointOwners(t *testing.T) {
	manifest, err := ParseOwnershipManifest([]byte(disjointOwnershipDocument))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Cards) != 3 {
		t.Fatalf("cards = %d, want 3", len(manifest.Cards))
	}
	draCards := []model.Card{{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0",
	}}
	if err := CheckCardOwnership(manifest, draCards, CardOwnerDRA); err != nil {
		t.Fatalf("CheckCardOwnership dra cards: %v", err)
	}
	leaseCards := []model.Card{{
		ID: "node-a/card-1", Node: "node-a", UUID: "GPU-2222", PCIAddress: "0000:02:00.0",
	}}
	if err := CheckCardOwnership(manifest, leaseCards, CardOwnerLease); err != nil {
		t.Fatalf("CheckCardOwnership lease cards: %v", err)
	}
	// A legacy card with no optional identity fields matches an entry without
	// them when node and canonical card ID agree.
	legacyManifest, err := ParseOwnershipManifest([]byte(`{"cards":[{"node":"node-a","card_id":"gpu-0","owner":"dra"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCardOwnership(legacyManifest, []model.Card{{ID: "gpu-0", Node: "node-a"}}, CardOwnerDRA); err != nil {
		t.Fatalf("CheckCardOwnership legacy card: %v", err)
	}
}

func TestLoadOwnershipManifestReadsStrictFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ownership.json")
	if err := os.WriteFile(path, []byte(disjointOwnershipDocument), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnershipManifest(path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnershipManifest(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing ownership file unexpectedly loaded")
	}
}

func TestOwnershipManifestRejectsMalformedAndInvalidEntries(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"unknown field", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"}],"extra":true}`, "unknown field"},
		{"unknown nested field", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra","form":"whole"}]}`, "unknown field"},
		{"trailing data", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"}]}{}`, "one JSON object"},
		{"array document", `[]`, "one JSON object"},
		{"empty cards", `{"cards":[]}`, "no cards"},
		{"missing cards", `{}`, "no cards"},
		{"missing node", `{"cards":[{"card_id":"card-0","owner":"dra"}]}`, "ownership node is empty"},
		{"missing card id", `{"cards":[{"node":"node-a","owner":"dra"}]}`, "ownership card_id is empty"},
		{"node with slash", `{"cards":[{"node":"node/a","card_id":"card-0","owner":"dra"}]}`, "must not contain"},
		{"card id with whitespace", `{"cards":[{"node":"node-a","card_id":"card 0","owner":"dra"}]}`, "printable non-space"},
		{"missing owner", `{"cards":[{"node":"node-a","card_id":"card-0"}]}`, "owner"},
		{"invalid owner", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"both"}]}`, "owner"},
		{"invalid uuid", `{"cards":[{"node":"node-a","card_id":"card-0","uuid":" GPU-1","owner":"dra"}]}`, "card uuid"},
		{"overlapping card id across owners", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"},{"node":"node-a","card_id":"card-0","owner":"lease"}]}`, "overlap"},
		{"overlapping uuid across owners", `{"cards":[{"node":"node-a","card_id":"card-0","uuid":"GPU-1","owner":"dra"},{"node":"node-a","card_id":"card-1","uuid":"GPU-1","owner":"lease"}]}`, "overlap"},
		{"overlapping node-local pci across owners", `{"cards":[{"node":"node-a","card_id":"card-0","pci_address":"0000:01:00.0","owner":"dra"},{"node":"node-a","card_id":"card-1","pci_address":"0000:01:00.0","owner":"lease"}]}`, "overlap"},
		{"duplicate card id same owner", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"},{"node":"node-a","card_id":"card-0","owner":"dra"}]}`, "duplicate card id"},
		{"conflicting card identity same owner", `{"cards":[{"node":"node-a","card_id":"card-0","uuid":"GPU-1","owner":"dra"},{"node":"node-a","card_id":"card-0","uuid":"GPU-2","owner":"dra"}]}`, "conflicting identity"},
		{"duplicate uuid same owner", `{"cards":[{"node":"node-a","card_id":"card-0","uuid":"GPU-1","owner":"dra"},{"node":"node-a","card_id":"card-1","uuid":"GPU-1","owner":"dra"}]}`, "duplicate card uuid"},
		{"duplicate node-local pci same owner", `{"cards":[{"node":"node-a","card_id":"card-0","pci_address":"0000:01:00.0","owner":"dra"},{"node":"node-a","card_id":"card-1","pci_address":"0000:01:00.0","owner":"dra"}]}`, "duplicate card pci address"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := ParseOwnershipManifest([]byte(testCase.data)); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("ParseOwnershipManifest error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestCheckCardOwnershipFailsClosed(t *testing.T) {
	manifest, err := ParseOwnershipManifest([]byte(disjointOwnershipDocument))
	if err != nil {
		t.Fatal(err)
	}
	valid := model.Card{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0"}
	cases := []struct {
		name  string
		cards []model.Card
		owner CardOwner
		want  string
	}{
		{name: "missing entry", cards: []model.Card{{ID: "node-a/card-9", Node: "node-a"}}, owner: CardOwnerDRA, want: "missing"},
		{name: "lease owner rejected for dra", cards: []model.Card{{ID: "node-a/card-1", Node: "node-a", UUID: "GPU-2222", PCIAddress: "0000:02:00.0"}}, owner: CardOwnerDRA, want: "owned by"},
		{name: "node mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-b", UUID: "GPU-1111", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "uuid mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-9999", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "missing published uuid", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "pci mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:09:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "invalid requested owner", cards: []model.Card{valid}, owner: CardOwner("other"), want: "owner"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := CheckCardOwnership(manifest, testCase.cards, testCase.owner)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("CheckCardOwnership error = %v, want substring %q", err, testCase.want)
			}
		})
	}
	if err := CheckCardOwnership(manifest, []model.Card{valid}, CardOwnerDRA); err != nil {
		t.Fatalf("valid ownership check: %v", err)
	}
	if err := CheckCardOwnership(nil, []model.Card{valid}, CardOwnerDRA); err == nil {
		t.Fatal("nil manifest accepted")
	}
}
