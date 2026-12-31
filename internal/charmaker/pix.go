package charmaker

import (
	"bytes"
	"image"
	"image/draw"
	_ "image/gif"  // 主人给的参考图
	_ "image/jpeg" // 主人给的参考图
	"image/png"
	"math"
	"slices"

	"github.com/gen2brain/webp"
	xdraw "golang.org/x/image/draw"
	xwebp "golang.org/x/image/webp"
)

// box 是像素矩形，右下不含。
type box struct{ x0, y0, x1, y1 int }

func (b box) empty() bool { return b.x1 <= b.x0 || b.y1 <= b.y0 }
func (b box) w() int      { return b.x1 - b.x0 }
func (b box) h() int      { return b.y1 - b.y0 }

// mask 是和图层一样大的一张选区，0 到 1。
type mask struct {
	w, h int
	v    []float32
}

func newMask(w, h int) *mask { return &mask{w: w, h: h, v: make([]float32, w*h)} }

// bits 是和图层一样大的一张是非图。
type bits struct {
	w, h int
	v    []bool
}

func newBits(w, h int) *bits { return &bits{w: w, h: h, v: make([]bool, w*h)} }

func (m *bits) count() int {
	n := 0
	for _, b := range m.v {
		if b {
			n++
		}
	}
	return n
}

// countIn 数矩形里为真的点。
func (m *bits) countIn(b box) int {
	n := 0
	for y := max(b.y0, 0); y < min(b.y1, m.h); y++ {
		for x := max(b.x0, 0); x < min(b.x1, m.w); x++ {
			if m.v[y*m.w+x] {
				n++
			}
		}
	}
	return n
}

// bounds 是为真的点的外框；一行或一列不超过 stray 个点时不算，免得被散点撑大。
func (m *bits) bounds(stray int) box {
	rows, cols := make([]int, m.h), make([]int, m.w)
	for y := range m.h {
		for x := range m.w {
			if m.v[y*m.w+x] {
				rows[y]++
				cols[x]++
			}
		}
	}
	var b box
	b.y0, b.y1 = span(rows, stray)
	b.x0, b.x1 = span(cols, stray)
	if b.empty() {
		return box{}
	}
	return b
}

func span(n []int, stray int) (lo, hi int) {
	lo = -1
	for i, c := range n {
		if c > stray {
			if lo < 0 {
				lo = i
			}
			hi = i + 1
		}
	}
	return max(lo, 0), hi
}

// spread 数每个点周围边长 2r+1 的方块里有几个真、方块有多大（出界的不算）。
func (m *bits) spread(r int) func(x, y int) (hit, size int) {
	sum := make([]int32, (m.w+1)*(m.h+1))
	for y := range m.h {
		var row int32
		for x := range m.w {
			if m.v[y*m.w+x] {
				row++
			}
			sum[(y+1)*(m.w+1)+x+1] = sum[y*(m.w+1)+x+1] + row
		}
	}
	return func(x, y int) (int, int) {
		x0, y0, x1, y1 := max(x-r, 0), max(y-r, 0), min(x+r+1, m.w), min(y+r+1, m.h)
		s := sum[y1*(m.w+1)+x1] - sum[y0*(m.w+1)+x1] - sum[y1*(m.w+1)+x0] + sum[y0*(m.w+1)+x0]
		return int(s), (x1 - x0) * (y1 - y0)
	}
}

// shrink 只留周围 r 点以内全为真的点，grow 相反。
func (m *bits) shrink(r int) *bits {
	at, out := m.spread(r), newBits(m.w, m.h)
	for y := range m.h {
		for x := range m.w {
			hit, size := at(x, y)
			out.v[y*m.w+x] = hit == size
		}
	}
	return out
}

func (m *bits) grow(r int) *bits {
	at, out := m.spread(r), newBits(m.w, m.h)
	for y := range m.h {
		for x := range m.w {
			hit, _ := at(x, y)
			out.v[y*m.w+x] = hit > 0
		}
	}
	return out
}

// blob 是连在一起的一块。
type blob struct {
	pts    []int32
	bounds box
}

// blobs 找出每一块（上下左右相连）。
func (m *bits) blobs() []blob {
	var out []blob
	seen := make([]bool, len(m.v))
	for i := range m.v {
		if !m.v[i] || seen[i] {
			continue
		}
		seen[i] = true
		b := blob{pts: []int32{int32(i)}, bounds: box{m.w, m.h, 0, 0}}
		for k := 0; k < len(b.pts); k++ {
			p := int(b.pts[k])
			x, y := p%m.w, p/m.w
			b.bounds = box{min(b.bounds.x0, x), min(b.bounds.y0, y), max(b.bounds.x1, x+1), max(b.bounds.y1, y+1)}
			for _, q := range [4][2]int{{x - 1, y}, {x + 1, y}, {x, y - 1}, {x, y + 1}} {
				if q[0] < 0 || q[1] < 0 || q[0] >= m.w || q[1] >= m.h {
					continue
				}
				if j := q[1]*m.w + q[0]; m.v[j] && !seen[j] {
					seen[j] = true
					b.pts = append(b.pts, int32(j))
				}
			}
		}
		out = append(out, b)
	}
	return out
}

// largest 只留最大的一块。
func (m *bits) largest() *bits {
	var best blob
	for _, b := range m.blobs() {
		if len(b.pts) > len(best.pts) {
			best = b
		}
	}
	out := newBits(m.w, m.h)
	for _, p := range best.pts {
		out.v[p] = true
	}
	return out
}

// touching 只留碰得到 other 的块。
func (m *bits) touching(other *mask) *bits {
	out := newBits(m.w, m.h)
	for _, b := range m.blobs() {
		if slices.ContainsFunc(b.pts, func(p int32) bool { return other.v[p] > 0 }) {
			for _, p := range b.pts {
				out.v[p] = true
			}
		}
	}
	return out
}

// soft 把是非图的边缘糊开一点。
func (m *bits) soft(sigma float64) *mask {
	out := newMask(m.w, m.h)
	for i, b := range m.v {
		if b {
			out.v[i] = 1
		}
	}
	return out.blur(sigma)
}

// blur 是高斯模糊。
func (m *mask) blur(sigma float64) *mask {
	r := int(math.Ceil(sigma * 3))
	k := make([]float32, 2*r+1)
	var sum float32
	for i := range k {
		d := float64(i - r)
		k[i] = float32(math.Exp(-d * d / (2 * sigma * sigma)))
		sum += k[i]
	}
	for i := range k {
		k[i] /= sum
	}
	mid, out := newMask(m.w, m.h), newMask(m.w, m.h)
	for y := range m.h {
		for x := range m.w {
			var v float32
			for i, f := range k {
				v += f * m.v[y*m.w+min(max(x+i-r, 0), m.w-1)]
			}
			mid.v[y*m.w+x] = v
		}
	}
	for y := range m.h {
		for i, f := range k {
			src := mid.v[min(max(y+i-r, 0), m.h-1)*m.w:][:m.w]
			dst := out.v[y*m.w:][:m.w]
			for x := range dst {
				dst[x] += f * src[x]
			}
		}
	}
	return out
}

// boxMean 是边长 2r+1 的均值模糊，边缘按最外一点延伸。
func (m *mask) boxMean(r int) *mask {
	mid, out := newMask(m.w, m.h), newMask(m.w, m.h)
	n := float64(2*r + 1)
	for y := range m.h {
		row := m.v[y*m.w:][:m.w]
		sum := float64(row[0]) * float64(r)
		for i := 0; i <= r; i++ {
			sum += float64(row[min(i, m.w-1)])
		}
		for x := range m.w {
			mid.v[y*m.w+x] = float32(sum / n)
			sum += float64(row[min(x+r+1, m.w-1)]) - float64(row[max(x-r, 0)])
		}
	}
	sums := make([]float64, m.w)
	row := func(y int) []float32 { return mid.v[min(max(y, 0), m.h-1)*m.w:][:m.w] }
	for i := -r; i <= r; i++ {
		for x, v := range row(i) {
			sums[x] += float64(v)
		}
	}
	for y := range m.h {
		dst, in, gone := out.v[y*m.w:][:m.w], row(y+r+1), row(y-r)
		for x := range dst {
			dst[x] = float32(sums[x] / n)
			sums[x] += float64(in[x]) - float64(gone[x])
		}
	}
	return out
}

// solid 是不透明度超过 t 的地方。
func solid(im *image.NRGBA, t uint8) *bits {
	out := newBits(im.Rect.Dx(), im.Rect.Dy())
	for i := range out.v {
		out.v[i] = im.Pix[i*4+3] > t
	}
	return out
}

func clone(im *image.NRGBA) *image.NRGBA {
	return &image.NRGBA{Pix: bytes.Clone(im.Pix), Stride: im.Stride, Rect: im.Rect}
}

// toNRGBA 把任意图片换成左上角在原点、行距紧凑的 NRGBA。
func toNRGBA(im image.Image) *image.NRGBA {
	b := im.Bounds()
	if n, ok := im.(*image.NRGBA); ok && b.Min == (image.Point{}) && n.Stride == b.Dx()*4 {
		return n
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, im, b.Min, draw.Src)
	return out
}

// crop 取出一块；出界的地方透明。
func crop(im *image.NRGBA, b box) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, b.w(), b.h()))
	draw.Draw(out, out.Rect, im, image.Pt(b.x0, b.y0), draw.Src)
	return out
}

// resize 缩放；按预乘后的颜色算，透明处的底色不会渗进边缘。
func resize(im *image.NRGBA, w, h int) *image.NRGBA {
	mid := image.NewRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
	xdraw.CatmullRom.Scale(mid, mid.Rect, im, im.Rect, xdraw.Src, nil)
	return toNRGBA(mid)
}

// decode 读一张图。WebP 点名用 x/image 的解码器：编码库自带的那个也登记在 image 里，会把无损的图转成 YCbCr，颜色就变了。
func decode(data []byte) (*image.NRGBA, error) {
	im, err := xwebp.Decode(bytes.NewReader(data))
	if err != nil {
		var format string
		if im, format, err = image.Decode(bytes.NewReader(data)); err != nil {
			return nil, err
		}
		if format != "webp" {
			return toNRGBA(im), nil // JPEG 也会解成 YCbCr，但用的是全范围
		}
	}
	switch src := im.(type) {
	case *image.YCbCr:
		return vp8Pixels(src, nil, 0), nil
	case *image.NYCbCrA:
		return vp8Pixels(&src.YCbCr, src.A, src.AStride), nil
	default:
		return toNRGBA(im), nil
	}
}

// vp8Pixels 把有损 WebP 的 BT.601 有限范围转成 RGB。直接用 image/draw 会把
// 16–235 当成 0–255，黑变灰、白变暗。定点系数及舍入与 libwebp 的 src/dsp/yuv.h 一致。
func vp8Pixels(src *image.YCbCr, alpha []byte, alphaStride int) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	clip := func(v int) byte { return byte(min(255, max(0, v>>6))) }
	// 4:2:0 色度样本位于每个 2×2 块的中心。两个方向分别按近 3 远 1 插值，
	// 画面边缘重复最近的样本，不读解码器补齐到宏块大小的边。
	neighbour := func(i, size int) int {
		if i%2 == 0 {
			return max(0, i/2-1)
		}
		return min((size-1)/2, i/2+1)
	}
	for y := range h {
		row, next := y/2*src.CStride, neighbour(y, h)*src.CStride
		for x := range w {
			col, other := x/2, neighbour(x, w)
			chroma := func(p []byte) int {
				return (9*int(p[row+col]) + 3*int(p[row+other]) + 3*int(p[next+col]) + int(p[next+other]) + 8) >> 4
			}
			u, v := chroma(src.Cb), chroma(src.Cr)
			l := int(src.Y[y*src.YStride+x]) * 19077 >> 8
			dst := out.Pix[y*out.Stride+x*4:][:4]
			dst[0] = clip(l + (26149 * v >> 8) - 14234)
			dst[1] = clip(l - (6419 * u >> 8) - (13320 * v >> 8) + 8708)
			dst[2] = clip(l + (33050 * u >> 8) - 17685)
			dst[3] = 255
			if alpha != nil {
				dst[3] = alpha[y*alphaStride+x]
			}
		}
	}
	return out
}

// lossless 是存原图用的无损 WebP；看不见的点清成零，压得更小。
func lossless(im *image.NRGBA) ([]byte, error) {
	im = clone(im)
	for i := 0; i < len(im.Pix); i += 4 {
		if im.Pix[i+3] == 0 {
			im.Pix[i], im.Pix[i+1], im.Pix[i+2] = 0, 0, 0
		}
	}
	var b bytes.Buffer
	err := webp.Encode(&b, im, webp.Options{Lossless: true, Method: 4})
	return b.Bytes(), err
}

// lossy 是成品里的图。
func lossy(im *image.NRGBA) ([]byte, error) {
	var b bytes.Buffer
	err := webp.Encode(&b, im, webp.Options{Quality: 88, Method: 4})
	return b.Bytes(), err
}

func encodePNG(im *image.NRGBA) ([]byte, error) {
	var b bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, im)
	return b.Bytes(), err
}
