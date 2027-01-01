package qr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/png"
	"strconv"
	"strings"
	"testing"
)

const (
	testConfirmationURL   = "https://panel.example/alerts/confirm?action=abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	goldenURLMatrixDigest = "417194dd99712473ee336eb0915cb9a1fdf8751d864ff1b295af2f7e5d493fbb"
	goldenURLSVGSHA256    = "e6f50d2ba48bbcfd74c7b22f4e98fccb45ae30a0a162597e2bc522afab067bbf"
	goldenURLPNGSHA256    = "bdd7477cb07c235c2a6873011f2d56926ebf2a05bfb69d9a3bf76a5071d457e9"
)

func TestEncodeBytesSupportsConfirmationURLAndBounds(t *testing.T) {
	code, err := EncodeBytes([]byte(testConfirmationURL))
	if err != nil {
		t.Fatalf("encode confirmation URL: %v", err)
	}
	if code.Version() < 1 || code.Version() > 15 {
		t.Fatalf("version = %d", code.Version())
	}
	if code.ModuleCount() != 17+4*code.Version() {
		t.Fatalf("module count = %d for version %d", code.ModuleCount(), code.Version())
	}
	second, err := EncodeBytes([]byte(testConfirmationURL))
	if err != nil {
		t.Fatal(err)
	}
	if code.MatrixDigest() != second.MatrixDigest() || code.Mask() != second.Mask() || code.Version() != second.Version() {
		t.Fatal("encoding is not deterministic")
	}
	// Finder patterns: dark outer border and 3x3 dark center at three corners.
	for _, center := range [][2]int{{3, 3}, {code.ModuleCount() - 4, 3}, {3, code.ModuleCount() - 4}} {
		if !code.Module(center[0], center[1]) {
			t.Fatalf("finder center at %v is light", center)
		}
		if !code.Module(center[0]-3, center[1]-3) || !code.Module(center[0]+3, center[1]+3) {
			t.Fatalf("finder border at %v is light", center)
		}
		if code.Module(center[0]-2, center[1]) || code.Module(center[0]+2, center[1]) {
			t.Fatalf("finder separator at %v is dark", center)
		}
	}
	if !code.Module(8, code.ModuleCount()-8) {
		t.Fatal("dark module is missing")
	}

	for _, length := range []int{0, 1, 14, 62, 106, 213, 300, MaxPayloadBytes} {
		payload := bytes.Repeat([]byte{'a'}, length)
		encoded, err := EncodeBytes(payload)
		if err != nil {
			t.Fatalf("encode %d bytes: %v", length, err)
		}
		if encoded.Version() < 1 || encoded.Version() > 15 {
			t.Fatalf("length %d version = %d", length, encoded.Version())
		}
	}
	if _, err := EncodeBytes(bytes.Repeat([]byte{'a'}, MaxPayloadBytes+1)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversize error = %v, want ErrPayloadTooLarge", err)
	}
}

func TestGoldenMatrixAndRenders(t *testing.T) {
	code, err := EncodeBytes([]byte(testConfirmationURL))
	if err != nil {
		t.Fatal(err)
	}
	if code.MatrixDigest() != goldenURLMatrixDigest {
		t.Fatalf("matrix digest = %s, want %s (version=%d modules=%d mask=%d)", code.MatrixDigest(), goldenURLMatrixDigest, code.Version(), code.ModuleCount(), code.Mask())
	}
	svgData, err := RenderSVG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil {
		t.Fatal(err)
	}
	svgDigest := sha256.Sum256(svgData)
	if got := hex.EncodeToString(svgDigest[:]); got != goldenURLSVGSHA256 {
		t.Fatalf("svg digest = %s, want %s (bytes=%d)", got, goldenURLSVGSHA256, len(svgData))
	}
	pngData, err := RenderPNG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil {
		t.Fatal(err)
	}
	pngDigest := sha256.Sum256(pngData)
	if got := hex.EncodeToString(pngDigest[:]); got != goldenURLPNGSHA256 {
		t.Fatalf("png digest = %s, want %s (bytes=%d)", got, goldenURLPNGSHA256, len(pngData))
	}
	// Re-rendering must produce byte-identical output.
	svgAgain, err := RenderSVG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil || !bytes.Equal(svgData, svgAgain) {
		t.Fatal("svg rendering is not deterministic")
	}
	pngAgain, err := RenderPNG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil || !bytes.Equal(pngData, pngAgain) {
		t.Fatal("png rendering is not deterministic")
	}
}

func TestRenderFixesScaleQuietZoneAndGeometry(t *testing.T) {
	code, err := EncodeBytes([]byte(testConfirmationURL))
	if err != nil {
		t.Fatal(err)
	}
	if ErrorCorrectionLevel != "M" || DefaultModuleScale != 8 || DefaultQuietZone != 4 {
		t.Fatalf("render constants changed: ecc=%s scale=%d quiet=%d", ErrorCorrectionLevel, DefaultModuleScale, DefaultQuietZone)
	}
	pixels, err := RenderedPixelSize(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil {
		t.Fatal(err)
	}
	if want := (code.ModuleCount() + 2*DefaultQuietZone) * DefaultModuleScale; pixels != want {
		t.Fatalf("pixel size = %d, want %d", pixels, want)
	}
	svgData, err := RenderSVG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil {
		t.Fatal(err)
	}
	text := string(svgData)
	for _, fragment := range []string{
		"<svg xmlns=\"http://www.w3.org/2000/svg\"",
		"width=\"" + strconv.Itoa(pixels) + "\"",
		"height=\"" + strconv.Itoa(pixels) + "\"",
		"viewBox=\"0 0 " + strconv.Itoa(pixels) + " " + strconv.Itoa(pixels) + "\"",
		"shape-rendering=\"crispEdges\"",
		"fill=\"#ffffff\"",
		"fill=\"#000000\"",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("svg is missing %q", fragment)
		}
	}
	if strings.Contains(strings.ToLower(text), "timestamp") || strings.Contains(text, "2027") {
		t.Fatal("svg contains time metadata")
	}
	pngData, err := RenderPNG(code, DefaultModuleScale, DefaultQuietZone)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatal(err)
	}
	bounds := decoded.Bounds()
	if bounds.Dx() != pixels || bounds.Dy() != pixels {
		t.Fatalf("png bounds = %dx%d, want %dx%d", bounds.Dx(), bounds.Dy(), pixels, pixels)
	}
	// The quiet zone and a dark finder corner must render with expected colors.
	r, g, b, _ := decoded.At(0, 0).RGBA()
	if r>>8 != 255 || g>>8 != 255 || b>>8 != 255 {
		t.Fatal("quiet zone pixel is not white")
	}
	darkX := (DefaultQuietZone + 0) * DefaultModuleScale
	darkY := (DefaultQuietZone + 0) * DefaultModuleScale
	r, g, b, _ = decoded.At(darkX, darkY).RGBA()
	if r != 0 || g != 0 || b != 0 {
		t.Fatal("finder corner module is not black")
	}
	for _, params := range []struct{ scale, quiet int }{{0, 4}, {65, 4}, {8, -1}, {8, 17}} {
		if _, err := RenderSVG(code, params.scale, params.quiet); !errors.Is(err, ErrInvalidRender) {
			t.Errorf("RenderSVG(%d,%d) error = %v", params.scale, params.quiet, err)
		}
		if _, err := RenderPNG(code, params.scale, params.quiet); !errors.Is(err, ErrInvalidRender) {
			t.Errorf("RenderPNG(%d,%d) error = %v", params.scale, params.quiet, err)
		}
	}
	if _, err := RenderSVG(nil, DefaultModuleScale, DefaultQuietZone); !errors.Is(err, ErrInvalidRender) {
		t.Errorf("nil code error = %v", err)
	}
}
