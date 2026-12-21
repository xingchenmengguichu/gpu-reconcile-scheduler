package model

import (
	"strings"
	"testing"
)

func TestCardValidateSliceAccounting(t *testing.T) {
	valid := Card{ID: "card-a", SliceCount: 4, UsedSlices: 2}
	cases := []struct {
		name string
		card Card
		want string
	}{
		{"legacy unknown zero", valid, ""},
		{"known zero", Card{ID: "card-a", SliceCount: 4, MeasuredSliceKnown: true}, ""},
		{"known within", Card{ID: "card-a", SliceCount: 4, MeasuredSliceKnown: true, MeasuredUsedSlices: 2}, ""},
		{"negative declared count", Card{ID: "card-a", SliceCount: -1}, "negative slice count"},
		{"declared used above capacity", Card{ID: "card-a", SliceCount: 4, UsedSlices: 5}, "declared used"},
		{"negative declared used", Card{ID: "card-a", SliceCount: 4, UsedSlices: -1}, "declared used"},
		{"negative measured used", Card{ID: "card-a", SliceCount: 4, MeasuredSliceKnown: true, MeasuredUsedSlices: -1}, "measured used"},
		{"measured used above capacity", Card{ID: "card-a", SliceCount: 4, MeasuredSliceKnown: true, MeasuredUsedSlices: 5}, "measured used"},
		{"unknown with nonzero measured", Card{ID: "card-a", SliceCount: 4, MeasuredUsedSlices: 1}, "measured_slice_known=false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.card.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want substring %q", err, tc.want)
			}
		})
	}
}
