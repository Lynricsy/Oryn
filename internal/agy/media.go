package agy

import (
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

// maxMediaChars 是一次请求（含重发的历史）里音频、视频与 PDF 的 base64 总长上限。与 omp 每次请求的音视频上限相同
// （它超出时先丢最旧的），也低于 agy 开始自行降级的 24 MiB。图片不计，只受请求体上限约束。
const maxMediaChars = 20 << 20

// mediaError 是 validateMedia 拒绝请求的原因。msg 只有固定文案与位置，不带请求内容。
type mediaError struct {
	status int
	code   string
	msg    string
}

func (e *mediaError) Error() string { return e.msg }

// validateMedia 在开始上游请求之前检查全部消息的内容段：类型认得、媒体内嵌且是合法的 base64、总量不超限。返回的错误都是
// *mediaError。图片沿用原来的宽松处理。
func validateMedia(req *conv.ChatRequest) error {
	total := 0
	for i, m := range req.Messages {
		for j, p := range m.Content.Parts {
			reject := func(why string) error {
				return &mediaError{http.StatusBadRequest, "invalid_media", fmt.Sprintf("messages[%d].content[%d]：%s", i, j, why)}
			}
			switch p.Type {
			case "text", "image_url":
				continue
			case "refusal":
				if m.Role == conv.RoleAssistant {
					continue
				}
				return reject("不支持的内容类型")
			case conv.PartAudio, conv.PartVideo, conv.PartFile:
			default:
				return reject("不支持的内容类型")
			}
			// 其它角色的正文只取文本，放行会让附件无声丢失
			if m.Role != conv.RoleUser && m.Role != conv.RoleTool {
				return reject("音频、视频与文件只能出现在 user 或 tool 消息里")
			}
			b, err := p.MediaBlock()
			if err != nil {
				return reject(err.Error())
			}
			if !b.IsMedia() {
				continue // 已换成说明文字，不会送出
			}
			if total += len(b.Data); total > maxMediaChars {
				return &mediaError{http.StatusRequestEntityTooLarge, "media_too_large",
					fmt.Sprintf("音频、视频与 PDF 的 base64 总量超过 %d MiB", maxMediaChars>>20)}
			}
			if !validBase64(b.Data) {
				return reject(conv.ErrMediaMalformed.Error())
			}
		}
	}
	return nil
}

// validBase64 报告 s 是不是带填充的标准 base64，不解码。
func validBase64(s string) bool {
	n := len(s)
	if n == 0 || n%4 != 0 {
		return false
	}
	for range 2 {
		if s[n-1] == '=' {
			n--
		}
	}
	for i := range n {
		if !base64Chars[s[i]] {
			return false
		}
	}
	return true
}

var base64Chars = func() (t [256]bool) {
	for _, c := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/") {
		t[c] = true
	}
	return t
}()

// mediaBlocks 把 conv 的中性块转成 ACP 内容块。音频、视频与 PDF 只在模型认得（conv.MediaInputs）且当前连接握手时声明了能力
// 才送原件，否则换成说明文字：名单是落库的，agy 降级后会过期，所以这里按 caps 再判一次。
// model 是名单里的 id（不带档位）。agy 从同一版起支持音频块与内嵌的视频 / PDF；embeddedContext 更早就为真，单独不能当判据。
func mediaBlocks(blocks []conv.Block, caps acp.AgentCapabilities, model string) []acp.ContentBlock {
	audio := caps.PromptCapabilities.Audio && conv.MediaInputs(model)
	embedded := audio && caps.PromptCapabilities.EmbeddedContext
	out := make([]acp.ContentBlock, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case conv.BlockText:
			out = append(out, acp.TextBlock(b.Text))
		case conv.BlockImage:
			out = append(out, acp.ImageBlock(b.MimeType, b.Data))
		case conv.BlockAudio:
			if audio {
				out = append(out, acp.AudioBlock(b.MimeType, b.Data))
			} else {
				out = append(out, omittedMedia(b.MimeType, "the current model or Antigravity version cannot read it"))
			}
		case conv.BlockVideo, conv.BlockFile:
			if embedded {
				out = append(out, acp.BlobBlock(mediaURI(b), b.MimeType, b.Data))
			} else {
				out = append(out, omittedMedia(b.MimeType, "the current model or Antigravity version cannot read it"))
			}
		}
	}
	return out
}

// withoutMedia 把已转好的音频与内嵌资源换成说明文字，agy 拒收附件时用它再发一次；replaced 报告有没有换掉东西。blocks 不变。
func withoutMedia(blocks []acp.ContentBlock) (out []acp.ContentBlock, replaced bool) {
	out = make([]acp.ContentBlock, len(blocks))
	for i, b := range blocks {
		switch {
		case b.Type == "audio":
			b, replaced = omittedMedia(b.MimeType, "Antigravity rejected it"), true
		case b.Type == "resource" && b.Resource != nil && b.Resource.Blob != "":
			b, replaced = omittedMedia(b.Resource.MimeType, "Antigravity rejected it"), true
		}
		out[i] = b
	}
	return out, replaced
}

// omittedMedia 是代替附件的说明文字，让模型知道有东西没看到。
func omittedMedia(mime, why string) acp.ContentBlock {
	return acp.TextBlock("[" + mime + " attachment omitted: " + why + "]")
}

// mediaURI 是内嵌资源的地址：由内容摘要得出，不含文件名与真实路径，免得泄露路径或引模型去读本地文件。
func mediaURI(b conv.Block) string {
	ext := map[string]string{"video/mp4": ".mp4", "video/webm": ".webm", "application/pdf": ".pdf"}[b.MimeType]
	sum := b.MediaDigest()
	return "attachment:///" + hex.EncodeToString(sum[:8]) + ext
}
