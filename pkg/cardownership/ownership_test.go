package cardownership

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
	if _, err := LoadPolicy(path); err != nil {
		t.Fatalf("LoadPolicy: %v", err)
	}
	if _, err := LoadPolicy(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing ownership policy unexpectedly loaded")
	}
}

func TestOwnershipManifestRejectsMalformedAndInvalidEntries(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"unknown field", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"}],"extra":true}`, "unknown field"},
		{"unknown nested form field", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra","form":"whole"}]}`, "unknown field"},
		{"unknown nested capacity field", `{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra","memory_mib":8192}]}`, "unknown field"},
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
			if _, err := ParsePolicy([]byte(testCase.data)); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("ParsePolicy error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestPolicyCheckMatchesManifestCheckCardOwnership(t *testing.T) {
	manifest, err := ParseOwnershipManifest([]byte(disjointOwnershipDocument))
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewPolicy(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.Validate(); err != nil {
		t.Fatalf("policy.Validate: %v", err)
	}
	validDRACard := model.Card{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0"}
	validLeaseCard := model.Card{ID: "node-a/card-1", Node: "node-a", UUID: "GPU-2222", PCIAddress: "0000:02:00.0"}
	cases := []struct {
		name  string
		cards []model.Card
		owner CardOwner
		want  string
	}{
		{name: "allowed dra", cards: []model.Card{validDRACard}, owner: CardOwnerDRA},
		{name: "allowed lease", cards: []model.Card{validLeaseCard}, owner: CardOwnerLease},
		{name: "missing entry", cards: []model.Card{{ID: "node-a/card-9", Node: "node-a"}}, owner: CardOwnerDRA, want: "missing"},
		{name: "lease owner rejected for dra", cards: []model.Card{validLeaseCard}, owner: CardOwnerDRA, want: "owned by"},
		{name: "node mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-b", UUID: "GPU-1111", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "uuid mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-9999", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "missing published uuid", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", PCIAddress: "0000:01:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "pci mismatch", cards: []model.Card{{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:09:00.0"}}, owner: CardOwnerDRA, want: "conflicts"},
		{name: "invalid requested owner", cards: []model.Card{validDRACard}, owner: CardOwner("other"), want: "owner"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			manifestErr := CheckCardOwnership(manifest, testCase.cards, testCase.owner)
			var policyErr error
			if len(testCase.cards) == 1 {
				policyErr = policy.Check(testCase.cards[0], testCase.owner)
			}
			if testCase.want == "" {
				if manifestErr != nil || policyErr != nil {
					t.Fatalf("manifestErr=%v policyErr=%v, want both nil", manifestErr, policyErr)
				}
				return
			}
			if manifestErr == nil || !strings.Contains(manifestErr.Error(), testCase.want) {
				t.Fatalf("CheckCardOwnership error = %v, want substring %q", manifestErr, testCase.want)
			}
			if policyErr == nil || !strings.Contains(policyErr.Error(), testCase.want) {
				t.Fatalf("Policy.Check error = %v, want substring %q", policyErr, testCase.want)
			}
		})
	}
	if err := CheckCardOwnership(nil, []model.Card{validDRACard}, CardOwnerDRA); err == nil {
		t.Fatal("nil manifest accepted")
	}
}

func TestPolicyClassifyFilterAndOwnerMappings(t *testing.T) {
	policy, err := ParsePolicy([]byte(disjointOwnershipDocument))
	if err != nil {
		t.Fatal(err)
	}
	draCard := model.Card{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0"}
	leaseCard := model.Card{ID: "node-a/card-1", Node: "node-a", UUID: "GPU-2222", PCIAddress: "0000:02:00.0"}
	unlisted := model.Card{ID: "node-a/card-9", Node: "node-a"}
	conflict := model.Card{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-9999", PCIAddress: "0000:01:00.0"}
	cards := []model.Card{draCard, leaseCard, unlisted}
	if owner, err := policy.Classify(draCard); err != nil || owner != CardOwnerDRA {
		t.Fatalf("Classify dra = (%q, %v)", owner, err)
	}
	if owner, err := policy.Classify(leaseCard); err != nil || owner != CardOwnerLease {
		t.Fatalf("Classify lease = (%q, %v)", owner, err)
	}
	if _, err := policy.Classify(unlisted); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("Classify unlisted err = %v", err)
	}
	if _, err := policy.Classify(conflict); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("Classify conflict err = %v", err)
	}
	if !policy.OwnedBy(leaseCard, CardOwnerLease) || policy.OwnedBy(leaseCard, CardOwnerDRA) {
		t.Fatal("OwnedBy classification mismatch")
	}

	allowed := policy.Filter(cards, CardOwnerLease)
	if len(allowed) != 1 || allowed[0].ID != leaseCard.ID {
		t.Fatalf("Filter lease = %+v, want only %q", allowed, leaseCard.ID)
	}
	if got := policy.Filter([]model.Card{conflict}, CardOwnerLease); len(got) != 0 {
		t.Fatalf("Filter kept conflicting card: %+v", got)
	}
	allowedDRA := policy.Filter(cards, CardOwnerDRA)
	if len(allowedDRA) != 1 || allowedDRA[0].ID != draCard.ID {
		t.Fatalf("Filter dra = %+v, want only %q", allowedDRA, draCard.ID)
	}
	// Invalid/duplicate input identities fail closed; an unknown owner yields nil.
	if got := policy.Filter([]model.Card{leaseCard, leaseCard}, CardOwnerLease); got != nil {
		t.Fatalf("Filter accepted duplicate input: %+v", got)
	}
	if got := policy.Filter(cards, CardOwner("other")); got != nil {
		t.Fatalf("Filter accepted invalid owner: %+v", got)
	}
	var nilPolicy *Policy
	if err := nilPolicy.Check(leaseCard, CardOwnerLease); err == nil {
		t.Fatal("nil policy accepted a card")
	}
	if got := nilPolicy.Filter(cards, CardOwnerLease); got != nil {
		t.Fatalf("nil policy filtered cards: %+v", got)
	}
	if err := nilPolicy.Validate(); err == nil {
		t.Fatal("nil policy passed validation")
	}
}

func TestPolicyManifestCopyIsImmutable(t *testing.T) {
	manifest, err := ParseOwnershipManifest([]byte(disjointOwnershipDocument))
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewPolicy(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Cards[0].Owner = CardOwnerLease
	if err := policy.Check(model.Card{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0",
	}, CardOwnerDRA); err != nil {
		t.Fatalf("caller mutation changed compiled policy: %v", err)
	}
	copied := policy.Manifest()
	copied.Cards[0].Owner = CardOwnerLease
	if err := policy.Check(model.Card{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1111", PCIAddress: "0000:01:00.0",
	}, CardOwnerDRA); err != nil {
		t.Fatalf("manifest copy mutation changed compiled policy: %v", err)
	}
}
