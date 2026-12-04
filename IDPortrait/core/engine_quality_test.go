package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestDownscaleUsesHighQualityInterpolation(t *testing.T) {
	// A 4x4 checkerboard reduced to 2x2: nearest-neighbour keeps pure black or
	// white, while CatmullRom blends to mid-gray. This guards the interpolation
	// change that replaced resizeNearest at the image entry point.
	src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			c := color.NRGBA{A: 255}
			if (x+y)%2 == 0 {
				c.R, c.G, c.B = 255, 255, 255
			}
			src.SetNRGBA(x, y, c)
		}
	}

	got := downscale(src, 2)
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 2 {
		t.Fatalf("unexpected downscaled bounds: %v", got.Bounds())
	}
	near := resizeNearest(src, 2, 2)
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			gr, _, _, _ := got.At(x, y).RGBA()
			nr, _, _, _ := near.At(x, y).RGBA()
			v := int(gr >> 8)
			if v <= 40 || v >= 215 {
				t.Fatalf("pixel (%d,%d) = %d, expected interpolated mid-gray", x, y, v)
			}
			if gr == nr {
				t.Fatalf("pixel (%d,%d) identical to nearest-neighbour result", x, y)
			}
		}
	}
}

func TestCapSourceSize(t *testing.T) {
	small := image.NewNRGBA(image.Rect(0, 0, 100, 50))
	if got := capSourceSize(small); got != image.Image(small) {
		t.Fatal("small images should be returned untouched")
	}

	big := image.NewNRGBA(image.Rect(0, 0, 5000, 2500))
	got := capSourceSize(big)
	if d := got.Bounds().Dx(); d != sourceMaxSide {
		t.Fatalf("capped width = %d, want %d", d, sourceMaxSide)
	}
	if d := got.Bounds().Dy(); d != sourceMaxSide/2 {
		t.Fatalf("capped height = %d, want %d", d, sourceMaxSide/2)
	}
}

func TestEngineSeparatesFullSourceFromPreview(t *testing.T) {
	const w, h = 2000, 1000
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x / 8), G: uint8(y / 8), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "large.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	e := NewEngine()
	loaded, err := e.LoadImage(path)
	if err != nil {
		t.Fatal(err)
	}

	preview, err := decodeDataURL(loaded.ImgBase64)
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Bounds().Dx(); d != previewMaxSide {
		t.Fatalf("preview width = %d, want %d", d, previewMaxSide)
	}
	if d := preview.Bounds().Dy(); d != previewMaxSide/2 {
		t.Fatalf("preview height = %d, want %d", d, previewMaxSide/2)
	}

	// Generate receives the preview data URL but must use the full-res original.
	full, originURL, err := e.resolveSource(loaded.ImgBase64)
	if err != nil {
		t.Fatal(err)
	}
	if originURL != loaded.ImgBase64 {
		t.Fatal("origin URL does not match the cached preview")
	}
	if d := full.Bounds().Dx(); d != w {
		t.Fatalf("generation width = %d, want %d", d, w)
	}
	if d := full.Bounds().Dy(); d != h {
		t.Fatalf("generation height = %d, want %d", d, h)
	}

	// A data URL from an external caller (e.g. camera) keeps its resolution too.
	externalURL, err := encodeJPEGDataURL(src, 92)
	if err != nil {
		t.Fatal(err)
	}
	external := NewEngine()
	full2, _, err := external.resolveSource(externalURL)
	if err != nil {
		t.Fatal(err)
	}
	if d := full2.Bounds().Dx(); d != w {
		t.Fatalf("external source width = %d, want %d", d, w)
	}
}

func TestEngineRepeatsDetectedRotationOnFullSource(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 0, A: 255})
		}
	}
	const previewURL = "data:image/jpeg;base64,cached-preview"

	e := NewEngine()
	e.mu.Lock()
	e.origImg = src
	e.lastDataURL = previewURL
	e.rotation = 90
	e.mu.Unlock()

	got, _, err := e.resolveSource(previewURL)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() != 100 || got.Bounds().Dy() != 200 {
		t.Fatalf("rotated bounds = %v, want 100x200", got.Bounds())
	}
	// rotate90 maps src(x, y) -> dst(h-1-y, x).
	want := src.At(0, 99)
	if actual := got.At(0, 0); actual != want {
		t.Fatalf("rotated pixel (0,0) = %v, want %v", actual, want)
	}
}
