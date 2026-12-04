package core

import (
	"fmt"
	"image"
	"math"
	"path/filepath"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

// Face identity verification: after the beauty pipeline, matting and
// composition, re-extract a face embedding (ArcFace) from the generated ID
// photo and compare it with the source photo's embedding. This validates the
// README promise: "生成证件照后，和原图做人脸特征比对，校验美颜没有大幅度改变人脸".
//
// Verification is best-effort: when the ArcFace weights are missing, or no
// face can be re-detected on the output, verification is skipped and the
// similarity is reported as nil ("unchecked") instead of failing the job.

const (
	// arcfaceRejectSim is the cosine-similarity floor below which the beauty
	// pipeline is considered to have substantially altered the face.
	// Same-person re-embeddings of the same photo score well above 0.6;
	// different people typically score below 0.3.
	arcfaceRejectSim = 0.35
)

// arcfaceTemplate is the canonical 112x112 five-point layout used by ArcFace
// alignment: left eye, right eye, nose, left mouth corner, right mouth corner.
var arcfaceTemplate = [5][2]float64{
	{38.2946, 51.6963},
	{73.5318, 51.5014},
	{56.0252, 71.7366},
	{41.5493, 92.3655},
	{70.7299, 92.2041},
}

// arcfaceLandmarks converts YuNet keypoints to the ArcFace template point
// order. Both YuNet (kps[0] = subject's right eye, which sits image-left)
// and the ArcFace reference layout are ordered image-left eye, image-right
// eye, nose, image-left mouth corner, image-right mouth corner, so the
// points pair one-to-one without reordering.
func arcfaceLandmarks(kps [10]float64) [5][2]float64 {
	return [5][2]float64{
		{kps[0], kps[1]},
		{kps[2], kps[3]},
		{kps[4], kps[5]},
		{kps[6], kps[7]},
		{kps[8], kps[9]},
	}
}

type faceEmbedder struct {
	mu   sync.Mutex
	sess *ort.AdvancedSession
	in   *ort.Tensor[float32]
	out  *ort.Tensor[float32]
	dim  int
	inW  int
	inH  int
}

var (
	faceidMu      sync.Mutex
	faceidInst    *faceEmbedder
	faceidTried   bool
	faceidMissing error
)

// arcfaceCandidates lists acceptable weight filenames, in priority order.
func arcfaceCandidates() []string {
	return []string{
		"w600k_r50.onnx",         // insightface buffalo_l recognizer
		"arcface_w600k_r50.onnx", // renamed variant
		"arcface.onnx",           // generic arcface export
	}
}

func arcfaceModelPath(root string) (string, error) {
	for _, name := range arcfaceCandidates() {
		p := filepath.Join(root, "models", name)
		if fileExists(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 ArcFace 模型（可选，缺失时跳过人脸一致性校验）")
}

// faceid lazily loads the shared ArcFace session. It never returns a fatal
// error for a missing model: callers treat any error as "skip verification".
func faceid() (*faceEmbedder, error) {
	faceidMu.Lock()
	defer faceidMu.Unlock()
	if faceidTried {
		if faceidInst == nil {
			return nil, faceidMissing
		}
		return faceidInst, nil
	}
	faceidTried = true

	root, err := runtimeRoot()
	if err != nil {
		faceidMissing = err
		return nil, err
	}
	prepareRuntimeDir(root)
	if err := initONNX(filepath.Join(root, "onnxruntime.dll")); err != nil {
		faceidMissing = err
		return nil, err
	}
	path, err := arcfaceModelPath(root)
	if err != nil {
		faceidMissing = err
		return nil, err
	}

	inputs, outputs, err := ort.GetInputOutputInfo(path)
	if err != nil {
		faceidMissing = fmt.Errorf("读取 ArcFace 元数据失败: %w", err)
		return nil, faceidMissing
	}
	if len(inputs) == 0 || len(outputs) == 0 {
		faceidMissing = fmt.Errorf("ArcFace 模型缺少输入或输出")
		return nil, faceidMissing
	}
	inName, outName := inputs[0].Name, outputs[0].Name
	inW, inH := tensorSpatial(inputs[0].Dimensions, 112)
	dim := lastStaticDim(outputs[0].Dimensions, 512)

	in, err := ort.NewEmptyTensor[float32](ort.NewShape(1, 3, int64(inH), int64(inW)))
	if err != nil {
		faceidMissing = fmt.Errorf("arcface input: %w", err)
		return nil, faceidMissing
	}
	out, err := ort.NewEmptyTensor[float32](ort.NewShape(1, int64(dim)))
	if err != nil {
		in.Destroy()
		faceidMissing = fmt.Errorf("arcface output: %w", err)
		return nil, faceidMissing
	}
	sess, err := ort.NewAdvancedSession(
		path,
		[]string{inName},
		[]string{outName},
		[]ort.Value{in},
		[]ort.Value{out},
		nil,
	)
	if err != nil {
		in.Destroy()
		out.Destroy()
		faceidMissing = fmt.Errorf("加载 ArcFace 失败: %w", err)
		return nil, faceidMissing
	}
	faceidInst = &faceEmbedder{sess: sess, in: in, out: out, dim: dim, inW: inW, inH: inH}
	return faceidInst, nil
}

// tensorSpatial returns (width, height) from trailing tensor dimensions.
func tensorSpatial(dims []int64, fallback int) (int, int) {
	n := len(dims)
	if n >= 2 {
		h, w := int(dims[n-2]), int(dims[n-1])
		if h > 0 && w > 0 {
			return w, h
		}
	}
	return fallback, fallback
}

// lastStaticDim returns the last positive dimension, else fallback.
func lastStaticDim(dims []int64, fallback int) int {
	for i := len(dims) - 1; i >= 0; i-- {
		if dims[i] > 0 {
			return int(dims[i])
		}
	}
	return fallback
}

// estimateSimilarity returns the least-squares similarity transform mapping
// src points onto dst: x' = a*x - b*y + tx, y' = b*x + a*y + ty.
func estimateSimilarity(src, dst [][2]float64) (a, b, tx, ty float64) {
	var mx, my, nx, ny float64
	for _, p := range src {
		mx += p[0]
		my += p[1]
	}
	for _, q := range dst {
		nx += q[0]
		ny += q[1]
	}
	n := float64(len(src))
	if n == 0 {
		return 1, 0, 0, 0
	}
	mx /= n
	my /= n
	nx /= n
	ny /= n
	var numA, numB, den float64
	for i, p := range src {
		px, py := p[0]-mx, p[1]-my
		qx, qy := dst[i][0]-nx, dst[i][1]-ny
		numA += px*qx + py*qy
		numB += px*qy - py*qx
		den += px*px + py*py
	}
	if den < 1e-12 {
		return 1, 0, nx - mx, ny - my
	}
	a = numA / den
	b = numB / den
	tx = nx - (a*mx - b*my)
	ty = ny - (b*mx + a*my)
	return
}

// warpAligned aligns a face onto the ArcFace template grid (w x h) using the
// YuNet five-point landmarks and a similarity transform with bilinear
// sampling. Output alpha is opaque.
func warpAligned(img *image.NRGBA, kps [10]float64, w, h int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	if img.Bounds().Dx() < 2 || img.Bounds().Dy() < 2 {
		return out
	}
	tpl := make([][2]float64, len(arcfaceTemplate))
	sx := float64(w) / 112
	sy := float64(h) / 112
	for i, p := range arcfaceTemplate {
		tpl[i] = [2]float64{p[0] * sx, p[1] * sy}
	}
	src := arcfaceLandmarks(kps)
	a, b, tx, ty := estimateSimilarity(src[:], tpl)
	det := a*a + b*b
	if det < 1e-12 {
		return out
	}
	ia, ib := a/det, b/det // inverse rotation-scale coefficients
	for y := 0; y < h; y++ {
		dyy := float64(y) - ty
		for x := 0; x < w; x++ {
			dxx := float64(x) - tx
			fx := ia*dxx + ib*dyy
			fy := -ib*dxx + ia*dyy
			r, g, bl, al := sampleNRGBA4(img, fx, fy)
			i := out.PixOffset(x, y)
			out.Pix[i] = uint8(clampFloat(float64(r), 0, 255))
			out.Pix[i+1] = uint8(clampFloat(float64(g), 0, 255))
			out.Pix[i+2] = uint8(clampFloat(float64(bl), 0, 255))
			out.Pix[i+3] = uint8(clampFloat(float64(al), 0, 255))
		}
	}
	return out
}

// embed aligns and runs ArcFace on one face, returning the L2-normalized
// embedding as float64 for downstream cosine similarity.
func (f *faceEmbedder) embed(img *image.NRGBA, face faceHit) ([]float64, error) {
	aligned := warpAligned(img, face.kps, f.inW, f.inH)
	data := f.in.GetData()
	plane := f.inW * f.inH
	for y := 0; y < f.inH; y++ {
		for x := 0; x < f.inW; x++ {
			i := aligned.PixOffset(x, y)
			j := y*f.inW + x
			data[j] = (float32(aligned.Pix[i]) - 127.5) / 127.5
			data[plane+j] = (float32(aligned.Pix[i+1]) - 127.5) / 127.5
			data[2*plane+j] = (float32(aligned.Pix[i+2]) - 127.5) / 127.5
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sess.Run(); err != nil {
		return nil, fmt.Errorf("ArcFace 推理失败: %w", err)
	}
	raw := f.out.GetData()
	vec := make([]float64, f.dim)
	var norm float64
	for i := 0; i < f.dim; i++ {
		vec[i] = float64(raw[i])
		norm += vec[i] * vec[i]
	}
	if norm > 1e-12 {
		norm = math.Sqrt(norm)
		for i := range vec {
			vec[i] /= norm
		}
	}
	return vec, nil
}

// cosineSimilarity of two (assumed normalized) embeddings.
func cosineSimilarity(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var dot float64
	for i := 0; i < n; i++ {
		dot += a[i] * b[i]
	}
	return dot
}

// verifyFaceIdentity compares the source photo's face with the face present
// in the generated ID photo. A nil result means verification was unavailable
// (ArcFace weights missing, no re-detectable face, or inference failure) and
// the job should be treated as "unchecked" rather than rejected.
func verifyFaceIdentity(src *image.NRGBA, srcFace faceHit, out *image.NRGBA) *float64 {
	f, err := faceid()
	if err != nil {
		return nil
	}
	outFaces, err := detectFaces(out)
	if err != nil || len(outFaces) != 1 {
		return nil
	}
	embA, err := f.embed(src, srcFace)
	if err != nil {
		return nil
	}
	embB, err := f.embed(out, outFaces[0])
	if err != nil {
		return nil
	}
	sim := cosineSimilarity(embA, embB)
	return &sim
}
