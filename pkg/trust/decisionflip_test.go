package trust

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestCheckDecisionFlipOverAndUnderReporting(t *testing.T) {
	thresholds := DecisionThresholds{Values: []float64{100}}

	over, err := CheckDecisionFlip(150, 50, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if !over.Flip || over.ReportedBand != 1 || over.AggregateBand != 0 {
		t.Fatalf("over-report bands = %+v, want flip 1 vs 0", over)
	}
	if over.Direction != ReportingOver || over.TrustedValue != 50 || !over.Fallback {
		t.Fatalf("over-report result = %+v, want over/trusted 50/fallback", over)
	}

	under, err := CheckDecisionFlip(50, 150, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if !under.Flip || under.ReportedBand != 0 || under.AggregateBand != 1 {
		t.Fatalf("under-report bands = %+v, want flip 0 vs 1", under)
	}
	if under.Direction != ReportingUnder || under.TrustedValue != 150 || !under.Fallback {
		t.Fatalf("under-report result = %+v, want under/trusted 150/fallback", under)
	}

	same, err := CheckDecisionFlip(50, 90, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if same.Flip || same.ReportedBand != 0 || same.AggregateBand != 0 || same.Fallback {
		t.Fatalf("same-band result = %+v, want no flip", same)
	}
	if same.Direction != ReportingUnder {
		t.Fatalf("same-band direction = %q, want under (50 < 90)", same.Direction)
	}
	if same.TrustedValue != 90 {
		t.Fatalf("same-band trusted value = %v, want aggregate 90", same.TrustedValue)
	}
}

func TestCheckDecisionFlipBoundaryPolicies(t *testing.T) {
	values := []float64{10, 20}
	lowerDefault, err := CheckDecisionFlip(10, 9, DecisionThresholds{Values: values})
	if err != nil {
		t.Fatal(err)
	}
	if lowerDefault.Flip || lowerDefault.ReportedBand != 0 || lowerDefault.AggregateBand != 0 {
		t.Fatalf("default lower tie at 10 = %+v, want both band 0", lowerDefault)
	}
	lowerUpperSide, err := CheckDecisionFlip(10, 11, DecisionThresholds{Values: values, Boundary: BoundaryLower})
	if err != nil {
		t.Fatal(err)
	}
	if !lowerUpperSide.Flip || lowerUpperSide.ReportedBand != 0 || lowerUpperSide.AggregateBand != 1 {
		t.Fatalf("lower boundary 10 vs 11 = %+v, want bands 0 vs 1", lowerUpperSide)
	}
	upperLowerSide, err := CheckDecisionFlip(10, 9, DecisionThresholds{Values: values, Boundary: BoundaryUpper})
	if err != nil {
		t.Fatal(err)
	}
	if !upperLowerSide.Flip || upperLowerSide.ReportedBand != 1 || upperLowerSide.AggregateBand != 0 {
		t.Fatalf("upper boundary 10 vs 9 = %+v, want bands 1 vs 0", upperLowerSide)
	}
	upperTie, err := CheckDecisionFlip(10, 11, DecisionThresholds{Values: values, Boundary: BoundaryUpper})
	if err != nil {
		t.Fatal(err)
	}
	if upperTie.Flip || upperTie.ReportedBand != 1 || upperTie.AggregateBand != 1 {
		t.Fatalf("upper boundary 10 vs 11 = %+v, want both band 1", upperTie)
	}
	top, err := CheckDecisionFlip(25, 20, DecisionThresholds{Values: values, Boundary: BoundaryLower})
	if err != nil {
		t.Fatal(err)
	}
	if top.ReportedBand != 2 || top.AggregateBand != 1 || !top.Flip {
		t.Fatalf("top band result = %+v, want 2 vs 1 flip", top)
	}
}

func TestCheckDecisionFlipMultipleThresholdsAndDeterminism(t *testing.T) {
	thresholds := DecisionThresholds{Values: []float64{10, 20, 30}, Boundary: BoundaryLower}
	// Both are above threshold 10 but on opposite sides of threshold 20.
	first, err := CheckDecisionFlip(15, 25, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Flip || first.ReportedBand != 1 || first.AggregateBand != 2 {
		t.Fatalf("multi-threshold bands = %+v, want 1 vs 2 flip", first)
	}
	if first.Direction != ReportingUnder || first.TrustedValue != 25 || !first.Fallback {
		t.Fatalf("multi-threshold result = %+v", first)
	}
	for i := 0; i < 20; i++ {
		again, err := CheckDecisionFlip(15, 25, thresholds)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d = %+v, want %+v", i, again, first)
		}
	}
	// Values in the same middle band do not flip.
	same, err := CheckDecisionFlip(12, 18, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if same.Flip || same.ReportedBand != 1 || same.AggregateBand != 1 {
		t.Fatalf("same middle band = %+v, want no flip", same)
	}
}

func TestCheckDecisionFlipRejectsInvalidInputs(t *testing.T) {
	thresholdCases := map[string]DecisionThresholds{
		"empty":             {},
		"nil values":        {Values: nil, Boundary: BoundaryLower},
		"unsorted":          {Values: []float64{20, 10}},
		"duplicate":         {Values: []float64{10, 10}},
		"negative":          {Values: []float64{-1, 10}},
		"NaN":               {Values: []float64{math.NaN(), 10}},
		"positive infinity": {Values: []float64{10, math.Inf(1)}},
		"negative infinity": {Values: []float64{math.Inf(-1), 10}},
		"unknown boundary":  {Values: []float64{10}, Boundary: BoundaryPolicy("middle")},
	}
	for name, thresholds := range thresholdCases {
		t.Run("thresholds/"+name, func(t *testing.T) {
			if _, err := CheckDecisionFlip(1, 2, thresholds); !errors.Is(err, ErrInvalidThresholds) {
				t.Fatalf("err = %v, want ErrInvalidThresholds", err)
			}
		})
	}

	valid := DecisionThresholds{Values: []float64{10}}
	valueCases := []struct {
		name      string
		reported  float64
		aggregate float64
	}{
		{"reported NaN", math.NaN(), 1},
		{"aggregate NaN", 1, math.NaN()},
		{"reported Inf", math.Inf(1), 1},
		{"aggregate Inf", 1, math.Inf(-1)},
		{"reported negative", -1, 1},
		{"aggregate negative", 1, -1},
	}
	for _, tc := range valueCases {
		t.Run("value/"+tc.name, func(t *testing.T) {
			if _, err := CheckDecisionFlip(tc.reported, tc.aggregate, valid); !errors.Is(err, ErrInvalidChannelValue) {
				t.Fatalf("err = %v, want ErrInvalidChannelValue", err)
			}
		})
	}
}

func TestCheckDecisionFlipZeroThresholdsAllowed(t *testing.T) {
	// Zero is a valid finite non-negative threshold.
	result, err := CheckDecisionFlip(0, 1, DecisionThresholds{Values: []float64{0}, Boundary: BoundaryLower})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Flip || result.ReportedBand != 0 || result.AggregateBand != 1 {
		t.Fatalf("zero lower boundary = %+v, want 0 vs 1 flip", result)
	}
	upper, err := CheckDecisionFlip(0, 1, DecisionThresholds{Values: []float64{0}, Boundary: BoundaryUpper})
	if err != nil {
		t.Fatal(err)
	}
	if upper.Flip || upper.ReportedBand != 1 || upper.AggregateBand != 1 {
		t.Fatalf("zero upper boundary = %+v, want both band 1", upper)
	}
}
