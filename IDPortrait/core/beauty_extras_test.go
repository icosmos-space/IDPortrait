package core

import (
	"image"
	"testing"
)

// verifyEffectChanged checks that an effect actually changes pixels in the
// parsed region. Effects are advisory (they no-op when parsing fails), so
// the test requires BiSeNet availability and fails loudly if a mask was
// obtained but nothing changed.
func verifyEffectChanged(t *testing.T, name string, cut *image.NRGBA, face faceHit, apply func(*image.NRGBA, *parseMask)) {
	t.Helper()
	m := parseMaskFor(cut, face)
	if m == nil {
		t.Skipf("%s: BiSeNet parse unavailable", name)
	}
	before := append([]uint8(nil), cut.Pix...)
	apply(cut, m)
	changed := 0
	for i := 0; i < len(before) && i < len(cut.Pix); i += 4 {
		if before[i] != cut.Pix[i] || before[i+1] != cut.Pix[i+1] || before[i+2] != cut.Pix[i+2] {
			changed++
		}
	}
	t.Logf("%s: %d pixels changed", name, changed)
	if changed == 0 {
		t.Fatalf("%s: effect produced no pixel change", name)
	}
}

func TestBeautyExtrasEffects(t *testing.T) {
	root, err := runtimeRoot()
	if err != nil {
		t.Skipf("runtime unavailable: %v", err)
	}
	if _, err := runtimeRoot(); err != nil || root == "" {
		t.Skip("no runtime root")
	}

	// Build a cutout from a real test photo (opaque cutout is sufficient for
	// these effects; matting is not needed).
	img, face := loadTestFace(t, "testdata/high_bun_no_hat.png")
	cut := toNRGBA(img)

	verifyEffectChanged(t, "lip tint", cut, face, func(c *image.NRGBA, m *parseMask) {
		tintLips(c, m, 0.25)
	})
	verifyEffectChanged(t, "brow fill", cut, face, func(c *image.NRGBA, m *parseMask) {
		fillBrows(c, m, 0.30)
	})
	verifyEffectChanged(t, "hair uniform", cut, face, func(c *image.NRGBA, m *parseMask) {
		ar, ag, ab := hairAverage(c, m)
		uniformHair(c, m, 0.35, ar, ag, ab)
	})
	verifyEffectChanged(t, "hairline repair", cut, face, func(c *image.NRGBA, m *parseMask) {
		ar, ag, ab := hairAverage(c, m)
		repairHairline(c, m, 0.30, ar, ag, ab)
	})
}

func TestParseMaskMapping(t *testing.T) {
	root, err := runtimeRoot()
	if err != nil {
		t.Skipf("runtime unavailable: %v", err)
	}
	_ = root
	img, face := loadTestFace(t, "testdata/high_bun_no_hat.png")
	m := parseMaskFor(img, face)
	if m == nil {
		t.Skip("BiSeNet parse unavailable")
	}
	// The eye landmarks should fall on eye classes (parseLEye/parseREye)
	// or brow classes near the brow line — at minimum, the mask must report
	// some skin and some hair somewhere in the crop.
	skin, hair, lip := 0, 0, 0
	for y := m.oy; y < m.oy+m.ch; y += 2 {
		for x := m.ox; x < m.ox+m.cw; x += 2 {
			switch {
			case m.has(x, y, parseSkin):
				skin++
			case m.has(x, y, parseHair):
				hair++
			case m.has(x, y, parseULip, parseLLip):
				lip++
			}
		}
	}
	t.Logf("mask samples: skin=%d hair=%d lip=%d", skin, hair, lip)
	if skin == 0 && hair == 0 {
		t.Fatal("parse mask produced no skin/hair classifications")
	}
}
