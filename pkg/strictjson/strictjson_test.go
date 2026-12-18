package strictjson

import (
	"errors"
	"strings"
	"testing"
)

type sample struct {
	Name  string  `json:"name"`
	Inner *inner  `json:"inner,omitempty"`
	List  []inner `json:"list,omitempty"`
}

type inner struct {
	Value int `json:"value"`
}

func TestDecodeAcceptsValidDocument(t *testing.T) {
	var dst sample
	err := Decode([]byte(`{"name":"ok","inner":{"value":1},"list":[{"value":2},{"value":3}]}`), &dst)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if dst.Name != "ok" || dst.Inner == nil || dst.Inner.Value != 1 || len(dst.List) != 2 || dst.List[1].Value != 3 {
		t.Fatalf("decoded = %+v", dst)
	}
	// The same key in different objects is not a duplicate.
	if err := Decode([]byte(`{"inner":{"value":1},"list":[{"value":2}]}`), &sample{}); err != nil {
		t.Fatalf("repeated key in separate objects rejected: %v", err)
	}
}

func TestDecodeRejectsDuplicateKeys(t *testing.T) {
	cases := map[string]string{
		"top-level":        `{"name":"a","name":"b"}`,
		"nested":           `{"inner":{"value":1,"value":2}}`,
		"array element":    `{"list":[{"value":1,"value":2}]}`,
		"case-only":        `{"name":"a","Name":"b"}`,
		"nested case-only": `{"inner":{"value":1,"Value":2}}`,
		"second value":     `{"name":"a"}{"name":"b"}`,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			err := Decode([]byte(data), &sample{})
			if err == nil {
				t.Fatal("Decode accepted duplicate or trailing input")
			}
			if name == "second value" {
				if !errors.Is(err, ErrMultipleValues) {
					t.Fatalf("error = %v, want ErrMultipleValues", err)
				}
				return
			}
			if !errors.Is(err, ErrDuplicateKey) {
				t.Fatalf("error = %v, want ErrDuplicateKey", err)
			}
			if !strings.Contains(err.Error(), "duplicate JSON key") {
				t.Fatalf("error message = %q", err.Error())
			}
		})
	}
}

func TestDecodeRejectsUnknownFieldsTrailingAndEmpty(t *testing.T) {
	if err := Decode([]byte(`{"name":"ok","extra":1}`), &sample{}); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field error = %v", err)
	}
	if err := Decode([]byte(`{"name":"ok"} trailing`), &sample{}); err == nil {
		t.Fatal("Decode accepted trailing garbage")
	}
	for _, data := range []string{"", " \n\t"} {
		if err := Decode([]byte(data), &sample{}); !errors.Is(err, ErrEmpty) {
			t.Fatalf("empty error = %v, want ErrEmpty", err)
		}
	}
	if err := Decode([]byte(`{"name":`), &sample{}); err == nil {
		t.Fatal("Decode accepted truncated JSON")
	}
}

func TestDecodeRejectsDeepNesting(t *testing.T) {
	deep := strings.Repeat("[", maxNestingDepth+2) + strings.Repeat("]", maxNestingDepth+2)
	if err := Validate([]byte(deep)); err == nil {
		t.Fatal("Validate accepted excessive nesting")
	}
}
