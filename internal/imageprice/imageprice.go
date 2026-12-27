// Package imageprice 按官方标价估算一次出图的花费：图片接口只回 token，不回金额。
package imageprice

// rate 是每百万 token 的美元价。
type rate struct{ textIn, imageIn, out float64 }

// gptImage 是 GPT Image 2 / 2.5 / 2.6 的标准档价（三代相同，输出只有图片）：
// https://developers.openai.com/api/docs/pricing ，2026-12-27 核对。
var gptImage = rate{textIn: 5, imageIn: 8, out: 30}

// rates 只列核对过标价的型号；表里没有的不估，界面写「没有标价」。
var rates = map[string]rate{
	"gpt-image-2":            gptImage,
	"gpt-image-2.5-flare":    gptImage,
	"gpt-image-2.5-sunburst": gptImage,
	"gpt-image-2.6-flare":    gptImage,
	"gpt-image-2.6-sunburst": gptImage,
}

// Tokens 是一次出图的用量。
type Tokens struct {
	Input, Output float64
	// ImageInput 是 Input 里图片占的部分；nil = 接口没分开。
	ImageInput *float64
}

// USD 估算花费；model 没有标价时 ok 为假。输入没分开时全按图片算：带参考图时文字只占零头，不带时整个输入就是零头。
func USD(model string, t Tokens) (usd float64, ok bool) {
	r, ok := rates[model]
	if !ok {
		return 0, false
	}
	image := t.Input
	if t.ImageInput != nil {
		image = min(max(*t.ImageInput, 0), t.Input)
	}
	return (image*r.imageIn + (t.Input-image)*r.textIn + t.Output*r.out) / 1e6, true
}
