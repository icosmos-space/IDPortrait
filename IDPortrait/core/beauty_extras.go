package core

import (
	"image"
	"math"
)

// Makeup / hair treatments driven by the BiSeNet 19-class face parsing map
// that the project already ships (bisenet-resnet18.onnx). Everything here is
// advisory: when parsing is unavailable the photo is left untouched.
//
// Supported effects (see README / StudioRightRail):
//   - lip tint        (parseULip, parseLLip)
//   - brow fill       (parseLBrow, parseRBrow)
//   - hair color uniform + hairline repair (parseHair)
//
// The parse network consumes a face crop resized to 512x512 and returns a
// 512x512 per-pixel class map. parseMask keeps the crop origin/size so the
// labels can be sampled back onto the full-resolution cutout.

type parseMask struct {
	labels []uint8
	side   int
	ox, oy int // crop origin in full-image coordinates
	cw, ch int // crop size in full-image pixels
}

// cropForParse mirrors cropFaceNRGBAPad but also reports the crop origin.
func cropForParse(img *image.NRGBA, face faceHit, padL, padT, padR, padB float64) (*image.NRGBA, int, int) {
	if img == nil {
		return nil, 0, 0
	}
	bw, bh := img.Bounds().Dx(), img.Bounds().Dy()
	x1, y1, x2, y2 := face.x, face.y, face.x+face.w, face.y+face.h
	fw, fh := x2-x1, y2-y1
	if fw < 8 || fh < 8 {
		return nil, 0, 0
	}
	l := int(math.Floor(x1 - fw*padL))
	t := int(math.Floor(y1 - fh*padT))
	r := int(math.Ceil(x2 + fw*padR))
	b := int(math.Ceil(y2 + fh*padB))
	if l < 0 {
		l = 0
	}
	if t < 0 {
		t = 0
	}
	if r > bw {
		r = bw
	}
	if b > bh {
		b = bh
	}
	w, h := r-l, b-t
	if w < 16 || h < 16 {
		return nil, 0, 0
	}
	crop := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			si := img.PixOffset(l+x, t+y)
			di := crop.PixOffset(x, y)
			copy(crop.Pix[di:di+4], img.Pix[si:si+4])
		}
	}
	return crop, l, t
}

// parseMaskFor runs BiSeNet on the face region. Returns nil when parsing is
// unavailable so callers can silently skip the effect.
func parseMaskFor(img *image.NRGBA, face faceHit) *parseMask {
	crop, ox, oy := cropForParse(img, face, 0.32, 0.55, 0.32, 0.30)
	if crop == nil {
		return nil
	}
	labels, err := runFaceParse(crop)
	if err != nil || len(labels) == 0 {
		return nil
	}
	return &parseMask{
		labels: labels,
		side:   parseSize,
		ox:     ox,
		oy:     oy,
		cw:     crop.Bounds().Dx(),
		ch:     crop.Bounds().Dy(),
	}
}

// has reports whether the full-image pixel (x,y) belongs to any class.
func (m *parseMask) has(x, y int, classes ...uint8) bool {
	if x < m.ox || y < m.oy || x >= m.ox+m.cw || y >= m.oy+m.ch {
		return false
	}
	lx := int((float64(x-m.ox) + 0.5) * float64(m.side) / float64(m.cw))
	ly := int((float64(y-m.oy) + 0.5) * float64(m.side) / float64(m.ch))
	if lx < 0 || lx >= m.side || ly < 0 || ly >= m.side {
		return false
	}
	label := m.labels[ly*m.side+lx]
	for _, c := range classes {
		if label == c {
			return true
		}
	}
	return false
}

// coverage returns the fraction of a (2r+1)^2 neighbourhood belonging to the
// given classes — a cheap antialias / feathering weight for the effect.
func (m *parseMask) coverage(x, y, r int, classes ...uint8) float64 {
	total, hit := 0, 0
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			total++
			if m.has(x+dx, y+dy, classes...) {
				hit++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hit) / float64(total)
}

// applyBeautyExtras runs all makeup / hair effects on the cutout in place.
// It is called right after applyBeauty so the effects sit on top of skin
// brightening and are not washed out by later composition.
func applyBeautyExtras(cut *image.NRGBA, face faceHit, p GenerateParams) {
	if cut == nil {
		return
	}
	if !p.EnableMakeup && !p.RefineBrow && !p.RefineHair {
		return
	}
	m := parseMaskFor(cut, face)
	if m == nil {
		return
	}
	if p.EnableMakeup && p.LipStrength > 0 {
		tintLips(cut, m, p.LipStrength)
	}
	if p.RefineBrow && p.BrowFill > 0 {
		fillBrows(cut, m, p.BrowFill)
	}
	if p.RefineHair {
		if p.HairColorUniform > 0 || p.HairlineRepair > 0 {
			avgR, avgG, avgB := hairAverage(cut, m)
			if p.HairColorUniform > 0 {
				uniformHair(cut, m, p.HairColorUniform, avgR, avgG, avgB)
			}
			if p.HairlineRepair > 0 {
				repairHairline(cut, m, p.HairlineRepair, avgR, avgG, avgB)
			}
		}
	}
}

// tintLips warms the ULip / LLip regions toward a natural rose tone while
// preserving the original shading. coverage() feathers the boundary.
func tintLips(img *image.NRGBA, m *parseMask, strength float64) {
	s := clampFloat(strength, 0, 0.25) * 2.2 // 0.12 -> 0.26 peak tint
	if s <= 0 {
		return
	}
	for y := m.oy; y < m.oy+m.ch; y++ {
		for x := m.ox; x < m.ox+m.cw; x++ {
			cover := m.coverage(x, y, 1, parseULip, parseLLip)
			if cover <= 0 {
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] < 8 {
				continue
			}
			r, g, b := float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])
			lum := 0.299*r + 0.587*g + 0.114*b
			// Scale target tones by the pixel's own luminance so lip shading
			// survives; clamp so very dark / bright lips stay natural.
			f := clampFloat(lum/150, 0.55, 1.55)
			k := s * cover
			tr, tg, tb := 188*f, 92*f, 104*f
			img.Pix[i] = uint8(clampFloat(r+(tr-r)*k, 0, 255))
			img.Pix[i+1] = uint8(clampFloat(g+(tg-g)*k, 0, 255))
			img.Pix[i+2] = uint8(clampFloat(b+(tb-b)*k, 0, 255))
		}
	}
}

// fillBrows darkens and slightly fattens the brow region. The 2-pixel
// coverage radius "completes" sparse brow tails (眉尾补全).
func fillBrows(img *image.NRGBA, m *parseMask, strength float64) {
	s := clampFloat(strength, 0, 0.3) * 1.6
	if s <= 0 {
		return
	}
	for y := m.oy; y < m.oy+m.ch; y++ {
		for x := m.ox; x < m.ox+m.cw; x++ {
			cover := m.coverage(x, y, 2, parseLBrow, parseRBrow)
			if cover <= 0 {
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] < 8 {
				continue
			}
			r, g, b := float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])
			lum := 0.299*r + 0.587*g + 0.114*b
			f := clampFloat(lum/120, 0.5, 1.7)
			k := s * cover
			tr, tg, tb := 62*f, 44*f, 34*f
			img.Pix[i] = uint8(clampFloat(r+(tr-r)*k, 0, 255))
			img.Pix[i+1] = uint8(clampFloat(g+(tg-g)*k, 0, 255))
			img.Pix[i+2] = uint8(clampFloat(b+(tb-b)*k, 0, 255))
		}
	}
}

// hairAverage returns the mean RGB of the hair region; used as the target
// tone for both color unification and hairline gap filling.
func hairAverage(img *image.NRGBA, m *parseMask) (float64, float64, float64) {
	var sr, sg, sb float64
	n := 0
	for y := m.oy; y < m.oy+m.ch; y++ {
		for x := m.ox; x < m.ox+m.cw; x++ {
			if !m.has(x, y, parseHair) {
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] < 8 {
				continue
			}
			sr += float64(img.Pix[i])
			sg += float64(img.Pix[i+1])
			sb += float64(img.Pix[i+2])
			n++
		}
	}
	if n == 0 {
		return 70, 55, 48
	}
	return sr / float64(n), sg / float64(n), sb / float64(n)
}

// uniformHair pulls every hair pixel toward the region's mean color,
// reducing stray color casts (发色统一).
func uniformHair(img *image.NRGBA, m *parseMask, strength, ar, ag, ab float64) {
	s := clampFloat(strength, 0, 0.35) * 1.5
	if s <= 0 {
		return
	}
	for y := m.oy; y < m.oy+m.ch; y++ {
		for x := m.ox; x < m.ox+m.cw; x++ {
			cover := m.coverage(x, y, 1, parseHair)
			if cover <= 0 {
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] < 8 {
				continue
			}
			k := s * cover
			img.Pix[i] = uint8(clampFloat(float64(img.Pix[i])+(ar-float64(img.Pix[i]))*k, 0, 255))
			img.Pix[i+1] = uint8(clampFloat(float64(img.Pix[i+1])+(ag-float64(img.Pix[i+1]))*k, 0, 255))
			img.Pix[i+2] = uint8(clampFloat(float64(img.Pix[i+2])+(ab-float64(img.Pix[i+2]))*k, 0, 255))
		}
	}
}

// repairHairline fills small skin-colored gaps inside the hair region with
// the average hair tone (发际线修补). Only pixels surrounded by hair are
// touched, so the forehead is never painted over.
func repairHairline(img *image.NRGBA, m *parseMask, strength, ar, ag, ab float64) {
	s := clampFloat(strength, 0, 0.3) * 2.2
	if s <= 0 {
		return
	}
	for y := m.oy; y < m.oy+m.ch; y++ {
		for x := m.ox; x < m.ox+m.cw; x++ {
			if m.has(x, y, parseHair) {
				continue
			}
			cover := m.coverage(x, y, 2, parseHair)
			if cover < 0.55 { // only enclosed gaps, not the open forehead
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] < 8 {
				continue
			}
			k := s * (cover - 0.55) / 0.45
			img.Pix[i] = uint8(clampFloat(float64(img.Pix[i])+(ar-float64(img.Pix[i]))*k, 0, 255))
			img.Pix[i+1] = uint8(clampFloat(float64(img.Pix[i+1])+(ag-float64(img.Pix[i+1]))*k, 0, 255))
			img.Pix[i+2] = uint8(clampFloat(float64(img.Pix[i+2])+(ab-float64(img.Pix[i+2]))*k, 0, 255))
		}
	}
}
