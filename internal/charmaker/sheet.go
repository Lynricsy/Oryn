package charmaker

import (
	"image"
	"image/draw"
)

// sheet 把几种样子拼在一起给 Bot 自己看：上排平常、开心、难过，下排闭眼、招手、托腮、捧杯，最后是小图标的实际大小。
// 左半浅底、右半深底，边缘没去干净时在其中一种底色上看得出来。
func (b *built) sheet() (*image.NRGBA, error) {
	poses := []stillPose{{}, {eye: "happy", mouth: "open", arms: "wave"}, {eye: "sad", mouth: "sad", arms: "cover"}, {eye: "closed", arms: "hold"}, {arms: "think"}}
	const w, h = 510, 414
	out := image.NewNRGBA(image.Rect(0, 0, w*3, h*2))
	light, dark := [4]uint8{238, 240, 243, 255}, [4]uint8{28, 30, 34, 255}
	fill := func(r image.Rectangle, c [4]uint8) {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				copy(out.Pix[y*out.Stride+x*4:], c[:])
			}
		}
	}
	cell := func(i int) image.Rectangle {
		return image.Rect(i%3*w, i/3*h, (i%3+1)*w, (i/3+1)*h)
	}
	for i, p := range poses {
		r := cell(i)
		if i%2 == 0 {
			fill(r, light)
		} else {
			fill(r, dark)
		}
		im, err := b.draw(p)
		if err != nil {
			return nil, err
		}
		// 桌沿以下在台面后面，看不见
		desk := (int(deskY) + headroom) * scale
		im = resize(crop(im, box{0, 0, im.Rect.Dx(), desk}), w, w*desk/(340*scale))
		draw.Draw(out, r, im, image.Point{}, draw.Over)
	}
	last := cell(5)
	fill(last, light)
	fill(image.Rect(last.Min.X+w/2, last.Min.Y, last.Max.X, last.Max.Y), dark)
	x := last.Min.X + 20
	for side := range 2 {
		at := x + side*w/2
		for _, f := range []struct {
			name string
			size int
		}{{"avatar-head", 128}, {"avatar-small", 48}, {"avatar-small", 24}} {
			if b.files[f.name] == nil {
				continue
			}
			im, err := decode(b.files[f.name])
			if err != nil {
				return nil, err
			}
			draw.Draw(out, image.Rect(at, last.Min.Y+40, at+f.size, last.Min.Y+40+f.size), resize(im, f.size, f.size), image.Point{}, draw.Over)
			at += f.size + 10
		}
	}
	return out, nil
}
