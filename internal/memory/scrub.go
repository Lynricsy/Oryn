package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// 记忆内容的脱敏。记忆服务自己保存原文，再把它发给模型、嵌入与重排的上游，所以有三道关口，用同一套规则：
//   - 写入与查询：发往 Hindsight 的请求体（记忆网关与控制面自己的调用，见 Hindsight.call 与 gwReq.readBody）；
//   - 读出：Hindsight 的应答（召回、反思、心智模型会进 agent 与助手的上下文，再发给它们的模型）；
//   - 外发：中转出口（relay.go）。Hindsight 里更早写入的原文与排队的任务只能在这里拦。
//
// 读不到密钥库时三道关口都不放行，不退回只按格式或发原文。

// KnownSecrets 是已知密钥集合（secrets.Known）：现有的密钥与换掉、删除了的旧值。
type KnownSecrets interface {
	Load(ctx context.Context) (*secrets.KnownSet, error)
	Rev() int64
}

const (
	// scrubLabel 是占位符里的标签：不带出密钥名。
	scrubLabel = "credential"
	// scrubRetry 是读密钥库失败后多久内直接沿用失败结果，不逐个请求重试。
	scrubRetry = time.Second
)

// errScrub 是读不到密钥库时的错误。用 503：Core 的 outbox 遇到它会留着待写的记忆以后重发（4xx 会被它隔离掉）。
var errScrub = &Error{Status: http.StatusServiceUnavailable, Code: "memory_redaction_unavailable",
	Message: "读不到密钥库，没法检查内容里有没有密钥，记忆暂停收发；恢复后自动继续"}

// redactor 返回与密钥库一致的脱敏器；读不到密钥库时返回 errScrub。
func (s *Service) redactor(ctx context.Context) (*redact.Redactor, error) {
	k := s.cfg.Secrets
	s.redMu.Lock()
	defer s.redMu.Unlock()
	if k == nil {
		if s.red == nil {
			s.red = redact.New(nil).With(scrubLabel, nil)
		}
		return s.red, nil
	}
	if s.red != nil && s.redRev == k.Rev() {
		return s.red, nil
	}
	if s.redErr != nil && time.Since(s.redFailed) < scrubRetry {
		return nil, errScrub
	}
	set, err := k.Load(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.redErr == nil {
			slog.Warn("记忆暂停收发：读不到密钥库", "err", err)
		}
		s.red, s.redErr, s.redFailed = nil, err, time.Now()
		return nil, errScrub
	}
	if s.redErr != nil {
		slog.Info("记忆恢复收发：密钥库可读")
	}
	s.red, s.redRev, s.redErr = set.Redactor.With(scrubLabel, nil), set.Rev, nil
	return s.red, nil
}

// ScrubText 遮掉一段文本里的密钥；读不到密钥库时返回错误，调用方不得改发原文。
func (s *Service) ScrubText(ctx context.Context, text string) (string, error) {
	red, err := s.redactor(ctx)
	if err != nil {
		return "", err
	}
	return red.Text(text), nil
}

// scrubJSON 遮掉一段 JSON 里的密钥（不是合法 JSON 时按文本处理）。
func (s *Service) scrubJSON(ctx context.Context, raw []byte) ([]byte, error) {
	red, err := s.redactor(ctx)
	if err != nil {
		return nil, err
	}
	out, _ := red.RawJSON(raw)
	return out, nil
}

// scrubOutbound 遮掉中转请求体里的密钥。除 scrubJSON 的规则外还认被切开的私钥：Hindsight 按约 3000 字切块，更早写入的
// 私钥可能只剩中段或尾段，没有首行可认。
func (s *Service) scrubOutbound(ctx context.Context, raw []byte) ([]byte, error) {
	out, err := s.scrubJSON(ctx, raw)
	if err != nil || !keyRun.Match(out) && !keyTail.Match(out) {
		return out, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(eachString(v, maskKeyParts))
}

const (
	scrubMark = "[REDACTED:" + scrubLabel + "]"
	// brk 是行间的换行：真的换行，或嵌在文本里的 JSON 写成的 `\n`。
	brk = `(?:\\+[rn]|\s)+`
)

var (
	// keyRun 是连续两行以上等宽的 base64（PEM 每行 64 字，OpenSSH 70，MIME 76）。
	keyRun = regexp.MustCompile(`(?:[A-Za-z0-9+/]{60,76}` + brk + `){2,}(?:[A-Za-z0-9+/]+={0,2})?`)
	// keyTail 是没有首行的私钥尾段。
	keyTail = regexp.MustCompile(`(?:[A-Za-z0-9+/]{1,76}={0,2}` + brk + `)*-----END [A-Z ]*PRIVATE KEY-----`)
)

func maskKeyParts(s string) string {
	s = keyTail.ReplaceAllString(s, scrubMark)
	return keyRun.ReplaceAllStringFunc(s, func(m string) string {
		if strings.IndexFunc(m, notHex) < 0 {
			return m // 一列哈希值
		}
		return scrubMark
	})
}

func notHex(c rune) bool {
	return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\\')
}

// eachString 对解码后的 JSON 里每个字符串值调用 f。
func eachString(v any, f func(string) string) any {
	switch t := v.(type) {
	case string:
		return f(t)
	case []any:
		for i := range t {
			t[i] = eachString(t[i], f)
		}
	case map[string]any:
		for k := range t {
			t[k] = eachString(t[k], f)
		}
	}
	return v
}

// opaque 报告对话请求里有没有没法检查的内容（图片、音视频、文件）。Oryn 不往记忆里写附件，出现就不外发。
func opaque(body []byte) bool {
	var m struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(body, &m) != nil {
		return false // 不是 JSON 对象，由后面的改写拒绝
	}
	part := func(raw json.RawMessage) bool {
		var parts []struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &parts) != nil {
			return false
		}
		for _, p := range parts {
			var inner []struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(p.Content, &inner)
			if media(p.Type) {
				return true
			}
			for _, q := range inner {
				if media(q.Type) {
					return true
				}
			}
		}
		return false
	}
	for _, x := range m.Messages {
		if part(x.Content) {
			return true
		}
	}
	return part(m.Input)
}

func media(typ string) bool {
	switch typ {
	case "image", "image_url", "input_image",
		"audio", "audio_url", "input_audio",
		"video", "video_url", "input_video", "input_video_reference",
		"file", "file_url", "input_file", "document":
		return true
	}
	return false
}
