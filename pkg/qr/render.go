package qr

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
)

// RenderSVG renders the symbol as a deterministic SVG document with a white
// background, black modules, the requested square module scale in pixels, and
// the requested quiet-zone width in modules. The output contains no metadata,
// timestamps, or random identifiers.
func RenderSVG(code *Code, moduleScale, quietZone int) ([]byte, error) {
	if err := validateRender(code, moduleScale, quietZone); err != nil {
		return nil, err
	}
	size := code.size + 2*quietZone
	pixels := size * moduleScale
	var buffer bytes.Buffer
	buffer.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	fmt.Fprintf(&buffer, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%d\" height=\"%d\" viewBox=\"0 0 %d %d\" shape-rendering=\"crispEdges\">\n", pixels, pixels, pixels, pixels)
	buffer.WriteString("<rect width=\"100%\" height=\"100%\" fill=\"#ffffff\"/>\n")
	buffer.WriteString("<path fill=\"#000000\" d=\"")
	for y := 0; y < code.size; y++ {
		x := 0
		for x < code.size {
			if !code.modules[y][x] {
				x++
				continue
			}
			start := x
			for x < code.size && code.modules[y][x] {
				x++
			}
			runWidth := (x - start) * moduleScale
			left := (quietZone + start) * moduleScale
			top := (quietZone + y) * moduleScale
			buffer.WriteByte('M')
			buffer.WriteString(strconv.Itoa(left))
			buffer.WriteByte(' ')
			buffer.WriteString(strconv.Itoa(top))
			buffer.WriteByte('h')
			buffer.WriteString(strconv.Itoa(runWidth))
			buffer.WriteByte('v')
			buffer.WriteString(strconv.Itoa(moduleScale))
			buffer.WriteString("h-")
			buffer.WriteString(strconv.Itoa(runWidth))
			buffer.WriteByte('z')
		}
	}
	buffer.WriteString("\"/>\n</svg>\n")
	return buffer.Bytes(), nil
}

// RenderPNG renders the symbol as a deterministic black-and-white PNG with
// the requested square module scale in pixels and quiet-zone width in modules.
func RenderPNG(code *Code, moduleScale, quietZone int) ([]byte, error) {
	if err := validateRender(code, moduleScale, quietZone); err != nil {
		return nil, err
	}
	pixels := (code.size + 2*quietZone) * moduleScale
	imageData := image.NewRGBA(image.Rect(0, 0, pixels, pixels))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	for y := 0; y < pixels; y++ {
		for x := 0; x < pixels; x++ {
			imageData.SetRGBA(x, y, white)
		}
	}
	for y := 0; y < code.size; y++ {
		for x := 0; x < code.size; x++ {
			if !code.modules[y][x] {
				continue
			}
			left := (quietZone + x) * moduleScale
			top := (quietZone + y) * moduleScale
			for dy := 0; dy < moduleScale; dy++ {
				for dx := 0; dx < moduleScale; dx++ {
					imageData.SetRGBA(left+dx, top+dy, black)
				}
			}
		}
	}
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := encoder.Encode(&buffer, imageData); err != nil {
		return nil, fmt.Errorf("qr: encode png: %w", err)
	}
	return buffer.Bytes(), nil
}

// RenderedPixelSize returns the square output size in pixels for the symbol
// and render parameters.
func RenderedPixelSize(code *Code, moduleScale, quietZone int) (int, error) {
	if err := validateRender(code, moduleScale, quietZone); err != nil {
		return 0, err
	}
	return (code.size + 2*quietZone) * moduleScale, nil
}

func validateRender(code *Code, moduleScale, quietZone int) error {
	if code == nil || code.size == 0 {
		return fmt.Errorf("%w: code is required", ErrInvalidRender)
	}
	if moduleScale < 1 || moduleScale > 64 {
		return fmt.Errorf("%w: module scale must be 1 through 64", ErrInvalidRender)
	}
	if quietZone < 0 || quietZone > 16 {
		return fmt.Errorf("%w: quiet zone must be 0 through 16", ErrInvalidRender)
	}
	if code.size+2*quietZone > 512 {
		return errors.New("qr: rendered symbol exceeds 512 modules")
	}
	return nil
}
