package charmaker

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
)

// 画布坐标同播放器（web/src/components/character/layered/format.ts）：宽 340，台面在 y = 206，正中是 x = 170。
const (
	deskY   = 206.
	centerX = 170.
	// pxPerUnit 是成品图每个画布单位几像素：台面最大约 300 像素高，手机三倍屏也够清楚。
	pxPerUnit = 3.2
	// below 是桌沿以下还要画多少，跳起来时不露底。
	below = 24.
	// headTop 是头顶最高到哪里，再往上留给跳起来。
	headTop = 10.
)

type obj = map[string]any

// built 是装好的角色包和它用到的图片。
type built struct {
	frame frame // 合成时的坐标，检查和还原到定稿时也用这一份
	pack  []byte
	files map[string][]byte
	parts map[string]obj
	order []string
}

// frame 是定稿和画布之间的换算。
type frame struct {
	w, h int
	k    float64 // 一个像素合多少画布单位
	cx   float64 // 脸的正中（像素）
	desk float64 // 桌沿（像素）
	face box
}

func (f frame) u(px float64) float64 { return centerX + (px-f.cx)*f.k }
func (f frame) v(py float64) float64 { return deskY + (py-f.desk)*f.k }
func (f frame) px(u float64) float64 { return (u-centerX)/f.k + f.cx }
func (f frame) py(v float64) float64 { return (v-deskY)/f.k + f.desk }

func frameOf(base, face *image.NRGBA) (frame, error) {
	all, head := solid(base, 40).bounds(8), solid(face, 40).bounds(0)
	if all.empty() || head.empty() {
		return frame{}, errors.New("the picture or its face layer is empty")
	}
	f := frame{w: base.Rect.Dx(), h: base.Rect.Dy(), face: head, desk: float64(all.y1 - 1), cx: float64(head.x0+head.x1) / 2}
	f.k = min((deskY-headTop)/(f.desk-float64(all.y0)), 165/max(f.cx-float64(all.x0), float64(all.x1)-f.cx))
	return f, nil
}

// clean 去掉几乎看不见的点；keepDots 为假时连离群的散点和四周的淡雾一起去掉。
func clean(im *image.NRGBA, keepDots bool) *image.NRGBA {
	im = clone(im)
	var keep, near *bits
	if !keepDots {
		keep = solid(im, 60).shrink(2).grow(6)
		near = solid(im, 200).grow(3)
	}
	for i := 0; i < len(im.Pix); i += 4 {
		if a := im.Pix[i+3]; a < 16 || keep != nil && (!keep.v[i/4] || a < 120 && !near.v[i/4]) {
			im.Pix[i+3] = 0
		}
	}
	return im
}

// fade 按选区压低不透明度。
func fade(im *image.NRGBA, at func(x, y int) float32) *image.NRGBA {
	im = clone(im)
	w := im.Rect.Dx()
	for i := 0; i < len(im.Pix); i += 4 {
		if a := im.Pix[i+3]; a != 0 {
			im.Pix[i+3] = uint8(float32(a) * min(max(at(i/4%w, i/4/w), 0), 1))
		}
	}
	return im
}

type builder struct {
	frame
	pack  obj
	parts map[string]obj
	order []string
	files map[string][]byte
	// marked 是眉毛本来就长在脸上的那一侧（小熊猫眼睛上面的白毛）：换表情时不再画一道。
	marked [2]bool
	err    error
}

func round(v float64, digits int) float64 {
	p := math.Pow10(digits)
	return math.Round(v*p) / p
}

func at(x, y float64) []float64 { return []float64{round(x, 1), round(y, 1)} }

// area 是部件在画布上的外框。
type area struct{ x0, y0, x1, y1 float64 }

func (a area) midX() float64 { return (a.x0 + a.x1) / 2 }

func (b *builder) area(p box) area {
	return area{b.u(float64(p.x0)), b.v(float64(p.y0)), b.u(float64(p.x1)), b.v(float64(p.y1))}
}

// put 裁好、缩好一张图，记成部件；什么都没有时返回假。
func (b *builder) put(id string, im *image.NRGBA, extra obj) (area, bool) {
	in := solid(im, 24).bounds(0)
	if in.empty() || b.err != nil {
		return area{}, false
	}
	c := box{max(in.x0-6, 0), max(in.y0-6, 0), min(in.x1+6, im.Rect.Dx()), min(in.y1+6, im.Rect.Dy())}
	f := pxPerUnit * b.k
	small := resize(crop(im, c), int(math.Round(float64(c.w())*f)), int(math.Round(float64(c.h())*f)))
	data, err := lossy(small)
	if err != nil {
		b.err = err
		return area{}, false
	}
	b.files[id] = data
	q := obj{"img": id, "box": []float64{round(b.u(float64(c.x0)), 2), round(b.v(float64(c.y0)), 2), round(float64(c.w())*b.k, 2), round(float64(c.h())*b.k, 2)}}
	for k, v := range extra {
		q[k] = v
	}
	b.parts[id] = q
	return b.area(in), true
}

func (b *builder) add(id string, im *image.NRGBA, extra obj) (area, bool) {
	a, ok := b.put(id, im, extra)
	if ok {
		b.order = append(b.order, id)
	}
	return a, ok
}

// left 报告像素在画面左半边。
func (b *builder) left(x int) bool { return b.u(float64(x)+.5) < centerX }

func (b *builder) half(im *image.NRGBA, left bool) *image.NRGBA {
	return fade(im, func(x, _ int) float32 {
		if b.left(x) == left {
			return 1
		}
		return 0
	})
}

// stretch 把桌沿处最后几行往下拉长，给只画到桌沿的图层（手臂、尾巴、斗篷）垫底。身体不走这里：它本来就画得更长。
func (b *builder) stretch(im *image.NRGBA) *image.NRGBA {
	in := solid(im, 24).bounds(0)
	if in.empty() || b.v(float64(in.y1)) <= deskY-3 {
		return im
	}
	cut, more := int(b.desk)-1, int(below/b.k)
	out := image.NewNRGBA(image.Rect(0, 0, b.w, cut+more))
	copy(out.Pix, im.Pix[:min(cut*im.Stride, len(im.Pix))])
	for x := range b.w {
		var sum [3]int
		for y := cut - 3; y < cut; y++ {
			p := im.Pix[y*im.Stride+x*4:]
			sum[0], sum[1], sum[2] = sum[0]+int(p[0]), sum[1]+int(p[1]), sum[2]+int(p[2])
		}
		if im.Pix[(cut-2)*im.Stride+x*4+3] <= 200 {
			continue
		}
		for y := cut; y < cut+more; y++ {
			p := out.Pix[y*out.Stride+x*4:]
			p[0], p[1], p[2], p[3] = uint8(sum[0]/3), uint8(sum[1]/3), uint8(sum[2]/3), 255
		}
	}
	return out
}

// tip 是最高处的那个点：耳尖、尾尖、手尖。
func (b *builder) tip(im *image.NRGBA) (x, y float64) {
	m := solid(im, 90)
	for y := range m.h {
		n, sum := 0, 0
		for x := range m.w {
			if m.v[y*m.w+x] {
				n++
				sum += x
			}
		}
		if n > 2 {
			return b.u(float64(sum) / float64(n)), b.v(float64(y))
		}
	}
	return centerX, deskY
}

// bodyZoom 是给模型接着画身体时把定稿缩到多大：下面留出空来，让它往下画长。
const bodyZoom = .82

// padded 把定稿缩小贴在上边。
func padded(base *image.NRGBA) *image.NRGBA {
	w, h := base.Rect.Dx(), base.Rect.Dy()
	bottom := solid(base, 40).bounds(8).y1
	s := resize(crop(base, box{0, 0, w, bottom}), int(math.Round(float64(w)*bodyZoom)), int(math.Round(float64(bottom)*bodyZoom)))
	x := (w - s.Rect.Dx()) / 2
	return crop(s, box{-x, 0, w - x, h})
}

// unpad 把画长的身体放回原来的大小，只留到桌沿以下一点。
func (f frame) unpad(body *image.NRGBA) *image.NRGBA {
	h := int(f.desk + below/f.k)
	x := int(math.Round(float64(f.w) * (1 - bodyZoom) / 2))
	return resize(crop(body, box{x, 0, x + int(math.Round(float64(f.w)*bodyZoom)), int(math.Round(float64(h) * bodyZoom))}), f.w, h)
}

// assemble 把一组对齐的图层装成角色包：裁剪、拆眼睛和手、算转轴与弯曲。layers 里没有的可选图层跳过。
func assemble(spec Spec, base *image.NRGBA, layers map[string]*image.NRGBA) (*built, error) {
	for _, n := range []string{"face", "body", "arms", "expr-rest", "expr-closed", "eyewhite", "iris"} {
		if layers[n] == nil {
			return nil, fmt.Errorf("layer %s is missing", n)
		}
	}
	get := func(n string) *image.NRGBA {
		if im := layers[n]; im != nil {
			return clean(im, n == "iris" || len(n) > 5 && n[:5] == "expr-")
		}
		return nil
	}
	face := get("face")
	f, err := frameOf(base, face)
	if err != nil {
		return nil, err
	}
	b := &builder{frame: f, parts: map[string]obj{}, files: map[string][]byte{}}
	top, chin := f.v(float64(f.face.y0)), f.v(float64(f.face.y1))

	if t := get("tail"); t != nil {
		in := b.area(solid(t, 40).bounds(0))
		tx, _ := b.tip(t)
		side, root, far := 1., in.x0, in.x1
		if tx <= centerX {
			side, root, far = -1, in.x1, in.x0
		}
		b.add("tail", b.stretch(t), obj{"mesh": []int{8, 12}, "bend": obj{"from": at(root+side*14, deskY), "to": at((tx+far)/2, in.y0+14), "drive": "tail", "gain": .8 * side, "lift": -.45 * side, "k": 46, "z": .36, "pow": .95, "idle": 1.6}})
	}
	if t := get("back"); t != nil {
		in := b.area(solid(t, 40).bounds(0))
		y0, y1 := (top+chin)/2+10, min(deskY, in.y1)
		soft, wave := .8, .6
		if y1 > chin+30 {
			soft, wave = .9, 1.1
		}
		long := b.stretch(t)
		b.add("backC", long, obj{"on": "head", "depth": -.7, "sheet": obj{"y": at(y0, y1+4), "soft": round(.45*soft, 2), "k": 60, "wave": .3}})
		for _, s := range []struct {
			id   string
			left bool
			k    int
		}{{"backL", true, 42}, {"backR", false, 38}} {
			im := fade(long, func(x, _ int) float32 {
				if u := b.u(float64(x) + .5); s.left && u < centerX-16 || !s.left && u >= centerX+16 {
					return 1
				}
				return 0
			})
			b.add(s.id, im, obj{"on": "head", "depth": -.7, "mesh": []int{6, 10}, "sheet": obj{"y": at(y0, y1), "soft": soft, "k": s.k, "wave": wave, "idle": 1.3}})
		}
	}
	b.neck(face, chin)
	b.add("body", f.unpad(get("body")), obj{"mesh": []int{4, 6}})
	b.order = append(b.order, "@armsBack")
	if t := get("cape"); t != nil {
		in := b.area(solid(t, 40).bounds(0))
		b.add("cape", b.stretch(t), obj{"mesh": []int{8, 10}, "sheet": obj{"y": at(in.y0+8, in.y1), "soft": .9, "k": 52, "wave": .9, "idle": 1.1}})
	}
	if t := get("ribbon"); t != nil {
		in := b.area(solid(t, 40).bounds(0))
		b.add("ribbon", t, obj{"mesh": []int{4, 8}, "sheet": obj{"y": at(in.y0+3, in.y1), "soft": 1.5, "k": 46, "z": .2, "wave": .6, "idle": 1.8}})
	}
	if t := get("ears"); t != nil {
		for _, s := range []struct {
			id   string
			side float64
		}{{"earL", -1}, {"earR", 1}} {
			im := b.half(t, s.side < 0)
			in := b.area(solid(im, 40).bounds(0))
			root := in.x1
			if s.side > 0 {
				root = in.x0
			}
			tx, ty := b.tip(im)
			b.add(s.id, im, obj{"on": "head", "depth": -.25, "mesh": []int{5, 8}, "bend": obj{"from": at(root+s.side*10, in.y1-10), "to": at(tx, ty), "drive": s.id, "gain": .8 * s.side, "soft": 1.1, "k": 190, "z": .26, "idle": .35}})
		}
	}
	b.add("face", face, obj{"on": "head", "depth": .35})
	b.order = append(b.order, "@mouth", "@eyes")
	eyes, err := b.eyes(get("eyewhite"), get("iris"))
	if err != nil {
		return nil, err
	}
	for _, e := range []struct{ layer, eye, mouth string }{{"expr-rest", "", "rest"}, {"expr-closed", "closed", ""}, {"expr-happy", "happy", "open"}, {"expr-sad", "sad", "sad"}} {
		if im := get(e.layer); im != nil {
			b.expression(im, face, eyes, e.eye, e.mouth)
		}
	}
	if t := get("front"); t != nil {
		in := b.area(solid(t, 40).bounds(0))
		soft, wave := .6, .4
		if in.y1 > chin+20 {
			soft, wave = .9, .6
		}
		b.add("front", t, obj{"on": "head", "depth": .9, "mesh": []int{10, 14}, "sheet": obj{"y": at(in.y0+(in.y1-in.y0)*.2, in.y1), "soft": soft, "k": 52, "wave": wave}})
	}
	b.order = append(b.order, "@brows")
	if t := get("glasses"); t != nil {
		b.add("glasses", t, obj{"on": "head", "depth": 1.25})
	}
	for _, p := range spec.Parts {
		if fixedLayers[p.ID] || p.Place == placeDesk {
			continue
		}
		if t := get(p.ID); t != nil {
			in := b.area(solid(t, 40).bounds(0))
			b.add(partID(p.ID), t, obj{"on": "head", "depth": .85, "mesh": []int{6, 10}, "bend": obj{"from": at(in.midX(), in.y0), "to": at(in.midX(), in.y1), "soft": .6, "k": 90, "z": .24, "idle": .5}})
		}
	}
	for _, p := range spec.Parts {
		if fixedLayers[p.ID] || p.Place != placeDesk {
			continue
		}
		if t := get(p.ID); t != nil {
			in := b.area(solid(t, 40).bounds(0))
			b.add(partID(p.ID), t, obj{"on": "stage", "mesh": []int{4, 8}, "bend": obj{"from": at(in.midX(), deskY), "to": at(in.midX(), in.y0), "soft": .5, "k": 80, "z": .14, "idle": .5}})
		}
	}
	b.order = append(b.order, "@desk", "@armsFront")
	b.arms(face, eyes, get)
	if b.err != nil {
		return nil, b.err
	}
	return b.finish(spec, eyes, top, chin, layers["small"])
}

// partID 是主人这个角色独有的部件在包里的名字，和播放器认得的名字分开。
func partID(id string) string { return "x-" + id }

// neck 照下巴的颜色垫一块脖子：图层里常常漏画。
func (b *builder) neck(face *image.NRGBA, chin float64) {
	y := b.face.y1 - int(float64(b.face.h())*.16)
	var sum [3]float64
	for x := int(b.cx) - 6; x < int(b.cx)+6; x++ {
		p := face.Pix[y*face.Stride+x*4:]
		for i := range sum {
			sum[i] += float64(p[i]) / 12
		}
	}
	tone := func(k [3]float64) string {
		return fmt.Sprintf("#%02x%02x%02x", uint8(sum[0]*k[0]), uint8(sum[1]*k[1]), uint8(sum[2]*k[2]))
	}
	b.parts["neck"] = obj{
		"box": []float64{centerX - 12, round(chin-10, 1), 24, 34},
		"svg": fmt.Sprintf(`<defs><linearGradient id="n" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="%s"/><stop offset=".6" stop-color="%s"/></linearGradient></defs><rect x="%v" y="%.1f" width="22" height="32" rx="4" fill="url(#n)"/>`,
			tone([3]float64{.9, .72, .66}), tone([3]float64{.99, .9, .86}), centerX-11, chin-9),
	}
	b.order = append(b.order, "neck")
}

// sockets 是两只眼睛在哪里（像素），五官的切分都按它来。
type sockets struct {
	top, bottom float64
	at          [2]area
}

func (s sockets) height() float64 { return s.bottom - s.top }

// eyes 把「没有瞳孔的眼睛」拆成眼白和睫毛，瞳孔另成一层，被眼白裁住。
func (b *builder) eyes(white, iris *image.NRGBA) (sockets, error) {
	var s sockets
	var sides [2]box
	for i := range sides {
		sides[i] = solid(b.half(white, i == 0), 40).bounds(0)
		if sides[i].empty() {
			return s, errors.New("layer eyewhite does not show two eyes")
		}
	}
	s.top, s.bottom = float64(min(sides[0].y0, sides[1].y0)), float64(max(sides[0].y1, sides[1].y1))
	// 越暗、越鲜艳的地方越像睫毛
	lash := func(p []uint8) float32 {
		r, g, bl := float32(p[0]), float32(p[1]), float32(p[2])
		dark := (178 - (.3*r + .59*g + .11*bl)) / 50
		vivid := (max(r, g, bl) - min(r, g, bl) - 70) / 40
		return min(max(dark, vivid, 0), 1)
	}
	w := white.Rect.Dx()
	for i, in := range sides {
		inside := newBits(w, white.Rect.Dy())
		for y := in.y0; y < in.y1; y++ {
			for x := in.x0; x < in.x1; x++ {
				p := white.Pix[y*white.Stride+x*4:]
				inside.v[y*w+x] = b.left(x) == (i == 0) && (1-lash(p))*float32(p[3]) > 120
			}
		}
		// 睫毛以内最大的一块，再向睫毛底下多铺一点
		m := inside.largest().grow(4).soft(1.2)
		ball := clone(white)
		for j := 0; j < len(ball.Pix); j += 4 {
			p := ball.Pix[j : j+4]
			if m.v[j/4] == 0 {
				p[3] = 0
				continue
			}
			if lash(p) > .12 {
				p[0], p[1], p[2] = 246, 232, 228
			}
			p[3] = uint8(m.v[j/4] * float32(p[3]))
		}
		eye := fmt.Sprintf("eye%d:", i)
		a, ok := b.put(eye+"white", ball, nil)
		if !ok {
			return s, errors.New("layer eyewhite shows no eye white")
		}
		s.at[i] = a
		// 只要和眼睛连着的：这一层里偶尔带出一截眉毛
		near := solid(white, 70).touching(m).grow(4)
		b.put(eye+"lash", fade(white, func(x, y int) float32 {
			if b.left(x) != (i == 0) || !near.v[y*w+x] {
				return 0
			}
			return lash(white.Pix[y*white.Stride+x*4:]) * 1.25
		}), nil)
		if _, ok := b.put(eye+"iris", b.half(iris, i == 0), nil); !ok {
			return s, errors.New("layer iris does not show two irises")
		}
	}
	return s, nil
}

// mouthOf 圈出嘴：脸正中一条里、伸到眼睛以下的整块都是。张大的嘴常常高过下眼睑，按一条横线切会把上沿留在眼睛那张图里。
// 嘴和眼睛画得连在一起时分不开，只能按线切；切剩的由 checkBuilt 查出来。
func (b *builder) mouthOf(im *image.NRGBA, s sockets) func(x, y int) bool {
	low := s.bottom + s.height()*.06
	middle := func(x int) bool { return math.Abs(b.u(float64(x)+.5)-centerX) < 20 }
	ink := solid(im, 24)
	whole := newBits(ink.w, ink.h)
	for _, q := range ink.blobs() {
		if float64(q.bounds.y1) > low && middle(q.bounds.x0) && middle(q.bounds.x1-1) {
			for _, i := range q.pts {
				whole.v[i] = true
			}
		}
	}
	// 边上淡得没算进去的几个像素也跟着嘴走
	whole = whole.grow(2)
	return func(x, y int) bool { return whole.v[y*whole.w+x] || middle(x) && float64(y) > low }
}

// expression 把一张五官切成眉、眼、嘴。
func (b *builder) expression(im, face *image.NRGBA, s sockets, eye, mouth string) {
	inMouth := b.mouthOf(im, s)
	for i := range 2 {
		side := func(x, y int) bool { return b.left(x) == (i == 0) && !inMouth(x, y) }
		brow, line := browOf(im, side, s), s.top-s.height()*.1
		suffix := ""
		if eye != "" {
			suffix = ":" + eye
		}
		pick := func(above bool) *image.NRGBA {
			return fade(im, func(x, y int) float32 {
				up := float64(y) < line
				if brow != nil {
					up = brow.v[y*brow.w+x]
				}
				if side(x, y) && up == above {
					return 1
				}
				return 0
			})
		}
		up := pick(true)
		if eye == "" {
			b.marked[i] = sameAs(up, face)
		}
		if eye == "" || !b.marked[i] {
			b.put(fmt.Sprintf("brow%d%s", i, suffix), up, nil)
		}
		if eye != "" {
			b.put(fmt.Sprintf("eye%d:%s", i, eye), pick(false), nil)
		}
	}
	if mouth != "" {
		b.put("mouth:"+mouth, fade(im, func(x, y int) float32 {
			if inMouth(x, y) {
				return 1
			}
			return 0
		}), nil)
	}
}

// sameAs 报告 im 画着的地方和 under 本来就是一个颜色。
func sameAs(im, under *image.NRGBA) bool {
	n, diff := 0, 0
	for i := 0; i < len(im.Pix); i += 4 {
		if im.Pix[i+3] > 200 && under.Pix[i+3] > 200 {
			n++
			for c := range 3 {
				diff += abs(int(im.Pix[i+c]) - int(under.Pix[i+c]))
			}
		}
	}
	return n > 0 && diff < n*3*24
}

// browOf 圈出一侧的眉：和眼睛不相连、整块在眼睛中线以上的都是。眉毛低的一头常常和睫毛一样高，按高度横切会切坏。
// 眉和眼画得连在一起时返回 nil。
func browOf(im *image.NRGBA, side func(x, y int) bool, s sockets) *bits {
	ink := solid(im, 70)
	for i := range ink.v {
		ink.v[i] = ink.v[i] && side(i%ink.w, i/ink.w)
	}
	var found []blob
	var main blob
	for _, b := range ink.blobs() {
		if float64(b.bounds.y1) >= (s.top+s.bottom)/2 {
			if float64(b.bounds.y0) < s.top-s.height()*.35 {
				return nil
			}
			continue
		}
		found = append(found, b)
		if len(b.pts) > len(main.pts) {
			main = b
		}
	}
	brow := newBits(ink.w, ink.h)
	for _, b := range found {
		// 比眉毛还低的是上眼皮的褶：跟着眼睛走，不然闭上眼它还留在原处
		if b.bounds.y0+b.bounds.y1 > 2*main.bounds.y1 {
			continue
		}
		for _, i := range b.pts {
			brow.v[i] = true
		}
	}
	return brow.grow(4)
}

// skinLike 认出露在袖口外的手。
func skinLike(p []uint8) bool {
	r, g, b := int(p[0]), int(p[1]), int(p[2])
	return p[3] > 0 && r > 215 && g > 150 && b > 120 && b < 240 && r-b > 14 && r-b < 120 && g-b > -6
}

func (b *builder) arms(face *image.NRGBA, s sockets, get func(string) *image.NRGBA) {
	rest := get("arms")
	long := b.stretch(rest)
	var pivots [2][]float64
	for i, id := range []string{"L", "R"} {
		side := 1.
		if i == 0 {
			side = -1
		}
		a, ok := b.put("arm"+id+":rest", b.half(long, i == 0), obj{"mesh": []int{5, 8}, "angle": 90 - side*5})
		if !ok {
			b.err = errors.New("layer arms does not show two arms")
			return
		}
		pivots[i] = at(a.x0+9, a.y0+6)
		if i == 0 {
			pivots[i] = at(a.x1-9, a.y0+6)
		}
		// 手按肤色抠出来单独放一张，盖在斗篷上；毛茸茸的爪子和瓷手认不出来就不分
		hand := newBits(b.w, b.h)
		for y := max(int(b.py(deskY-17)), 0); y < b.h; y++ {
			for x := range b.w {
				hand.v[y*b.w+x] = b.left(x) == (i == 0) && skinLike(rest.Pix[y*rest.Stride+x*4:])
			}
		}
		m := hand.shrink(1).grow(4).largest().soft(1)
		tip := []float64{pivots[i][0], deskY}
		if h, ok := b.put("hand"+id+":rest", fade(rest, func(x, y int) float32 {
			if b.v(float64(y)+.5) <= deskY-17 {
				return 0
			}
			return m.v[y*b.w+x]
		}), nil); ok {
			tip = at(h.midX(), deskY-5)
		}
		b.parts["arm"+id+":rest"]["pivot"], b.parts["arm"+id+":rest"]["tip"] = pivots[i], tip
	}
	if t := get("wave"); t != nil {
		t = matchCloth(rest, t)
		tx, ty := b.tip(t)
		flip := image.NewNRGBA(image.Rect(0, 0, b.w, b.h))
		for y := range b.h {
			for x := range b.w {
				if from := int(math.Round(2*b.cx)) - x - 1; from >= 0 && from < b.w {
					copy(flip.Pix[y*flip.Stride+x*4:][:4], t.Pix[y*t.Stride+from*4:][:4])
				}
			}
		}
		for i, id := range []string{"L", "R"} {
			im, x := t, tx
			if (tx > centerX) != (i == 1) {
				im, x = flip, 2*centerX-tx
			}
			a, ok := b.put("arm"+id+":wave", im, nil)
			if !ok {
				continue
			}
			q := b.parts["arm"+id+":wave"]
			px, angle := a.x1-8, 225.
			if i == 1 {
				px, angle = a.x0+8, -45
			}
			q["front"], q["mesh"], q["angle"] = true, []int{7, 10}, angle
			q["pivot"], q["tip"] = at(px, a.y1-(a.y1-a.y0)*.42), at(x, ty)
			q["bend"] = obj{"from": at(x, ty+(a.y1-ty)*.45), "to": at(x, a.y1), "soft": 0, "idle": .8, "drive": id + "R", "gain": -.5, "k": 68, "z": .25}
		}
	}
	for _, p := range []string{"hold", "cover"} {
		t := get(p)
		if t == nil {
			continue
		}
		a, ok := b.put("arms:"+p, matchCloth(rest, t), nil)
		if !ok {
			continue
		}
		rise := 1.
		if p == "hold" {
			rise = round(max(.6, (a.y0-(b.v(s.bottom)+3))/22), 2)
		}
		q := b.parts["arms:"+p]
		q["front"], q["rise"], q["mesh"] = true, rise, []int{8, 10}
		q["pivot"], q["tip"] = at(centerX, a.y1-6), at(centerX, a.y0+4)
		q["sheet"] = obj{"y": at(a.y0+12, a.y1), "soft": .4, "k": 70, "wave": .4, "idle": .6}
	}
	if t := get("think"); t != nil {
		if a, ok := b.put("armR:think", matchCloth(rest, t), nil); ok {
			q := b.parts["armR:think"]
			q["front"], q["mesh"], q["angle"] = true, []int{6, 8}, 30
			q["pivot"], q["tip"] = pivots[1], at(a.x0+4, a.y0+4)
		}
	}
}

// matchCloth 把新姿势里衣料的颜色对齐到平时的手臂。
func matchCloth(rest, im *image.NRGBA) *image.NRGBA {
	want, ok := clothTone(rest)
	have, ok2 := clothTone(im)
	if !ok || !ok2 {
		return im
	}
	im = clone(im)
	for i := 0; i < len(im.Pix); i += 4 {
		p := im.Pix[i : i+4]
		if p[3] == 0 {
			continue
		}
		off := 0.
		for c := range 3 {
			off += math.Abs(float64(p[c]) - have[c])
		}
		m := math.Sqrt(min(max(1-off/190, 0), 1))
		for c := range 3 {
			g := min(max(want[c]/max(have[c], 1), .75), 1.3)
			p[c] = uint8(min(float64(p[c])*(1+(g-1)*m), 255))
		}
	}
	return im
}

// clothTone 是图层里鲜艳部分的中间色；素色的衣袖没有。
func clothTone(im *image.NRGBA) (tone [3]float64, ok bool) {
	var hist [3][256]int
	n := 0
	for i := 0; i < len(im.Pix); i += 4 {
		p := im.Pix[i : i+4]
		if p[3] > 200 && max(p[0], p[1], p[2])-min(p[0], p[1], p[2]) > 70 {
			n++
			for c := range 3 {
				hist[c][p[c]]++
			}
		}
	}
	for c := range 3 {
		sum := 0
		for v, k := range hist[c] {
			if sum += k; sum*2 >= n {
				tone[c] = float64(v)
				break
			}
		}
	}
	return tone, n > 400
}

func (b *builder) finish(spec Spec, s sockets, top, chin float64, small *image.NRGBA) (*built, error) {
	center := func(id string) []float64 {
		q, ok := b.parts[id]
		if !ok {
			return nil
		}
		at := q["box"].([]float64)
		return []float64{round(at[0]+at[2]/2, 2), round(at[1]+at[3]/2, 2)}
	}
	for _, id := range []string{"brow0", "brow1", "mouth:rest", "eye0:closed", "eye1:closed"} {
		if center(id) == nil {
			return nil, fmt.Errorf("no %s could be cut out of the expression layers", id)
		}
	}
	out := &built{frame: b.frame, files: b.files, parts: b.parts, order: b.order}
	head, err := out.portrait()
	if err != nil {
		return nil, err
	}
	avatar := obj{"head": "avatar-head"}
	if out.files["avatar-head"], err = lossy(head); err != nil {
		return nil, err
	}
	if small != nil {
		avatar["small"] = "avatar-small"
		if out.files["avatar-small"], err = lossy(icon(clean(small, false))); err != nil {
			return nil, err
		}
	}
	eyes := [2][]float64{}
	for i, e := range s.at {
		eyes[i] = []float64{round(e.midX(), 2), round(e.y1-.6, 2)}
	}
	out.pack, err = json.Marshal(obj{
		"v": 2, "name": spec.Name, "about": spec.About, "order": b.order, "parts": b.parts, "avatar": avatar,
		"rig": obj{
			"neck": at(centerX, chin+4), "face": at(centerX, (top+chin)/2+8), "eyes": eyes,
			"brows": [2][]float64{center("brow0"), center("brow1")}, "mouth": center("mouth:rest"), "look": []float64{1.9, 1.2},
		},
	})
	return out, err
}

// has 报告包里有没有这个部件。
func (b *built) has(id string) bool { _, ok := b.parts[id]; return ok }

// before 是 order 里排在 id 前面的部件。
func (b *built) before(id string) []string { return b.order[:max(slices.Index(b.order, id), 0)] }
