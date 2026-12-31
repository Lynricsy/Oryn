package charmaker

import (
	"image"
	"image/draw"
	"math"
	"strings"
)

// 把装好的角色叠成静态图：取头像、查穿洞、给 Bot 自己看。

// scale 是叠图时每个画布单位几像素；headroom 是画布往上多留的单位，头顶的耳朵、帽子用。
const (
	scale    = 4
	headroom = 60
)

// stillPose 是叠图时摆的姿势。
type stillPose struct {
	eye, mouth string // 空 = 平常
	arms       string // 空 = 平时；hold、cover 是双手；wave、think 是右手
	headOnly   bool
	bare       bool // 不画台面上的东西
}

// sheetRect 是叠图的大小。
var sheetRect = image.Rect(0, 0, 340*scale, (int(deskY)+headroom+int(below))*scale)

// placed 把一个部件放到叠图上它该在的位置；矢量的部件返回 nil。
func (b *built) placed(id string) (*image.NRGBA, error) {
	q := b.parts[id]
	name, ok := q["img"].(string)
	if !ok {
		return nil, nil
	}
	im, err := decode(b.files[name])
	if err != nil {
		return nil, err
	}
	at := q["box"].([]float64)
	im = resize(im, int(math.Round(at[2]*scale)), int(math.Round(at[3]*scale)))
	x, y := int(math.Round(at[0]*scale)), int(math.Round((at[1]+headroom)*scale))
	return crop(im, box{-x, -y, sheetRect.Dx() - x, sheetRect.Dy() - y}), nil
}

// draw 按姿势叠好整只角色；脖子和手臂的摆动不画。
func (b *built) draw(p stillPose) (*image.NRGBA, error) {
	out := image.NewNRGBA(sheetRect)
	var fail error
	layer := func(id string) *image.NRGBA {
		q, ok := b.parts[id]
		if !ok || fail != nil || p.bare && q["on"] == "stage" || p.headOnly && q["on"] != "head" && !faceParts(id) {
			return nil
		}
		im, err := b.placed(id)
		fail = err
		return im
	}
	put := func(ids ...string) {
		for _, id := range ids {
			if im := layer(id); im != nil {
				draw.Draw(out, out.Rect, im, image.Point{}, draw.Over)
				return
			}
		}
	}
	for _, id := range b.order {
		switch id {
		case "@eyes":
			for _, e := range []string{"eye0:", "eye1:"} {
				if p.eye != "" && b.has(e+p.eye) {
					put(e + p.eye)
					continue
				}
				white, iris := layer(e+"white"), layer(e+"iris")
				if white == nil || iris == nil {
					continue
				}
				draw.Draw(out, out.Rect, white, image.Point{}, draw.Over)
				draw.Draw(out, out.Rect, fade(iris, func(x, y int) float32 { return float32(white.Pix[y*white.Stride+x*4+3]) / 255 }), image.Point{}, draw.Over)
				put(e + "lash")
			}
		case "@brows":
			for _, e := range []string{"brow0", "brow1"} {
				put(e+":"+p.eye, e)
			}
		case "@mouth":
			put("mouth:"+p.mouth, "mouth:rest")
		case "@armsBack":
			if p.arms != "hold" && p.arms != "cover" {
				put("armL:rest")
				if p.arms == "" {
					put("armR:rest")
				}
			}
		case "@armsFront":
			switch p.arms {
			case "hold", "cover":
				put("arms:" + p.arms)
			case "wave", "think":
				put("armR:" + p.arms)
				put("handL:rest")
			default:
				put("handL:rest")
				put("handR:rest")
			}
		case "@desk":
		default:
			put(id)
		}
	}
	return out, fail
}

func faceParts(id string) bool {
	return strings.HasPrefix(id, "eye") || strings.HasPrefix(id, "brow") || strings.HasPrefix(id, "mouth")
}

// portrait 按头自己的外形取头像：下巴以上（含耳朵、帽子）围成一个圆，圆就是画面。
func (b *built) portrait() (*image.NRGBA, error) {
	head, err := b.draw(stillPose{headOnly: true})
	if err != nil {
		return nil, err
	}
	full, err := b.draw(stillPose{bare: true})
	if err != nil {
		return nil, err
	}
	f := b.parts["face"]["box"].([]float64)
	return circled(head, full, int((f[1]+f[3]+headroom)*scale), 256), nil
}

// icon 给单独画的小图标同样取景；领口那一截不算进圆里。
func icon(im *image.NRGBA) *image.NRGBA {
	in := solid(im, 90).bounds(0)
	return circled(im, im, in.y0+int(float64(in.h())*.72), 128)
}

// circled 求 shape 在 bottom 以上的外形的最小包围圆，按圆的外接正方形裁 full。
func circled(shape, full *image.NRGBA, bottom, size int) *image.NRGBA {
	m := solid(shape, 90)
	var pts [][2]float64
	for y := 0; y < min(bottom, m.h); y++ {
		first, last := -1, -1
		for x := range m.w {
			if m.v[y*m.w+x] {
				if first < 0 {
					first = x
				}
				last = x
			}
		}
		if first >= 0 {
			pts = append(pts, [2]float64{float64(first), float64(y)}, [2]float64{float64(last), float64(y)})
		}
	}
	if len(pts) == 0 {
		return resize(full, size, size)
	}
	// 每行只取两端就够：包围圆只由外形决定。逐步向最远的点靠拢，误差千分之几
	c := pts[len(pts)/2]
	far := func() (j int, d float64) {
		for i, p := range pts {
			if q := math.Hypot(p[0]-c[0], p[1]-c[1]); q > d {
				j, d = i, q
			}
		}
		return j, d
	}
	for i := 1; i < 4000; i++ {
		j, _ := far()
		c[0] += (pts[j][0] - c[0]) / float64(i+1)
		c[1] += (pts[j][1] - c[1]) / float64(i+1)
	}
	_, r := far()
	r *= 1.04
	x, y, s := int(math.Round(c[0]-r)), int(math.Round(c[1]-r)), int(math.Round(2*r))
	return resize(crop(full, box{x, y, x + s, y + s}), size, size)
}
