package charmaker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"time"

	"github.com/Lynricsy/Oryn/internal/imageprice"
)

const (
	// quality 是出图的档位：试做时 medium 和 high 肉眼分不出，贵一倍多。
	quality = "medium"
	// paintTimeout 是一次出图最多等多久；平时 20 到 40 秒。
	paintTimeout = 5 * time.Minute
	// maxReply 是一次出图的响应上限：一张 1536×1024 的 PNG 编成 base64 约 3 MB。
	maxReply = 32 << 20
)

// Model 是出图用的模型。Forward 接 OpenAI 图片接口的原生路径。
type Model struct {
	Provider, ID string
	Forward      http.Handler
}

// receipt 是一次出图的用量，出错时也要记。
type receipt struct {
	stop          string // stop、error（没收费）、unknown（没拿到结果，不知道收没收费）
	input, output int64
	usd           float64
	priced        bool
	took          time.Duration
}

// refusedError 是图片服务拒绝画：题材或点名的角色不能画。重试没有用，要先告诉主人。
type refusedError struct{ msg string }

func (e *refusedError) Error() string { return "the image service refused to draw this: " + e.msg }

// brokenError 是换几次也不会好的错误：密钥不对、模型不存在。
type brokenError struct{ msg string }

func (e *brokenError) Error() string { return "the image service returned an error: " + e.msg }

// paint 出一张透明底图。返回的 receipt 总是有效；上下文取消时错误是 ctx.Err()。
func (m Model) paint(ctx context.Context, s shot) ([]byte, receipt, error) {
	start := time.Now()
	r := receipt{stop: "unknown"}
	body, kind, err := form(m.ID, s)
	if err != nil {
		return nil, receipt{stop: "error"}, err
	}
	ctx, cancel := context.WithTimeout(ctx, paintTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/images/edits", bytes.NewReader(body))
	if err != nil {
		return nil, receipt{stop: "error"}, err
	}
	req.Header.Set("Content-Type", kind)
	rec := &reply{header: http.Header{}}
	m.Forward.ServeHTTP(rec, req)
	r.took = time.Since(start)
	if err := ctx.Err(); err != nil {
		return nil, r, err
	}
	var out struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
		Usage *struct {
			Input   int64 `json:"input_tokens"`
			Output  int64 `json:"output_tokens"`
			Details *struct {
				Image float64 `json:"image_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
		Error *struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	bad := json.Unmarshal(rec.buf.Bytes(), &out)
	if out.Usage != nil {
		r.input, r.output = out.Usage.Input, out.Usage.Output
		t := imageprice.Tokens{Input: float64(r.input), Output: float64(r.output)}
		if out.Usage.Details != nil {
			t.ImageInput = &out.Usage.Details.Image
		}
		r.usd, r.priced = imageprice.USD(m.ID, t)
	}
	if rec.status >= 300 {
		r.stop = "error"
		msg, code := http.StatusText(rec.status), ""
		if out.Error != nil {
			msg, code = out.Error.Message, fmt.Sprint(out.Error.Code)
		}
		switch {
		case code == "moderation_blocked" || code == "content_policy_violation":
			return nil, r, &refusedError{msg}
		case rec.status == http.StatusTooManyRequests || rec.status == http.StatusRequestTimeout || rec.status >= 500:
			return nil, r, fmt.Errorf("image service: %d %s", rec.status, msg)
		}
		return nil, r, &brokenError{fmt.Sprintf("%d %s", rec.status, msg)}
	}
	if bad != nil || rec.over || len(out.Data) == 0 {
		return nil, r, errors.New("image service: the reply carries no picture")
	}
	r.stop = "stop"
	data, err := base64.StdEncoding.DecodeString(out.Data[0].B64)
	return data, r, err
}

func form(model string, s shot) (body []byte, kind string, err error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, f := range [][2]string{{"model", model}, {"prompt", s.prompt}, {"size", s.size}, {"quality", quality}, {"background", "transparent"}, {"output_format", "png"}} {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, "", err
		}
	}
	for i, im := range s.images {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image[]"; filename="%d.png"`, i+1))
		h.Set("Content-Type", http.DetectContentType(im))
		p, err := w.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := p.Write(im); err != nil {
			return nil, "", err
		}
	}
	err = w.Close()
	return b.Bytes(), w.FormDataContentType(), err
}

// reply 收下转发器写出的响应。
type reply struct {
	header http.Header
	status int
	buf    bytes.Buffer
	over   bool
}

func (r *reply) Header() http.Header { return r.header }

func (r *reply) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *reply) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if r.buf.Len()+len(p) > maxReply {
		r.over = true
		return 0, io.ErrShortWrite
	}
	return r.buf.Write(p)
}

func (r *reply) Flush() {}

// typicalUSD 是出一张图层大约多少钱：试做时每张输入约 1,700 个 token（参考图占九成）、输出 1,132 个，另有一成重画。
func typicalUSD(model string, layers int) (float64, bool) {
	image := 1536.
	usd, ok := imageprice.USD(model, imageprice.Tokens{Input: 1750, Output: 1132, ImageInput: &image})
	return usd * float64(layers) * 1.15, ok
}
