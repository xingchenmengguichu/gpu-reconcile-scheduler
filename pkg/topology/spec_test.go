package topology

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validTopologyJSON = `{
	"endpoints": [
		{"id":"card-0","node":"node-0","switch":"switch-0","rack":"rack-0","domain":"domain-0"},
		{"id":"card-1","node":"node-0","switch":"switch-0","rack":"rack-0","domain":"domain-0"}
	],
	"links": [
		{"a":"card-0","b":"card-1","class":"nvlink"}
	]
}`

func TestDecodeSpecValidAndLinkClassForms(t *testing.T) {
	spec, err := DecodeSpec([]byte(validTopologyJSON))
	if err != nil {
		t.Fatalf("DecodeSpec: %v", err)
	}
	if len(spec.Endpoints) != 2 || len(spec.Links) != 1 {
		t.Fatalf("decoded = %+v", spec)
	}
	if spec.Links[0].Class != LinkNVLink {
		t.Fatalf("class = %v, want nvlink", spec.Links[0].Class)
	}
	if _, err := New(spec); err != nil {
		t.Fatalf("New(decoded): %v", err)
	}
	numeric := strings.Replace(validTopologyJSON, `"class":"nvlink"`, `"class":2`, 1)
	spec, err = DecodeSpec([]byte(numeric))
	if err != nil || spec.Links[0].Class != LinkNVLink {
		t.Fatalf("numeric class decode = %+v, %v", spec, err)
	}
	linked, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(linked), `"class":"nvlink"`) {
		t.Fatalf("marshaled spec = %s", linked)
	}
}

func TestDecodeSpecRejectsStrictViolations(t *testing.T) {
	cases := []struct {
		name string
		body string
		want error
	}{
		{
			name: "unknown field",
			body: `{"endpoints":[{"id":"c","node":"n","switch":"s","rack":"r","domain":"d","extra":1}]}`,
			want: ErrInvalidSpec,
		},
		{
			name: "unknown top level field",
			body: `{"endpoints":[{"id":"c","node":"n","switch":"s","rack":"r","domain":"d"}],"extra":true}`,
			want: ErrInvalidSpec,
		},
		{
			name: "trailing object",
			body: validTopologyJSON + `{}`,
			want: ErrInvalidSpec,
		},
		{
			name: "trailing garbage",
			body: validTopologyJSON + ` garbage`,
			want: ErrInvalidSpec,
		},
		{
			name: "duplicate JSON key",
			body: `{"endpoints":[{"id":"c","node":"n","switch":"s","rack":"r","domain":"d"}],"endpoints":[]}`,
			want: ErrInvalidSpec,
		},
		{
			name: "duplicate JSON key different case",
			body: `{"endpoints":[{"id":"c","node":"n","switch":"s","rack":"r","domain":"d"}],"Endpoints":[]}`,
			want: ErrInvalidSpec,
		},
		{
			name: "duplicate endpoint",
			body: `{"endpoints":[
				{"id":"c","node":"n","switch":"s","rack":"r","domain":"d"},
				{"id":"c","node":"n","switch":"s","rack":"r","domain":"d"}
			]}`,
			want: ErrDuplicateEndpoint,
		},
		{
			name: "duplicate link",
			body: `{"endpoints":[
				{"id":"a","node":"n","switch":"s","rack":"r","domain":"d"},
				{"id":"b","node":"n","switch":"s","rack":"r","domain":"d"}
			],"links":[
				{"a":"a","b":"b","class":"pcie"},
				{"a":"b","b":"a","class":"nvlink"}
			]}`,
			want: ErrDuplicateLink,
		},
		{
			name: "hierarchy conflict",
			body: `{"endpoints":[
				{"id":"a","node":"n","switch":"s1","rack":"r","domain":"d"},
				{"id":"b","node":"n","switch":"s2","rack":"r","domain":"d"}
			]}`,
			want: ErrInconsistentHierarchy,
		},
		{
			name: "unknown link endpoint",
			body: `{"endpoints":[{"id":"a","node":"n","switch":"s","rack":"r","domain":"d"}],
				"links":[{"a":"a","b":"missing","class":"pcie"}]}`,
			want: ErrInvalidLink,
		},
		{
			name: "self link",
			body: `{"endpoints":[{"id":"a","node":"n","switch":"s","rack":"r","domain":"d"}],
				"links":[{"a":"a","b":"a","class":"pcie"}]}`,
			want: ErrInvalidLink,
		},
		{
			name: "unknown link class",
			body: `{"endpoints":[
				{"id":"a","node":"n","switch":"s","rack":"r","domain":"d"},
				{"id":"b","node":"n","switch":"s","rack":"r","domain":"d"}
			],"links":[{"a":"a","b":"b","class":"infiniband"}]}`,
			want: ErrInvalidLink,
		},
		{
			name: "invalid label length",
			body: `{"endpoints":[{"id":"c","node":"` + strings.Repeat("n", MaxLabelBytes+1) + `","switch":"s","rack":"r","domain":"d"}]}`,
			want: ErrInvalidEndpoint,
		},
		{
			name: "empty endpoints",
			body: `{"endpoints":[]}`,
			want: ErrInvalidSpec,
		},
		{
			name: "null document",
			body: `null`,
			want: ErrInvalidSpec,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := DecodeSpec([]byte(tc.body))
			if err == nil {
				t.Fatalf("DecodeSpec accepted body: %+v", spec)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want errors.Is %v", err, tc.want)
			}
		})
	}
}

func TestDecodeSpecRejectsOversizedInput(t *testing.T) {
	if _, err := DecodeSpec(make([]byte, MaxSpecBytes+1)); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("oversized bytes error = %v, want ErrLimitExceeded", err)
	}
	tooMany := Spec{Endpoints: make([]Endpoint, MaxEndpoints+1)}
	for i := range tooMany.Endpoints {
		tooMany.Endpoints[i] = Endpoint{ID: "card-" + itoa(i), Node: "node", Switch: "switch", Rack: "rack", Domain: "domain"}
	}
	data, err := json.Marshal(tooMany)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeSpec(data); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("oversized endpoints error = %v, want ErrLimitExceeded", err)
	}
	tooManyLinks := Spec{
		Endpoints: []Endpoint{
			{ID: "a", Node: "node", Switch: "switch", Rack: "rack", Domain: "domain"},
			{ID: "b", Node: "node", Switch: "switch", Rack: "rack", Domain: "domain"},
		},
		Links: make([]Link, MaxLinks+1),
	}
	for i := range tooManyLinks.Links {
		tooManyLinks.Links[i] = Link{A: "a", B: "b", Class: LinkPCIe}
	}
	data, err = json.Marshal(tooManyLinks)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeSpec(data); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("oversized links error = %v, want ErrLimitExceeded", err)
	}
}

func TestLoadSpec(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(validTopologyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := LoadSpec(good)
	if err != nil || len(spec.Endpoints) != 2 || len(spec.Links) != 1 {
		t.Fatalf("LoadSpec = %+v, %v", spec, err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(validTopologyJSON+"{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSpec(bad); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("LoadSpec trailing error = %v, want ErrInvalidSpec", err)
	}
	if _, err := LoadSpec(""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty path error = %v, want ErrInvalidRequest", err)
	}
	if _, err := LoadSpec(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("LoadSpec accepted a missing file")
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	pos := len(digits)
	for value > 0 {
		pos--
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[pos:])
}
