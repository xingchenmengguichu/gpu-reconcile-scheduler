// Package qr implements a deterministic, dependency-free QR Code encoder for
// byte-mode payloads up to version 15 with error-correction level M. It emits
// the module matrix, deterministic SVG, and deterministic PNG rendered with
// fixed scale and quiet-zone parameters. No timestamps, randomness, or
// external state affect the output.
package qr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	// ErrorCorrectionLevel is the fixed QR error-correction level.
	ErrorCorrectionLevel = "M"
	// MaxPayloadBytes is the byte-mode capacity at version 15, level M.
	MaxPayloadBytes = 412
	// DefaultModuleScale is the pixel size of one module for rendered output.
	DefaultModuleScale = 8
	// DefaultQuietZone is the quiet-zone width in modules on every side.
	DefaultQuietZone    = 4
	maxSupportedVersion = 15
)

var (
	ErrPayloadTooLarge = errors.New("qr: payload exceeds version 15 level M capacity")
	ErrInvalidRender   = errors.New("qr: invalid render parameters")
)

type blockGroup struct {
	count         int
	dataCodewords int
}

type versionSpec struct {
	errorCorrectionPerBlock int
	groups                  []blockGroup
}

// Level M block layout from ISO/IEC 18004; versions 1 through 15.
var versionSpecs = [...]versionSpec{
	{},
	{errorCorrectionPerBlock: 10, groups: []blockGroup{{count: 1, dataCodewords: 16}}},
	{errorCorrectionPerBlock: 16, groups: []blockGroup{{count: 1, dataCodewords: 28}}},
	{errorCorrectionPerBlock: 26, groups: []blockGroup{{count: 1, dataCodewords: 44}}},
	{errorCorrectionPerBlock: 18, groups: []blockGroup{{count: 2, dataCodewords: 32}}},
	{errorCorrectionPerBlock: 24, groups: []blockGroup{{count: 2, dataCodewords: 43}}},
	{errorCorrectionPerBlock: 16, groups: []blockGroup{{count: 4, dataCodewords: 27}}},
	{errorCorrectionPerBlock: 18, groups: []blockGroup{{count: 4, dataCodewords: 31}}},
	{errorCorrectionPerBlock: 22, groups: []blockGroup{{count: 2, dataCodewords: 38}, {count: 2, dataCodewords: 39}}},
	{errorCorrectionPerBlock: 22, groups: []blockGroup{{count: 3, dataCodewords: 36}, {count: 2, dataCodewords: 37}}},
	{errorCorrectionPerBlock: 26, groups: []blockGroup{{count: 4, dataCodewords: 43}, {count: 1, dataCodewords: 44}}},
	{errorCorrectionPerBlock: 30, groups: []blockGroup{{count: 1, dataCodewords: 50}, {count: 4, dataCodewords: 51}}},
	{errorCorrectionPerBlock: 22, groups: []blockGroup{{count: 6, dataCodewords: 36}, {count: 2, dataCodewords: 37}}},
	{errorCorrectionPerBlock: 22, groups: []blockGroup{{count: 8, dataCodewords: 37}, {count: 1, dataCodewords: 38}}},
	{errorCorrectionPerBlock: 24, groups: []blockGroup{{count: 4, dataCodewords: 40}, {count: 5, dataCodewords: 41}}},
	{errorCorrectionPerBlock: 24, groups: []blockGroup{{count: 5, dataCodewords: 41}, {count: 5, dataCodewords: 42}}},
}

var alignmentPositions = map[int][]int{
	1:  nil,
	2:  {6, 18},
	3:  {6, 22},
	4:  {6, 26},
	5:  {6, 30},
	6:  {6, 34},
	7:  {6, 22, 38},
	8:  {6, 24, 42},
	9:  {6, 26, 46},
	10: {6, 28, 50},
	11: {6, 30, 54},
	12: {6, 32, 58},
	13: {6, 34, 62},
	14: {6, 26, 46, 66},
	15: {6, 26, 48, 70},
}

// Code is one encoded QR symbol. Modules are indexed as Modules[y][x] with
// true meaning a dark module.
type Code struct {
	version int
	size    int
	mask    int
	modules [][]bool
}

// Version returns the QR symbol version (1 through 15).
func (c *Code) Version() int { return c.version }

// ModuleCount returns the symbol width and height in modules excluding the
// quiet zone.
func (c *Code) ModuleCount() int { return c.size }

// Mask returns the selected mask pattern index (0 through 7).
func (c *Code) Mask() int { return c.mask }

// ECCLevel returns the error-correction level label.
func (c *Code) ECCLevel() string { return ErrorCorrectionLevel }

// Module reports whether the module at column x, row y is dark. Coordinates
// outside the symbol return false.
func (c *Code) Module(x, y int) bool {
	if c == nil || x < 0 || y < 0 || x >= c.size || y >= c.size {
		return false
	}
	return c.modules[y][x]
}

// Matrix returns a copy of the module matrix rows.
func (c *Code) Matrix() [][]bool {
	if c == nil {
		return nil
	}
	out := make([][]bool, c.size)
	for y := range c.modules {
		out[y] = append([]bool(nil), c.modules[y]...)
	}
	return out
}

// MatrixDigest returns a deterministic SHA-256 digest of the module matrix,
// one "1"/"0" character per module plus a newline per row.
func (c *Code) MatrixDigest() string {
	if c == nil {
		return ""
	}
	var builder strings.Builder
	builder.Grow(c.size * (c.size + 1))
	for y := 0; y < c.size; y++ {
		for x := 0; x < c.size; x++ {
			if c.modules[y][x] {
				builder.WriteByte('1')
			} else {
				builder.WriteByte('0')
			}
		}
		builder.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}

// EncodeBytes encodes payload bytes in QR byte mode using the smallest version
// (1 through 15) at error-correction level M.
func EncodeBytes(payload []byte) (*Code, error) {
	if len(payload) > MaxPayloadBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrPayloadTooLarge, len(payload))
	}
	version, err := selectVersion(len(payload))
	if err != nil {
		return nil, err
	}
	dataCodewords, err := encodeDataCodewords(payload, version)
	if err != nil {
		return nil, err
	}
	allCodewords := addErrorCorrection(dataCodewords, version)
	size := 17 + 4*version
	base := newMatrix(size)
	drawFunctionPatterns(base, version)
	drawCodewords(base, allCodewords)

	bestPenalty := -1
	bestMask := 0
	var best [][]bool
	for mask := 0; mask < 8; mask++ {
		candidate := cloneMatrix(base)
		applyMask(candidate, base.function, mask)
		drawFormatBits(candidate, mask)
		penalty := matrixPenalty(candidate.modules)
		if bestPenalty < 0 || penalty < bestPenalty {
			bestPenalty = penalty
			bestMask = mask
			best = candidate.modules
		}
	}
	return &Code{version: version, size: size, mask: bestMask, modules: best}, nil
}

type matrix struct {
	modules  [][]bool
	function [][]bool
}

func newMatrix(size int) *matrix {
	return &matrix{
		modules:  makeBoolGrid(size),
		function: makeBoolGrid(size),
	}
}

func makeBoolGrid(size int) [][]bool {
	grid := make([][]bool, size)
	for y := range grid {
		grid[y] = make([]bool, size)
	}
	return grid
}

func cloneMatrix(source *matrix) *matrix {
	cloned := newMatrix(len(source.modules))
	for y := range source.modules {
		copy(cloned.modules[y], source.modules[y])
		copy(cloned.function[y], source.function[y])
	}
	return cloned
}

func totalDataCodewords(version int) int {
	total := 0
	for _, group := range versionSpecs[version].groups {
		total += group.count * group.dataCodewords
	}
	return total
}

func selectVersion(payloadBytes int) (int, error) {
	for version := 1; version <= maxSupportedVersion; version++ {
		countBits := 8
		if version >= 10 {
			countBits = 16
		}
		if payloadBytes >= (1 << countBits) {
			continue
		}
		requiredBits := 4 + countBits + payloadBytes*8
		if requiredBits <= totalDataCodewords(version)*8 {
			return version, nil
		}
	}
	return 0, fmt.Errorf("%w: %d bytes", ErrPayloadTooLarge, payloadBytes)
}

type bitBuffer struct {
	bits []bool
}

func (b *bitBuffer) appendBits(value uint32, count int) {
	for i := count - 1; i >= 0; i-- {
		b.bits = append(b.bits, (value>>uint(i))&1 != 0)
	}
}

func encodeDataCodewords(payload []byte, version int) ([]byte, error) {
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	capacityBits := totalDataCodewords(version) * 8
	var bits bitBuffer
	bits.appendBits(0b0100, 4)
	bits.appendBits(uint32(len(payload)), countBits)
	for _, value := range payload {
		bits.appendBits(uint32(value), 8)
	}
	terminator := 4
	if remaining := capacityBits - len(bits.bits); remaining < terminator {
		terminator = remaining
	}
	if terminator > 0 {
		bits.appendBits(0, terminator)
	}
	for len(bits.bits)%8 != 0 {
		bits.appendBits(0, 1)
	}
	padBytes := []byte{0xEC, 0x11}
	for padIndex := 0; len(bits.bits) < capacityBits; padIndex++ {
		bits.appendBits(uint32(padBytes[padIndex%2]), 8)
	}
	if len(bits.bits) != capacityBits {
		return nil, errors.New("qr: internal data bit length mismatch")
	}
	result := make([]byte, 0, capacityBits/8)
	for index := 0; index < len(bits.bits); index += 8 {
		var value byte
		for bit := 0; bit < 8; bit++ {
			value <<= 1
			if bits.bits[index+bit] {
				value |= 1
			}
		}
		result = append(result, value)
	}
	return result, nil
}

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	value := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(value)
		gfLog[value] = byte(i)
		value <<= 1
		if value&0x100 != 0 {
			value ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMultiply(left, right byte) byte {
	if left == 0 || right == 0 {
		return 0
	}
	return gfExp[int(gfLog[left])+int(gfLog[right])]
}

func reedSolomonDivisor(degree int) []byte {
	divisor := make([]byte, degree)
	divisor[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			divisor[j] = gfMultiply(divisor[j], root)
			if j+1 < degree {
				divisor[j] ^= divisor[j+1]
			}
		}
		root = gfMultiply(root, 0x02)
	}
	return divisor
}

func reedSolomonRemainder(data, divisor []byte) []byte {
	result := make([]byte, len(divisor))
	for _, value := range data {
		factor := value ^ result[0]
		copy(result, result[1:])
		result[len(result)-1] = 0
		for i, coefficient := range divisor {
			result[i] ^= gfMultiply(coefficient, factor)
		}
	}
	return result
}

func addErrorCorrection(data []byte, version int) []byte {
	spec := versionSpecs[version]
	divisor := reedSolomonDivisor(spec.errorCorrectionPerBlock)
	type block struct {
		data []byte
		ecc  []byte
	}
	blocks := make([]block, 0, 8)
	offset := 0
	for _, group := range spec.groups {
		for i := 0; i < group.count; i++ {
			end := offset + group.dataCodewords
			chunk := append([]byte(nil), data[offset:end]...)
			blocks = append(blocks, block{data: chunk, ecc: reedSolomonRemainder(chunk, divisor)})
			offset = end
		}
	}
	result := make([]byte, 0, len(data)+len(blocks)*spec.errorCorrectionPerBlock)
	maxData := 0
	for _, item := range blocks {
		if len(item.data) > maxData {
			maxData = len(item.data)
		}
	}
	for i := 0; i < maxData; i++ {
		for _, item := range blocks {
			if i < len(item.data) {
				result = append(result, item.data[i])
			}
		}
	}
	for i := 0; i < spec.errorCorrectionPerBlock; i++ {
		for _, item := range blocks {
			result = append(result, item.ecc[i])
		}
	}
	return result
}

func drawFunctionPatterns(target *matrix, version int) {
	size := len(target.modules)
	for i := 0; i < size; i++ {
		target.setFunction(6, i, i%2 == 0)
		target.setFunction(i, 6, i%2 == 0)
	}
	drawFinderPattern(target, 3, 3)
	drawFinderPattern(target, size-4, 3)
	drawFinderPattern(target, 3, size-4)

	positions := alignmentPositions[version]
	for i, first := range positions {
		for j, second := range positions {
			if (i == 0 && j == 0) || (i == 0 && j == len(positions)-1) || (i == len(positions)-1 && j == 0) {
				continue
			}
			drawAlignmentPattern(target, first, second)
		}
	}
	drawFormatBits(target, 0)
	if version >= 7 {
		drawVersionBits(target, version)
	}
}

func (m *matrix) setFunction(x, y int, dark bool) {
	if x < 0 || y < 0 || x >= len(m.modules) || y >= len(m.modules) {
		return
	}
	m.modules[y][x] = dark
	m.function[y][x] = true
}

func drawFinderPattern(target *matrix, centerX, centerY int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			distance := absInt(dx)
			if absInt(dy) > distance {
				distance = absInt(dy)
			}
			dark := distance != 2 && distance != 4
			target.setFunction(centerX+dx, centerY+dy, dark)
		}
	}
}

func drawAlignmentPattern(target *matrix, centerX, centerY int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			distance := absInt(dx)
			if absInt(dy) > distance {
				distance = absInt(dy)
			}
			target.setFunction(centerX+dx, centerY+dy, distance != 1)
		}
	}
}

func drawFormatBits(target *matrix, mask int) {
	bits := computeFormatBits(mask)
	size := len(target.modules)
	for i := 0; i <= 5; i++ {
		target.setFunction(8, i, getBit(bits, i))
	}
	target.setFunction(8, 7, getBit(bits, 6))
	target.setFunction(8, 8, getBit(bits, 7))
	target.setFunction(7, 8, getBit(bits, 8))
	for i := 9; i < 15; i++ {
		target.setFunction(14-i, 8, getBit(bits, i))
	}
	for i := 0; i < 8; i++ {
		target.setFunction(size-1-i, 8, getBit(bits, i))
	}
	for i := 8; i < 15; i++ {
		target.setFunction(8, size-15+i, getBit(bits, i))
	}
	target.setFunction(8, size-8, true)
}

func computeFormatBits(mask int) int {
	// Level M has format bits 00 in the two-bit error-correction field.
	data := mask
	remainder := data
	for i := 0; i < 10; i++ {
		remainder = (remainder << 1) ^ ((remainder >> 9) * 0x537)
	}
	return ((data << 10) | remainder) ^ 0x5412
}

func drawVersionBits(target *matrix, version int) {
	bits := computeVersionBits(version)
	size := len(target.modules)
	for i := 0; i < 18; i++ {
		bit := getBit(bits, i)
		a := size - 11 + i%3
		b := i / 3
		target.setFunction(a, b, bit)
		target.setFunction(b, a, bit)
	}
}

func computeVersionBits(version int) int {
	remainder := version
	for i := 0; i < 12; i++ {
		remainder = (remainder << 1) ^ ((remainder >> 11) * 0x1F25)
	}
	return (version << 12) | remainder
}

func getBit(value, index int) bool {
	return (value>>uint(index))&1 != 0
}

func drawCodewords(target *matrix, codewords []byte) {
	size := len(target.modules)
	bitIndex := 0
	totalBits := len(codewords) * 8
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vertical := 0; vertical < size; vertical++ {
			for column := 0; column < 2; column++ {
				x := right - column
				upward := ((right + 1) & 2) == 0
				y := vertical
				if upward {
					y = size - 1 - vertical
				}
				if !target.function[y][x] && bitIndex < totalBits {
					target.modules[y][x] = getBit(int(codewords[bitIndex>>3]), 7-(bitIndex&7))
					bitIndex++
				}
			}
		}
	}
}

func applyMask(target *matrix, function [][]bool, mask int) {
	for y := range target.modules {
		for x := range target.modules[y] {
			if function[y][x] {
				continue
			}
			if maskApplies(mask, x, y) {
				target.modules[y][x] = !target.modules[y][x]
			}
		}
	}
}

func maskApplies(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	case 7:
		return ((x+y)%2+x*y%3)%2 == 0
	default:
		return false
	}
}

func matrixPenalty(modules [][]bool) int {
	size := len(modules)
	score := 0
	for y := 0; y < size; y++ {
		runColor := modules[y][0]
		runLength := 1
		for x := 1; x < size; x++ {
			if modules[y][x] == runColor {
				runLength++
				if runLength == 5 {
					score += 3
				} else if runLength > 5 {
					score++
				}
			} else {
				runColor = modules[y][x]
				runLength = 1
			}
		}
	}
	for x := 0; x < size; x++ {
		runColor := modules[0][x]
		runLength := 1
		for y := 1; y < size; y++ {
			if modules[y][x] == runColor {
				runLength++
				if runLength == 5 {
					score += 3
				} else if runLength > 5 {
					score++
				}
			} else {
				runColor = modules[y][x]
				runLength = 1
			}
		}
	}
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			color := modules[y][x]
			if modules[y][x+1] == color && modules[y+1][x] == color && modules[y+1][x+1] == color {
				score += 3
			}
		}
	}
	finderA := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
	finderB := [11]bool{false, false, false, false, true, false, true, true, true, false, true}
	for y := 0; y < size; y++ {
		for x := 0; x <= size-11; x++ {
			matchA, matchB := true, true
			for i := 0; i < 11; i++ {
				if modules[y][x+i] != finderA[i] {
					matchA = false
				}
				if modules[y][x+i] != finderB[i] {
					matchB = false
				}
			}
			if matchA || matchB {
				score += 40
			}
		}
	}
	for x := 0; x < size; x++ {
		for y := 0; y <= size-11; y++ {
			matchA, matchB := true, true
			for i := 0; i < 11; i++ {
				if modules[y+i][x] != finderA[i] {
					matchA = false
				}
				if modules[y+i][x] != finderB[i] {
					matchB = false
				}
			}
			if matchA || matchB {
				score += 40
			}
		}
	}
	dark := 0
	for y := range modules {
		for x := range modules[y] {
			if modules[y][x] {
				dark++
			}
		}
	}
	total := size * size
	numerator := dark*20 - total*10
	if numerator < 0 {
		numerator = -numerator
	}
	k := (numerator+total-1)/total - 1
	if k > 0 {
		score += k * 10
	}
	return score
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
