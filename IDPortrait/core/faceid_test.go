package core

import (
	"image"
	"math"
	"testing"
)

func TestArcfaceLandmarks(t *testing.T) {
	// YuNet kps and the ArcFace template pair one-to-one by image position:
	// image-left eye, image-right eye, nose, image-left mouth, image-right
	// mouth. The conversion must keep the order.
	kps := [10]float64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19}
	got := arcfaceLandmarks(kps)
	want := [5][2]float64{
		{10, 11},
		{12, 13},
		{14, 15},
		{16, 17},
		{18, 19},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("point %d: got %v want %v", i, got[i], want[i])
		}
	}
}

func TestEstimateSimilarityIdentity(t *testing.T) {
	src := [][2]float64{{0, 0}, {10, 0}, {10, 10}, {0, 10}, {5, 5}}
	a, b, tx, ty := estimateSimilarity(src, src)
	if math.Abs(a-1) > 1e-9 || math.Abs(b) > 1e-9 || math.Abs(tx) > 1e-9 || math.Abs(ty) > 1e-9 {
		t.Fatalf("identity transform: a=%v b=%v tx=%v ty=%v", a, b, tx, ty)
	}
}

func TestEstimateSimilarityScaleRotateTranslate(t *testing.T) {
	// Build a rotated+scaled+translated target from a square.
	src := [][2]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}, {0.5, 0.5}}
	theta := math.Pi / 6
	s := 3.0
	// x' = s*cos*x - s*sin*y + 2 ; y' = s*sin*x + s*cos*y + -1
	dst := make([][2]float64, len(src))
	for i, p := range src {
		dst[i] = [2]float64{
			s*math.Cos(theta)*p[0] - s*math.Sin(theta)*p[1] + 2,
			s*math.Sin(theta)*p[0] + s*math.Cos(theta)*p[1] - 1,
		}
	}
	a, b, tx, ty := estimateSimilarity(src, dst)
	// a = s*cos, b = s*sin
	if math.Abs(a-s*math.Cos(theta)) > 1e-9 || math.Abs(b-s*math.Sin(theta)) > 1e-9 {
		t.Fatalf("rotation-scale: a=%v b=%v", a, b)
	}
	if math.Abs(tx-2) > 1e-9 || math.Abs(ty+1) > 1e-9 {
		t.Fatalf("translation: tx=%v ty=%v", tx, ty)
	}
	// Round trip: mapping each src point should land on dst.
	for i, p := range src {
		mx := a*p[0] - b*p[1] + tx
		my := b*p[0] + a*p[1] + ty
		if math.Abs(mx-dst[i][0]) > 1e-9 || math.Abs(my-dst[i][1]) > 1e-9 {
			t.Fatalf("point %d mapped to (%v,%v) want %v", i, mx, my, dst[i])
		}
	}
}

func TestEstimateSimilarityLeastSquares(t *testing.T) {
	// Overdetermined noisy problem; exact least-squares solution computed by
	// hand: a=1, b=0.3, tx=1, ty=2.
	src := [][2]float64{{0, 0}, {1, 0}, {2, 0}, {3, 0}, {4, 0}}
	dst := [][2]float64{{1, 2}, {2, 2}, {3, 3}, {4, 3}, {5, 3}}
	a, b, tx, ty := estimateSimilarity(src, dst)
	if math.Abs(a-1) > 1e-9 || math.Abs(b-0.3) > 1e-9 {
		t.Fatalf("least squares scale: a=%v b=%v (want 1, 0.3)", a, b)
	}
	if math.Abs(tx-1) > 1e-9 || math.Abs(ty-2) > 1e-9 {
		t.Fatalf("least squares translation: tx=%v ty=%v (want 1, 2)", tx, ty)
	}
}

func TestCosineSimilarity(t *testing.T) {
	// Normalized orthogonal vectors score 0; identical vectors score 1.
	a := []float64{1, 0}
	b := []float64{0, 1}
	if s := cosineSimilarity(a, b); math.Abs(s) > 1e-12 {
		t.Fatalf("orthogonal: %v", s)
	}
	if s := cosineSimilarity(a, a); math.Abs(s-1) > 1e-12 {
		t.Fatalf("identical: %v", s)
	}
	// Opposite vectors score -1.
	c := []float64{-1, 0}
	if s := cosineSimilarity(a, c); math.Abs(s+1) > 1e-12 {
		t.Fatalf("opposite: %v", s)
	}
	// Length mismatch uses the shorter prefix.
	d := []float64{1, 0, 999}
	if s := cosineSimilarity(a, d); math.Abs(s-1) > 1e-12 {
		t.Fatalf("prefix: %v", s)
	}
}

func TestWarpAligned(t *testing.T) {
	// A 112x112 gray image with a white square at the face center: aligned
	// output must be opaque and 112x112.
	img := image.NewNRGBA(image.Rect(0, 0, 200, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			i := img.PixOffset(x, y)
			v := uint8(60)
			if 60 <= x && x < 140 && 60 <= y && y < 140 {
				v = 240
			}
			img.Pix[i] = v
			img.Pix[i+1] = v
			img.Pix[i+2] = v
			img.Pix[i+3] = 255
		}
	}
	// Place landmarks so the template maps near the image center.
	kps := [10]float64{80, 90, 120, 90, 100, 110, 86, 130, 114, 130}
	out := warpAligned(img, kps, 112, 112)
	if got := out.Bounds().Dx(); got != 112 {
		t.Fatalf("width %d", got)
	}
	if got := out.Bounds().Dy(); got != 112 {
		t.Fatalf("height %d", got)
	}
	// Eyes in the template sit around y=51; that region should be white
	// (inside the source square).
	i := out.PixOffset(38, 51)
	if out.Pix[i] < 200 {
		t.Fatalf("eye region too dark: %v", out.Pix[i])
	}
	// All pixels opaque.
	for y := 0; y < 112; y += 16 {
		for x := 0; x < 112; x += 16 {
			i := out.PixOffset(x, y)
			if out.Pix[i+3] != 255 {
				t.Fatalf("alpha at (%d,%d): %v", x, y, out.Pix[i+3])
			}
		}
	}
}

func TestTensorSpatialAndLastStaticDim(t *testing.T) {
	w, h := tensorSpatial([]int64{1, 3, 112, 112}, 64)
	if w != 112 || h != 112 {
		t.Fatalf("static dims: w=%d h=%d", w, h)
	}
	w, h = tensorSpatial([]int64{1, 3, -1, -1}, 64)
	if w != 64 || h != 64 {
		t.Fatalf("dynamic dims fallback: w=%d h=%d", w, h)
	}
	w, h = tensorSpatial(nil, 64)
	if w != 64 || h != 64 {
		t.Fatalf("nil dims fallback: w=%d h=%d", w, h)
	}
	if d := lastStaticDim([]int64{1, 512}, 128); d != 512 {
		t.Fatalf("static dim: %d", d)
	}
	if d := lastStaticDim([]int64{-1, 512}, 128); d != 512 {
		t.Fatalf("dynamic batch: %d", d)
	}
	if d := lastStaticDim([]int64{-1, -1}, 128); d != 128 {
		t.Fatalf("all dynamic fallback: %d", d)
	}
}

func TestArcfaceModelPath(t *testing.T) {
	// Model file presence only (no ONNX runtime init here).
	root, err := runtimeRoot()
	if err != nil {
		t.Skipf("runtime root unavailable: %v", err)
	}
	if _, err := arcfaceModelPath(root); err != nil {
		t.Skipf("arcface weights not present: %v", err)
	}
}

func TestVerifyFaceIdentityUnavailableWithoutWeights(t *testing.T) {
	// When ArcFace cannot load (e.g. weights removed on this machine),
	// verification must degrade to nil rather than fail the job.
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	f, err := faceid()
	if err != nil {
		if sim := verifyFaceIdentity(img, faceHit{}, img); sim != nil {
			t.Fatalf("expected nil similarity when embedder unavailable, got %v", *sim)
		}
		return
	}
	_ = f // weights present; inference path is covered by integration runs
}

func TestWarpAlignedLandmarkPlacement(t *testing.T) {
	// When the source landmarks already sit exactly on the (scaled) template
	// positions, the warp is the identity: each template point must sample
	// its exact source pixel.
	img := image.NewNRGBA(image.Rect(0, 0, 112, 112))
	for y := 0; y < 112; y++ {
		for x := 0; x < 112; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8(x)
			img.Pix[i+1] = uint8(y)
			img.Pix[i+2] = 0
			img.Pix[i+3] = 255
		}
	}
	var kps [10]float64
	for i, p := range arcfaceTemplate {
		kps[2*i] = p[0]
		kps[2*i+1] = p[1]
	}
	out := warpAligned(img, kps, 112, 112)
	for _, p := range arcfaceTemplate {
		x, y := int(math.Round(p[0])), int(math.Round(p[1]))
		i := out.PixOffset(x, y)
		if int(out.Pix[i]) != x || int(out.Pix[i+1]) != y {
			t.Fatalf("template point (%d,%d) sampled (%d,%d)", x, y, out.Pix[i], out.Pix[i+1])
		}
	}
}

func loadTestFace(t *testing.T, path string) (*image.NRGBA, faceHit) {
	t.Helper()
	// Work both under `go test` (cwd = core/) and a directly-run binary
	// (cwd = module root).
	var raw image.Image
	var err error
	for _, p := range []string{path, "core/" + path} {
		raw, _, err = loadImageFile(p)
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Skipf("load %s: %v", path, err)
	}
	img := toNRGBA(downscale(raw, 1600))
	faces, err := detectFaces(img)
	if err != nil {
		t.Skipf("detect: %v", err)
	}
	if len(faces) != 1 {
		t.Skipf("expected one face in %s, got %d", path, len(faces))
	}
	return img, faces[0]
}

// TestFaceIdentityIntegration runs the real ONNX stack: same photo after a
// rescale (simulating the generate pipeline) must stay similar, while two
// different people must score clearly lower.
func TestFaceIdentityIntegration(t *testing.T) {
	root, err := runtimeRoot()
	if err != nil {
		t.Skipf("runtime root unavailable: %v", err)
	}
	if _, err := arcfaceModelPath(root); err != nil {
		t.Skipf("arcface weights missing: %v", err)
	}

	imgA, faceA := loadTestFace(t, "testdata/high_bun_no_hat.png")
	// Simulated pipeline output: rescaled image, face re-detected on it.
	w, h := imgA.Bounds().Dx(), imgA.Bounds().Dy()
	resized := resizeNRGBA(imgA, w*9/10, h*9/10)
	sim := verifyFaceIdentity(imgA, faceA, resized)
	if sim == nil {
		t.Fatal("verification unavailable: got nil similarity")
	}
	t.Logf("same person rescaled similarity: %.3f", *sim)
	if *sim < 0.5 {
		t.Fatalf("same-person similarity too low: %.3f", *sim)
	}

	imgB, faceB := loadTestFace(t, "testdata/shoulder_twist.png")
	f, err := faceid()
	if err != nil {
		t.Skipf("embedder unavailable: %v", err)
	}
	embA, err := f.embed(imgA, faceA)
	if err != nil {
		t.Fatal(err)
	}
	embB, err := f.embed(imgB, faceB)
	if err != nil {
		t.Fatal(err)
	}
	cross := cosineSimilarity(embA, embB)
	t.Logf("cross-person similarity: %.3f", cross)
	if cross > *sim {
		t.Fatalf("cross-person similarity (%.3f) should be below same-person (%.3f)", cross, *sim)
	}
}
