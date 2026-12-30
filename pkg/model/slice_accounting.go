package model

import "fmt"

// Validate checks the card's slice accounting fields. Declared slice counts
// must be non-negative and ordered; measured slice occupancy must be
// non-negative and fit within SliceCount. MeasuredUsedSlices must be zero
// when MeasuredSliceKnown is false so a legacy unknown card cannot carry a
// stray measured value. Known-zero is valid and distinct from unknown.
func (c Card) Validate() error {
	if c.SliceCount < 0 {
		return fmt.Errorf("card %q has a negative slice count %d", c.ID, c.SliceCount)
	}
	if c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
		return fmt.Errorf("card %q declared used slices %d outside 0..%d", c.ID, c.UsedSlices, c.SliceCount)
	}
	if c.MeasuredUsedSlices < 0 || c.MeasuredUsedSlices > c.SliceCount {
		return fmt.Errorf("card %q measured used slices %d outside 0..%d", c.ID, c.MeasuredUsedSlices, c.SliceCount)
	}
	if !c.MeasuredSliceKnown && c.MeasuredUsedSlices != 0 {
		return fmt.Errorf("card %q has measured used slices %d with measured_slice_known=false", c.ID, c.MeasuredUsedSlices)
	}
	if err := ValidateCardDeclared(c); err != nil {
		return err
	}
	return nil
}
