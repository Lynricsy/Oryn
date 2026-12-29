package charmaker

import (
	"encoding/base64"
	"image"
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeLossyWebP(t *testing.T) {
	// 自制 7×3 黑白橙蓝色条，末行青色。两张的 VP8 数据相同，第二张另有渐变透明度。
	// 参照值由 libwebp 1.6.0 解码，覆盖黑白端点、色块交界和奇数宽高的右下角。
	const pixels = "VlA4IJQAAADwAwCdASoHAAMAAAACJbACdLoB+AH6gf0BAAHodlKA/gH4qlKz9HAAAP73cP/z/v/MefZ/+/Qp73/vEcMW5Ff/xcv/vV/+nFgD/5PyPr/4/Ap+AFZ/7URbPXk7xO/fdZt2BEo25Baj/5cn/gL/f8qDMof0I//wlW/wa/9sn/u/TMyfCd/nHtu0tZVcXFB14n/7AsAA"
	for _, tc := range []struct {
		header string
		alpha  bool
	}{
		{"UklGRqAAAABXRUJQ", false},
		{"UklGRtAAAABXRUJQVlA4WAoAAAAQAAAABgAAAgAAQUxQSBYAAAAAeIuescTX6niLnrHE1+p4i56xxNfq", true},
	} {
		data, err := base64.StdEncoding.DecodeString(tc.header + pixels)
		require.NoError(t, err)
		im, err := decode(data)
		require.NoError(t, err)
		for _, p := range []struct {
			x, y    int
			r, g, b uint8
		}{
			{0, 0, 0, 0, 0}, {2, 0, 255, 255, 255}, {4, 0, 220, 160, 119},
			{5, 1, 183, 171, 171}, {6, 2, 100, 182, 211},
		} {
			a := uint8(255)
			if tc.alpha {
				a = uint8(120 + p.x*19)
			}
			assert.Equal(t, color.NRGBA{R: p.r, G: p.g, B: p.b, A: a}, im.NRGBAAt(p.x, p.y), "alpha=%t at %d,%d", tc.alpha, p.x, p.y)
		}
	}
}

func TestDecodeLosslessPixels(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	im.SetNRGBA(0, 0, color.NRGBA{R: 251, G: 231, B: 215, A: 123})
	im.SetNRGBA(1, 0, color.NRGBA{R: 17, G: 19, B: 21, A: 255})
	for _, encode := range []func(*image.NRGBA) ([]byte, error){lossless, encodePNG} {
		data, err := encode(im)
		require.NoError(t, err)
		got, err := decode(data)
		require.NoError(t, err)
		assert.Equal(t, im.Pix, got.Pix)
	}
}
