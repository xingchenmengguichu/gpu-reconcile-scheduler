package topology

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func testSpec() Spec {
	return Spec{
		Endpoints: []Endpoint{
			{ID: "card-0", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
			{ID: "card-1", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
			{ID: "card-2", Node: "node-1", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
			{ID: "card-3", Node: "node-2", Switch: "switch-1", Rack: "rack-0", Domain: "domain-0"},
			{ID: "card-4", Node: "node-3", Switch: "switch-2", Rack: "rack-1", Domain: "domain-0"},
			{ID: "card-5", Node: "node-4", Switch: "switch-3", Rack: "rack-2", Domain: "domain-1"},
		},
		Links: []Link{
			{A: "card-0", B: "card-1", Class: LinkNVLink},
			{A: "card-0", B: "card-2", Class: LinkPCIe},
		},
	}
}

func mustTopology(t *testing.T, spec Spec) *Topology {
	t.Helper()
	topo, err := New(spec)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return topo
}

func TestNewValid(t *testing.T) {
	topo := mustTopology(t, testSpec())
	if !topo.Valid() || topo.Len() != 6 {
		t.Fatalf("valid=%v len=%d, want true 6", topo.Valid(), topo.Len())
	}
	if !topo.Has("card-0") || topo.Has("missing") {
		t.Fatalf("Has returned unexpected values")
	}
	endpoint, ok := topo.Endpoint("card-3")
	if !ok || endpoint.Node != "node-2" {
		t.Fatalf("Endpoint = %+v, %v", endpoint, ok)
	}
	endpoint.Node = "mutated"
	again, _ := topo.Endpoint("card-3")
	if again.Node != "node-2" {
		t.Fatalf("Endpoint returned an alias: %+v", again)
	}
}

func TestNewRejectsInvalidSpecs(t *testing.T) {
	valid := Endpoint{ID: "card-0", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"}
	long := strings.Repeat("a", MaxLabelBytes+1)
	cases := []struct {
		name string
		spec Spec
		want error
	}{
		{"empty endpoints", Spec{}, ErrInvalidSpec},
		{"missing id", Spec{Endpoints: []Endpoint{{Node: "n", Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"missing node", Spec{Endpoints: []Endpoint{{ID: "c", Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"missing switch", Spec{Endpoints: []Endpoint{{ID: "c", Node: "n", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"missing rack", Spec{Endpoints: []Endpoint{{ID: "c", Node: "n", Switch: "s", Domain: "d"}}}, ErrInvalidEndpoint},
		{"missing domain", Spec{Endpoints: []Endpoint{{ID: "c", Node: "n", Switch: "s", Rack: "r"}}}, ErrInvalidEndpoint},
		{"long id", Spec{Endpoints: []Endpoint{{ID: long, Node: "n", Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"long node", Spec{Endpoints: []Endpoint{{ID: "c", Node: long, Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"control character", Spec{Endpoints: []Endpoint{{ID: "c", Node: "n\n", Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"invalid utf8", Spec{Endpoints: []Endpoint{{ID: "c", Node: string([]byte{0xff}), Switch: "s", Rack: "r", Domain: "d"}}}, ErrInvalidEndpoint},
		{"duplicate endpoint", Spec{Endpoints: []Endpoint{valid, valid}}, ErrDuplicateEndpoint},
		{
			"node with conflicting switch",
			Spec{Endpoints: []Endpoint{
				{ID: "a", Node: "n", Switch: "s1", Rack: "r", Domain: "d"},
				{ID: "b", Node: "n", Switch: "s2", Rack: "r", Domain: "d"},
			}},
			ErrInconsistentHierarchy,
		},
		{
			"switch with conflicting rack",
			Spec{Endpoints: []Endpoint{
				{ID: "a", Node: "n1", Switch: "s", Rack: "r1", Domain: "d"},
				{ID: "b", Node: "n2", Switch: "s", Rack: "r2", Domain: "d"},
			}},
			ErrInconsistentHierarchy,
		},
		{
			"rack with conflicting domain",
			Spec{Endpoints: []Endpoint{
				{ID: "a", Node: "n1", Switch: "s1", Rack: "r", Domain: "d1"},
				{ID: "b", Node: "n2", Switch: "s2", Rack: "r", Domain: "d2"},
			}},
			ErrInconsistentHierarchy,
		},
		{
			"link with invalid endpoint id",
			Spec{
				Endpoints: []Endpoint{valid},
				Links:     []Link{{A: "", B: "card-0", Class: LinkNVLink}},
			},
			ErrInvalidLink,
		},
		{
			"unknown link endpoint",
			Spec{
				Endpoints: []Endpoint{valid},
				Links:     []Link{{A: "card-0", B: "missing", Class: LinkNVLink}},
			},
			ErrInvalidLink,
		},
		{
			"self link",
			Spec{
				Endpoints: []Endpoint{valid},
				Links:     []Link{{A: "card-0", B: "card-0", Class: LinkNVLink}},
			},
			ErrInvalidLink,
		},
		{
			"link with none class",
			Spec{
				Endpoints: []Endpoint{valid, {ID: "card-1", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"}},
				Links:     []Link{{A: "card-0", B: "card-1", Class: LinkNone}},
			},
			ErrInvalidLink,
		},
		{
			"link with unknown class",
			Spec{
				Endpoints: []Endpoint{valid, {ID: "card-1", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"}},
				Links:     []Link{{A: "card-0", B: "card-1", Class: LinkClass(99)}},
			},
			ErrInvalidLink,
		},
		{
			"duplicate link",
			Spec{
				Endpoints: []Endpoint{valid, {ID: "card-1", Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"}},
				Links: []Link{
					{A: "card-0", B: "card-1", Class: LinkNVLink},
					{A: "card-1", B: "card-0", Class: LinkPCIe},
				},
			},
			ErrDuplicateLink,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			topo, err := New(tc.spec)
			if err == nil || topo != nil {
				t.Fatalf("New = (%v, %v), want (nil, error)", topo, err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want errors.Is %v", err, tc.want)
			}
		})
	}
}

func TestLinkClassLabelsAndValidity(t *testing.T) {
	cases := []struct {
		class LinkClass
		label string
		valid bool
	}{
		{LinkNone, "none", false},
		{LinkPCIe, "pcie", true},
		{LinkNVLink, "nvlink", true},
		{LinkClass(99), "unknown", false},
	}
	for _, tc := range cases {
		if got := tc.class.String(); got != tc.label {
			t.Fatalf("LinkClass(%d).String() = %q, want %q", tc.class, got, tc.label)
		}
		if got := tc.class.Valid(); got != tc.valid {
			t.Fatalf("LinkClass(%d).Valid() = %v, want %v", tc.class, got, tc.valid)
		}
	}
}

func TestNewEnforcesLimits(t *testing.T) {
	if _, err := New(Spec{Endpoints: make([]Endpoint, MaxEndpoints+1)}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("endpoint limit error = %v, want ErrLimitExceeded", err)
	}
	if _, err := New(Spec{
		Endpoints: []Endpoint{{ID: "card-0", Node: "n", Switch: "s", Rack: "r", Domain: "d"}},
		Links:     make([]Link, MaxLinks+1),
	}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("link limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestZeroTopologyFailsClosed(t *testing.T) {
	var zero Topology
	var nilTopo *Topology
	for name, topo := range map[string]*Topology{"zero": &zero, "nil": nilTopo} {
		t.Run(name, func(t *testing.T) {
			if topo.Valid() || topo.Len() != 0 {
				t.Fatalf("Valid=%v Len=%d, want false 0", topo.Valid(), topo.Len())
			}
			if _, ok := topo.Endpoint("card-0"); ok {
				t.Fatal("Endpoint should fail closed")
			}
			if topo.Has("card-0") {
				t.Fatal("Has should fail closed")
			}
			if _, ok := topo.Relation("card-0", "card-1"); ok {
				t.Fatal("Relation should fail closed")
			}
			if _, ok := topo.Distance("card-0", "card-1"); ok {
				t.Fatal("Distance should fail closed")
			}
			if _, ok := topo.LinkBetween("card-0", "card-1"); ok {
				t.Fatal("LinkBetween should fail closed")
			}
			if _, err := topo.Filter([]string{"card-0"}, Constraint{}); !errors.Is(err, ErrNoTopology) {
				t.Fatalf("Filter error = %v, want ErrNoTopology", err)
			}
			if _, err := topo.Rank(Request{
				Candidates: []string{"card-0"},
				Weights:    Weights{Locality: 1},
			}); !errors.Is(err, ErrNoTopology) {
				t.Fatalf("Rank error = %v, want ErrNoTopology", err)
			}
		})
	}
}

func TestRelationDistanceAndLinks(t *testing.T) {
	topo := mustTopology(t, testSpec())
	cases := []struct {
		a, b     string
		distance int
		link     LinkClass
	}{
		{"card-0", "card-0", DistanceSameNode, LinkNone},
		{"card-0", "card-1", DistanceSameNode, LinkNVLink},
		{"card-1", "card-0", DistanceSameNode, LinkNVLink},
		{"card-1", "card-2", DistanceSameSwitch, LinkNone},
		{"card-0", "card-2", DistanceSameSwitch, LinkPCIe},
		{"card-2", "card-3", DistanceSameRack, LinkNone},
		{"card-3", "card-4", DistanceSameDomain, LinkNone},
		{"card-4", "card-5", DistanceDifferentDomain, LinkNone},
	}
	for _, tc := range cases {
		relation, ok := topo.Relation(tc.a, tc.b)
		if !ok {
			t.Fatalf("Relation(%s, %s) failed", tc.a, tc.b)
		}
		if relation.Distance != tc.distance || relation.Link != tc.link {
			t.Fatalf("Relation(%s, %s) = %+v, want distance=%d link=%s", tc.a, tc.b, relation, tc.distance, tc.link)
		}
		distance, ok := topo.Distance(tc.a, tc.b)
		if !ok || distance != tc.distance {
			t.Fatalf("Distance(%s, %s) = %d, %v", tc.a, tc.b, distance, ok)
		}
		link, ok := topo.LinkBetween(tc.a, tc.b)
		if !ok || link != tc.link {
			t.Fatalf("LinkBetween(%s, %s) = %s, %v", tc.a, tc.b, link, ok)
		}
		reverse, ok := topo.Relation(tc.b, tc.a)
		if !ok || reverse != relation {
			t.Fatalf("Relation not symmetric for %s/%s: %+v vs %+v", tc.a, tc.b, relation, reverse)
		}
	}
	if _, ok := topo.Relation("card-0", "missing"); ok {
		t.Fatal("Relation with unknown endpoint should fail")
	}
	if _, ok := topo.Distance("missing", "card-0"); ok {
		t.Fatal("Distance with unknown endpoint should fail")
	}
	if _, ok := topo.LinkBetween("card-0", "missing"); ok {
		t.Fatal("LinkBetween with unknown endpoint should fail")
	}
}

func TestFilterConstraintsAndMissingCandidates(t *testing.T) {
	topo := mustTopology(t, testSpec())
	all := []string{"card-5", "card-3", "card-1", "card-0", "card-2", "card-4"}
	cases := []struct {
		name       string
		candidates []string
		constraint Constraint
		want       []string
	}{
		{"wildcard sorted", all, Constraint{}, []string{"card-0", "card-1", "card-2", "card-3", "card-4", "card-5"}},
		{"by node", all, Constraint{Node: "node-0"}, []string{"card-0", "card-1"}},
		{"by switch", all, Constraint{Switch: "switch-0"}, []string{"card-0", "card-1", "card-2"}},
		{"by rack", all, Constraint{Rack: "rack-0"}, []string{"card-0", "card-1", "card-2", "card-3"}},
		{"by domain", all, Constraint{Domain: "domain-0"}, []string{"card-0", "card-1", "card-2", "card-3", "card-4"}},
		{"combined", all, Constraint{Node: "node-1", Domain: "domain-0"}, []string{"card-2"}},
		{"no match", all, Constraint{Node: "node-0", Domain: "domain-1"}, []string{}},
		{"missing excluded", []string{"missing", "card-3", "card-0"}, Constraint{}, []string{"card-0", "card-3"}},
		{"only missing", []string{"missing"}, Constraint{}, []string{}},
		{"empty", nil, Constraint{}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := topo.Filter(tc.candidates, tc.constraint)
			if err != nil {
				t.Fatalf("Filter: %v", err)
			}
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Fatalf("Filter = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFilterRejectsInvalidInput(t *testing.T) {
	topo := mustTopology(t, testSpec())
	long := strings.Repeat("a", MaxLabelBytes+1)
	if _, err := topo.Filter([]string{"card-0", "card-0"}, Constraint{}); !errors.Is(err, ErrDuplicateCandidate) {
		t.Fatalf("duplicate candidate error = %v", err)
	}
	if _, err := topo.Filter([]string{"", "card-0"}, Constraint{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty candidate error = %v", err)
	}
	if _, err := topo.Filter([]string{"card-0\u0000"}, Constraint{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("control candidate error = %v", err)
	}
	if _, err := topo.Filter([]string{"card-0"}, Constraint{Domain: long}); !errors.Is(err, ErrInvalidConstraint) {
		t.Fatalf("invalid constraint error = %v", err)
	}
	many := make([]string, MaxCandidates+1)
	if _, err := topo.Filter(many, Constraint{}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("candidate limit error = %v, want ErrLimitExceeded", err)
	}
}
