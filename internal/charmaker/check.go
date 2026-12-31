package charmaker

import (
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
)

// 自动检查：图层还没装就能看出来的毛病在 checkLayers，装好才看得出的在 checkBuilt。阈值按 2026-12 试做的三个角色定，
// 注释里写着正常与坏例各是多少。

// problem 是一层的毛病。Hint 接在重画的提示词后面，告诉图片模型上次错在哪。
type problem struct {
	Layer string `json:"layer"`
	Why   string `json:"why"`
	Hint  string `json:"hint"`
	// Soft 是看得出、但不值得为它打扰主人的小毛病：重画过一次还在就留着。
	Soft bool `json:"soft,omitempty"`
}

// samePose 是和定稿同一个姿势的图层：能和定稿逐点对照。
func samePose(n string) bool {
	switch n {
	case "expr-closed", "expr-happy", "expr-sad", "wave", "think", "hold", "cover", "small":
		return false
	}
	return true
}

// checkLayers 检查 names 这几层。layers 里的 body 已放回原来的大小。edited 是主人要求改过的图层，长相本就该和定稿不同。
func checkLayers(names []string, base *image.NRGBA, layers map[string]*image.NRGBA, edited []string) []problem {
	var out []problem
	bad := func(n, why, hint string) { out = append(out, problem{Layer: n, Why: why, Hint: hint}) }
	var face, eyes, arms box
	var faceDots, eyeDots, armDots int
	see := func(n string) (box, int) {
		im := layers[n]
		if im == nil {
			return box{}, 0
		}
		m := solid(im, 128)
		return m.bounds(2), m.count()
	}
	face, faceDots = see("face")
	eyes, eyeDots = see("eyewhite")
	arms, armDots = see("arms")
	var skin map[[2]int]bool
	if layers["arms"] != nil {
		skin = tones(layers["arms"])
	}
	for _, n := range names {
		im := layers[n]
		m := solid(im, 128)
		in, dots := m.bounds(2), m.count()
		share := float64(dots) / float64(len(m.v))
		switch {
		case in.empty() || share < .0006:
			bad(n, "almost empty", "The previous attempt was almost empty. The requested part must be clearly visible and complete.")
			continue
		case share > .75 && n != "small":
			bad(n, "the background was not removed", "The previous attempt kept a background. Everything outside this part must be fully transparent.")
			continue
		}
		// 四周的淡雾装包时会去掉（clean），这里只拦整层都是半透明的。正常不到 3%，见过 8.7%
		if h := haze(im); h > .15 {
			bad(n, "a pale haze around the part", "The previous attempt had a pale glow around the part. Alpha must drop straight to zero at the edge: no glow, no halo, no soft shadow.")
			continue
		}
		// 深色的睫毛、嘴角本就可能偏绿，五官不查
		if g := greenEdge(im); g > .05 && !feature(n) {
			bad(n, "green fringe along the edge", "The previous attempt had a green fringe. The edge must keep the part's own colour.")
			continue
		}
		if n == "small" {
			continue
		}
		if samePose(n) && n != "eyewhite" && n != "iris" && !slices.Contains(edited, n) {
			// 大块的正常不到 65，细小的零件（眼镜、花枝）重画后到过 166；画到别处去的在 250 以上
			limit := 220
			if n == "face" || n == "front" || n == "back" || n == "arms" {
				limit = 110
			}
			if n == "body" {
				if off := bodyOff(base, m); off > 40 {
					bad(n, "the body sits beside the chosen picture", "The torso must sit exactly under the head, as wide as in image 1.")
					continue
				}
			} else if d, ok := offColour(base, im, visible(layers, n, len(m.v))); ok && d > limit {
				bad(n, "does not match the chosen picture", "The previous attempt did not line up with image 1. Keep exactly the same place, size and colours as in image 1.")
				continue
			}
		}
		mid := (face.x0 + face.x1) / 2
		if face.empty() {
			mid = m.w / 2
		}
		l, r := m.countIn(box{0, 0, mid, m.h}), m.countIn(box{mid, 0, m.w, m.h})
		switch n {
		case "face":
			if a := float64(face.w()) / float64(max(face.h(), 1)); a < .55 || a > 1.8 {
				bad(n, "the head has the wrong proportions", "Only the head, at the same size as in image 1.")
			} else if at, ok := faceSpots(im, face, eyes); ok {
				bad(n, fmt.Sprintf("a dark mark is left on the face near %d,%d", at[0], at[1]), "The previous attempt left dark marks where the mouth or eyes were. The skin there must be perfectly plain.")
			}
		case "expr-rest", "expr-closed", "expr-happy", "expr-sad", "eyewhite", "iris":
			switch {
			case float64(min(l, r)) < .35*float64(max(l, r)):
				bad(n, "one eye is missing or much smaller", "Both eyes must be there, the same size.")
			case !face.empty() && (in.x0 < face.x0-60 || in.x1 > face.x1+60):
				bad(n, "drawn outside the face", "Only the facial features, at the same place as in image 1.")
			case float64(dots) > .45*float64(faceDots) && faceDots > 0:
				bad(n, "skin was drawn along with the features", "Only the features themselves. No skin and no face shape behind them.")
			case eyeDots > 0 && n != "iris" && n != "eyewhite" && float64(m.countIn(box{0, eyes.y0, m.w, eyes.y1})) < .1*float64(eyeDots):
				bad(n, "the eyes are at a different height", "The eyes must stay exactly where they are in image 1.")
			}
		case "arms":
			if float64(min(l, r)) < .45*float64(max(l, r)) {
				bad(n, "one arm is missing", "Both arms must be there.")
			}
		case "wave", "think", "hold", "cover":
			size := float64(dots) / float64(max(armDots, 1))
			one := n == "wave" || n == "think"
			switch {
			case one && (size < .25 || size > 1.6) || !one && (size < .5 || size > 2.6):
				bad(n, "the arms came out far too big or too small", "The arms must have the same length and thickness as in image 2.")
			case foreign(im, skin) > .18:
				// 正常 0 到 9%，坏例 24% 到 30%：爪子画成人手、多出袖子
				bad(n, "the arm changed material or gained a sleeve", "The previous attempt changed the arm. Surface, colour, sleeve and hand must be exactly those of the arms in image 2.")
			case !arms.empty() && in.y1 < arms.y0:
				bad(n, "the arm floats away from the shoulder", "The arm must start at the same shoulder as in image 2.")
			case rimLight(im) > max(rimLight(layers["arms"])+4, 5):
				// 瓷器捂脸那张：贴着轮廓一圈浅色，深色底下像光晕
				out = append(out, problem{Layer: n, Why: "a pale rim runs around the arm", Hint: "The previous attempt had a pale rim light along the outline. Shade the edge exactly like the arms in image 2.", Soft: true})
			}
		}
	}
	return out
}

// feature 报告图层是不是五官。
func feature(n string) bool {
	return strings.HasPrefix(n, "expr-") || n == "eyewhite" || n == "iris"
}

// bodyOff 是身体的左右两边比定稿的轮廓多出去多少像素。身体的花纹多半被手臂、围巾挡着，补画的部分没法逐点对照。
func bodyOff(base *image.NRGBA, body *bits) int {
	all := solid(base, 128)
	desk := all.bounds(8).y1
	row := box{0, desk - 40, body.w, desk - 4}
	side := func(m *bits) (int, int) {
		c := newBits(m.w, m.h)
		for y := max(row.y0, 0); y < min(row.y1, m.h); y++ {
			copy(c.v[y*m.w:][:m.w], m.v[y*m.w:][:m.w])
		}
		b := c.bounds(0)
		return b.x0, b.x1
	}
	x0, x1 := side(all)
	b0, b1 := side(body)
	return max(x0-b0, b1-x1)
}

// tight 裁掉四周的空白，留一圈边。
func tight(im *image.NRGBA) *image.NRGBA {
	in := solid(im, 90).bounds(0)
	if in.empty() {
		return im
	}
	return crop(im, box{in.x0 - 30, in.y0 - 30, in.x1 + 30, in.y1 + 30})
}

// haze 是几乎透明的点占画面多少。
func haze(im *image.NRGBA) float64 {
	n := 0
	for i := 3; i < len(im.Pix); i += 4 {
		if a := im.Pix[i]; a > 2 && a < 40 {
			n++
		}
	}
	return float64(n) * 4 / float64(len(im.Pix))
}

// greenEdge 是边缘里明显比里面绿的点占多少。
func greenEdge(im *image.NRGBA) float64 {
	im = tight(im)
	w, h := im.Rect.Dx(), im.Rect.Dy()
	inner := solid(im, 240).shrink(4)
	weight, sum := newMask(w, h), newMask(w, h)
	green := func(i int) float32 {
		p := im.Pix[i*4:]
		return float32(p[1]) - (float32(p[0])+float32(p[2]))/2
	}
	for i, in := range inner.v {
		if in {
			weight.v[i], sum.v[i] = 1, green(i)
		}
	}
	weight, sum = weight.boxMean(12), sum.boxMean(12)
	edge, bad := 0, 0
	for i := range inner.v {
		if im.Pix[i*4+3] > 90 && !inner.v[i] && weight.v[i] > .05 {
			edge++
			// 本身就偏绿才算：红围巾、腮红的边缘只是没那么红
			if g := green(i); g > 12 && g-sum.v[i]/weight.v[i] > 16 {
				bad++
			}
		}
	}
	return float64(bad) / float64(max(edge, 1))
}

// depths 是同姿势的图层从后到前；自己起名的部件在最前。
var depths = []string{"back", "tail", "body", "arms", "cape", "ribbon", "ears", "face", "expr-rest", "front", "glasses"}

// visible 是图层 n 在定稿里没被别的图层挡住的地方。
func visible(layers map[string]*image.NRGBA, n string, size int) []bool {
	out := make([]bool, size)
	for i := range out {
		out[i] = true
	}
	depth := func(k string) int {
		if i := slices.Index(depths, k); i >= 0 {
			return i
		}
		return len(depths)
	}
	for k, im := range layers {
		if !samePose(k) || k == "eyewhite" || k == "iris" || k == n || im == nil || depth(k) <= depth(n) {
			continue
		}
		for i := range min(size, len(im.Pix)/4) {
			if im.Pix[i*4+3] > 40 {
				out[i] = false
			}
		}
	}
	return out
}

// offColour 是图层露在外面的部分和定稿同一处颜色差的中间值；露得太少时不下结论。
func offColour(base, im *image.NRGBA, seen []bool) (int, bool) {
	var hist [766]int
	n := 0
	for i := 0; i < min(len(im.Pix), len(base.Pix)); i += 4 {
		if im.Pix[i+3] <= 128 || !seen[i/4] {
			continue
		}
		d := 255 - int(base.Pix[i+3])
		for c := range 3 {
			d += abs(int(im.Pix[i+c]) - int(base.Pix[i+c]))
		}
		hist[min(d, len(hist)-1)]++
		n++
	}
	sum := 0
	for d, k := range hist {
		if sum += k; sum*2 >= n {
			return d, n > 1500
		}
	}
	return 0, false
}

func abs(v int) int { return max(v, -v) }

// tone 是去掉明暗后的颜色。
func tone(p []uint8) [2]int {
	s := float64(int(p[0])+int(p[1])+int(p[2])) + 1
	return [2]int{int(float64(p[0]) / s * 60), int(float64(p[1]) / s * 60)}
}

// tones 是图层里常见的颜色，含相邻的一档。
func tones(im *image.NRGBA) map[[2]int]bool {
	hist, n := map[[2]int]int{}, 0
	for i := 0; i < len(im.Pix); i += 16 {
		if im.Pix[i+3] > 240 {
			hist[tone(im.Pix[i:])]++
			n++
		}
	}
	out := map[[2]int]bool{}
	for t, k := range hist {
		if k*250 > n {
			for dx := -1; dx <= 1; dx++ {
				for dy := -1; dy <= 1; dy++ {
					out[[2]int{t[0] + dx, t[1] + dy}] = true
				}
			}
		}
	}
	return out
}

// rimLight 是贴着轮廓的一圈比里面亮多少。
func rimLight(im *image.NRGBA) float64 {
	if im == nil {
		return 0
	}
	im = tight(im)
	m := solid(im, 200)
	mean := func(outer, inner int) float64 {
		a, b := m.shrink(outer), m.shrink(inner)
		sum, n := 0., 0.
		for i := range m.v {
			if a.v[i] && !b.v[i] {
				p := im.Pix[i*4:]
				sum += (float64(p[0]) + float64(p[1]) + float64(p[2])) / 3
				n++
			}
		}
		return sum / max(n, 1)
	}
	return mean(3, 7) - mean(9, 13)
}

// foreign 是图层里平时的手臂没有的颜色占多少。
func foreign(im *image.NRGBA, known map[[2]int]bool) float64 {
	n, odd := 0, 0
	for i := 0; i < len(im.Pix); i += 16 {
		if im.Pix[i+3] > 240 {
			n++
			if !known[tone(im.Pix[i:])] {
				odd++
			}
		}
	}
	return float64(odd) / float64(max(n, 1))
}

// faceSpots 找光脸上不该有的暗点：眼睛以下、下巴以上、脸的正中一窄条（两边会有胡须），比周围暗一截的小块。
// 嘴另有图层，留在脸上就会多出一张嘴。鼻子在嘴的上方，允许一块。
func faceSpots(im *image.NRGBA, face, eyes box) ([2]int, bool) {
	if face.empty() || eyes.empty() {
		return [2]int{}, false
	}
	w := im.Rect.Dx()
	light := newMask(w, im.Rect.Dy())
	for i := range light.v {
		p := im.Pix[i*4:]
		light.v[i] = (float32(p[0]) + float32(p[1]) + float32(p[2])) / 3
	}
	around := light.boxMean(14)
	dark := newBits(w, im.Rect.Dy())
	area := box{face.x0 + face.w()*2/5, eyes.y1, face.x1 - face.w()*2/5, face.y1 - face.h()/12}
	inner := solid(im, 240).shrink(16)
	for y := area.y0; y < area.y1; y++ {
		for x := area.x0; x < area.x1; x++ {
			i := y*w + x
			dark.v[i] = inner.v[i] && around.v[i]-light.v[i] > 18
		}
	}
	var spots []blob
	for _, b := range dark.grow(2).blobs() {
		if len(b.pts) > 60 {
			spots = append(spots, b)
		}
	}
	if len(spots) < 2 {
		return [2]int{}, false // 只有鼻子
	}
	slices.SortFunc(spots, func(a, b blob) int { return b.bounds.y0 - a.bounds.y0 })
	b := spots[0].bounds
	return [2]int{(b.x0 + b.x1) / 2, (b.y0 + b.y1) / 2}, true
}

// shift 是图层相对定稿偏了多少像素、放大多少。
type shift struct {
	dx, dy int
	s      float64
}

// alignTo 量同姿势的图层偏了多少。只有对得上的点够多才算数：毛发、补画的部分本来就和定稿不同。
func alignTo(base, im *image.NRGBA, seen []bool) (shift, bool) {
	w, h := base.Rect.Dx(), base.Rect.Dy()
	inner := solid(im, 250).shrink(1)
	var pts []int
	for i, in := range inner.v {
		if !in || !seen[i] || i%w == 0 || i < w {
			continue
		}
		g, p := 0, im.Pix[i*4:]
		for c := range 3 {
			g += abs(int(p[c])-int(im.Pix[(i-1)*4+c])) + abs(int(p[c])-int(im.Pix[(i-w)*4+c]))
		}
		if g > 24 {
			pts = append(pts, i)
		}
	}
	if len(pts) < 200 {
		return shift{s: 1}, false
	}
	rng := rand.New(rand.NewPCG(1, 1))
	rng.Shuffle(len(pts), func(i, j int) { pts[i], pts[j] = pts[j], pts[i] })
	pts = pts[:min(len(pts), 2000)]
	var cx, cy float64
	for _, i := range pts {
		cx, cy = cx+float64(i%w)/float64(len(pts)), cy+float64(i/w)/float64(len(pts))
	}
	score := func(t shift) float64 {
		n := 0
		for _, i := range pts {
			x := int(math.Round((float64(i%w)-cx)*t.s+cx)) + t.dx
			y := int(math.Round((float64(i/w)-cy)*t.s+cy)) + t.dy
			if x < 0 || y < 0 || x >= w || y >= h {
				continue
			}
			p, q := im.Pix[i*4:], base.Pix[(y*w+x)*4:]
			if q[3] > 250 && abs(int(p[0])-int(q[0]))+abs(int(p[1])-int(q[1]))+abs(int(p[2])-int(q[2])) < 26 {
				n++
			}
		}
		return float64(n) / float64(len(pts))
	}
	still := score(shift{s: 1})
	best, top := shift{s: 1}, still
	try := func(t shift) {
		if v := score(t); v > top {
			best, top = t, v
		}
	}
	for _, s := range []float64{.94, .97, 1, 1.03, 1.06} {
		for dx := -50; dx <= 50; dx += 5 {
			for dy := -50; dy <= 50; dy += 5 {
				try(shift{dx, dy, s})
			}
		}
	}
	from := best
	for s := from.s - .015; s < from.s+.016; s += .005 {
		for dx := from.dx - 4; dx <= from.dx+4; dx++ {
			for dy := from.dy - 4; dy <= from.dy+4; dy++ {
				try(shift{dx, dy, s})
			}
		}
	}
	if top < .3 || top < still+.08 {
		return shift{s: 1}, still >= .3
	}
	// 以图片正中为缩放中心
	return shift{best.dx + int(math.Round((float64(w)/2-cx)*(best.s-1))), best.dy + int(math.Round((float64(h)/2-cy)*(best.s-1))), best.s}, true
}

// chinOff 是定稿里的下巴比脸那一层低多少像素。光滑的人脸没有纹理可对，下巴的轮廓是唯一看得见的边；
// 被围巾、手这些挡住时量不出。
func chinOff(base *image.NRGBA, layers map[string]*image.NRGBA) (int, bool) {
	face := layers["face"]
	in := solid(face, 128).bounds(2)
	x, from, to := (in.x0+in.x1)/2, in.y1-in.h()/6, in.y1+in.h()/4
	if to+3 >= base.Rect.Dy() {
		return 0, false
	}
	for n, im := range layers {
		if n == "face" || n == "body" || n == "back" || n == "eyewhite" || n == "iris" || !samePose(n) || im == nil {
			continue
		}
		if solid(im, 128).countIn(box{x - 4, from, x + 4, to}) > 40 {
			return 0, false
		}
	}
	skin := base.Pix[from*base.Stride+x*4:]
	far := func(y int) bool {
		p := base.Pix[y*base.Stride+x*4:]
		return abs(int(p[0])-int(skin[0]))+abs(int(p[1])-int(skin[1]))+abs(int(p[2])-int(skin[2])) > 70
	}
	for y := from; y < to; y++ {
		if far(y) && far(y+3) {
			return y - in.y1, true
		}
	}
	return 0, false
}

// settle 把画偏了的图层挪回定稿的位置，返回挪过的。偏 6 个像素以内看不出来，不动。
func settle(base *image.NRGBA, layers map[string]*image.NRGBA, names []string) []string {
	var out []string
	for _, n := range names {
		im := layers[n]
		if im == nil || !samePose(n) || n == "body" || n == "eyewhite" || n == "iris" {
			continue
		}
		t, ok := alignTo(base, im, visible(layers, n, len(im.Pix)/4))
		if !ok && n == "face" {
			if dy, found := chinOff(base, layers); found && abs(dy) > 14 {
				t = shift{0, dy, 1}
			}
		}
		if abs(t.dx) > 6 || abs(t.dy) > 6 || math.Abs(t.s-1) > .015 {
			layers[n] = moved(im, t)
			out = append(out, n)
		}
	}
	return out
}

// moved 把图层挪回去。
func moved(im *image.NRGBA, t shift) *image.NRGBA {
	w, h := im.Rect.Dx(), im.Rect.Dy()
	if t.s != 1 {
		im = resize(im, int(math.Round(float64(w)*t.s)), int(math.Round(float64(h)*t.s)))
	}
	x, y := (im.Rect.Dx()-w)/2-t.dx, (im.Rect.Dy()-h)/2-t.dy
	return crop(im, box{x, y, x + w, y + h})
}

// checkBuilt 查装好以后才看得出来的毛病：图层之间的缝、够不到脸的手、和身体脱开的手臂。
func checkBuilt(b *built, base *image.NRGBA) ([]problem, error) {
	var out []problem
	im, err := b.draw(stillPose{})
	if err != nil {
		return nil, err
	}
	if at, ok := hole(im, base, b.frame); ok {
		layer, why, hint := "body", "the picture shows through between the head and the body",
			"The previous attempt left a gap below the chin. Paint the whole neck and chest, all the way up behind the chin, with no hole."
		if box := b.parts["face"]["box"].([]float64); at[1] < box[1]+box[3]*.85 {
			layer, why, hint = "face", "the picture shows through between parts of the head", "The previous attempt left a gap in the head. Paint the whole skull, also where hair, ears and accessories covered it."
		}
		out = append(out, problem{Layer: layer, Why: fmt.Sprintf("%s near %.0f,%.0f", why, at[0], at[1]), Hint: hint})
	}
	mouth := b.parts["mouth:rest"]["box"].([]float64)
	mx, my := mouth[0]+mouth[2]/2, mouth[1]+mouth[3]/2
	if q, ok := b.parts["armR:think"]; ok {
		// 正常 20 以内，坏例 33：手停在半空，没碰到脸
		tip := q["tip"].([]float64)
		if math.Hypot(tip[0]-mx, tip[1]-my) > 28 {
			out = append(out, problem{Layer: "think", Why: "the hand does not reach the face", Hint: "The hand must touch the cheek or chin right next to the mouth."})
		}
	}
	for _, p := range []struct{ layer, part, rest string }{{"wave", "armR:wave", "armR:rest"}, {"think", "armR:think", "armR:rest"}, {"hold", "arms:hold", "armR:rest"}, {"cover", "arms:cover", "armR:rest"}} {
		q, ok := b.parts[p.part]
		if !ok {
			continue
		}
		pose, rest, body := q["box"].([]float64), b.parts[p.rest]["box"].([]float64), b.parts["body"]["box"].([]float64)
		// 手臂的根要落在平时那只的肩膀一带，或压在身体上
		if pose[1]+pose[3] < rest[1] || pose[0] > max(body[0]+body[2], rest[0]+rest[2])+4 {
			out = append(out, problem{Layer: p.layer, Why: "the arm is not attached to the body", Hint: "The arm must start at the shoulder in image 2 and stay connected to the body."})
		}
	}
	for _, p := range []struct{ layer, eye, mouth string }{{"expr-happy", "happy", "open"}, {"expr-sad", "sad", "sad"}} {
		left, err := mouthLeft(b, p.eye, p.mouth)
		if err != nil {
			return nil, err
		}
		if left {
			out = append(out, problem{Layer: p.layer, Why: "part of the mouth was cut off with the eyes", Hint: "The mouth touched the eyes. Leave clear empty space between the mouth and both eyes."})
		}
	}
	return out, nil
}

// mouthLeft 报告一种表情的眼睛图里有没有切剩的嘴：和嘴那张图贴着的就是。留着的话，换成别的嘴型时脸上会有两张嘴。
func mouthLeft(b *built, eye, mouth string) (bool, error) {
	if !b.has("mouth:" + mouth) {
		return false, nil
	}
	im, err := b.placed("mouth:" + mouth)
	if err != nil || im == nil {
		return false, err
	}
	near, touch := solid(im, 90).grow(2), 0
	for _, side := range []string{"eye0:", "eye1:"} {
		if !b.has(side + eye) {
			continue
		}
		im, err := b.placed(side + eye)
		if err != nil {
			return false, err
		}
		if im == nil {
			continue
		}
		for i, on := range solid(im, 90).v {
			if on && near.v[i] {
				touch++
			}
		}
	}
	// 不到一个画布单位见方的看不出来
	return touch >= scale*scale, nil
}

// 耳尖、发饰等外轮廓略有内缩时，沿透明像素走几步就能到定稿外面。
// 不能只加大定稿的收缩量：靠边但仍被实心像素隔开的内缝也要查。
func openToEdge(im, base *image.NRGBA, f frame, x, y int) bool {
	const reach = 4 * scale
	for _, d := range [4]image.Point{{Y: -1}, {Y: 1}, {X: -1}, {X: 1}} {
		px, py := x+d.X*reach, y+d.Y*reach
		bx, by := int(f.px((float64(px)+.5)/scale)), int(f.py((float64(py)+.5)/scale-headroom))
		if base.NRGBAAt(bx, by).A > 128 {
			continue
		}
		for im.NRGBAAt(px, py).A <= 128 {
			px, py = px-d.X, py-d.Y
			if px == x && py == y {
				return true
			}
		}
	}
	return false
}

// hole 找定稿里是实心、叠好后却透出背景的地方。
func hole(im, base *image.NRGBA, f frame) ([2]float64, bool) {
	w, h := im.Rect.Dx(), im.Rect.Dy()
	gap := newBits(w, h)
	src := solid(base, 240).shrink(6)
	for y := range int((deskY + headroom) * scale) {
		for x := range w {
			if im.Pix[y*im.Stride+x*4+3] > 128 {
				continue
			}
			bx, by := int(f.px((float64(x)+.5)/scale)), int(f.py((float64(y)+.5)/scale-headroom))
			gap.v[y*w+x] = bx >= 0 && by >= 0 && bx < src.w && by < src.h && src.v[by*src.w+bx] &&
				!openToEdge(im, base, f, x, y)
		}
	}
	var worst blob
	for _, b := range gap.blobs() {
		if len(b.pts) > len(worst.pts) {
			worst = b
		}
	}
	// 小于 1.5 个画布单位见方的看不出来
	if len(worst.pts) < 36 {
		return [2]float64{}, false
	}
	b := worst.bounds
	return [2]float64{float64(b.x0+b.x1) / 2 / scale, float64(b.y0+b.y1)/2/scale - headroom}, true
}
