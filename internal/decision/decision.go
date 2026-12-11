// Package decision 实现判断模型（Gemini Decisions、TypeSafe Jev 这类不生成文本、只对类型化问题给出校准概率的模型）
// 的调用协议，工程记忆的重排适配器（cmd/decision-rerank）与助手记忆的召回重排（internal/ownermem）共用。
//
// 协议按模型名认出（Of）：
//   - jev-*：TypeSafe System One，`POST <base>/v1/systemone`，`Authorization: Bearer`，请求体 `{model, state, questions}`；
//     state 可以是字符串或 JSON 对象。调用方给了同意 Gate 时，按 TypeSafe SDK 的默认策略重试 408 / 429 / 5xx 与网络错误，
//     每次重试前重新过 Gate（见 Options）。
//   - gemini-decision*：Gemini Decisions，`POST <base>/v1beta/decisions`，`x-goog-api-key`，请求体
//     `{model: "models/<名>", input, questions}`；input 只能是字符串。不重试（配额按月计，429 多半是额度用尽）。
package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Protocol 是一种判断模型接口协议。
type Protocol struct {
	// Name 是协议名（typesafe / gemini）。
	Name string
	// Host 是官方上游主机；本机适配器转发出去时，AI 数据同意按它认接收方。
	Host string
	path string
	// stringState 为真时 state 必须是字符串（Gemini 的 input）
	stringState bool
	// attempt 是单次尝试的超时，budget 是含重试与等待的总预算，retries 是最多重试次数。
	attempt, budget time.Duration
	retries         int
}

var (
	// TypeSafe 是 TypeSafe System One（Jev）。单次 5 秒、总预算 8 秒、最多重试 2 次：召回是交互式的，
	// 预算用完由调用方退回召回原序（TypeSafe 官方 SDK 默认重试 2 次，社区实测不设总预算时会挂在重试上几分钟）。
	TypeSafe = &Protocol{Name: "typesafe", Host: "api.typesafe.ai", path: "/v1/systemone", attempt: 5 * time.Second, budget: 8 * time.Second, retries: 2}
	// Gemini 是 Gemini Decisions。单次 30 秒，不重试。
	Gemini = &Protocol{Name: "gemini", Host: "generativelanguage.googleapis.com", path: "/v1beta/decisions", stringState: true, attempt: 30 * time.Second, budget: 30 * time.Second}
)

// Of 按模型名认出协议：jev-* 为 TypeSafe，gemini-decision* 为 Gemini；认不出时为 nil。
func Of(model string) *Protocol {
	m := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "models/")
	switch {
	case strings.HasPrefix(m, "jev"):
		return TypeSafe
	case strings.HasPrefix(m, "gemini-decision"):
		return Gemini
	}
	return nil
}

// BaseURL 是协议的官方上游根地址。
func (p *Protocol) BaseURL() string { return "https://" + p.Host }

// Question 是一道题。Levels 非空时是 score 题（从低到高的档位，至少 2 个），答案是 0 到 len(Levels)−1 的期望分；
// Levels 为空时是 noul 题，答案是「是」的概率，True / False 是可省的判定说明。Instructions 是字符串或可编码为 JSON 的对象。
type Question struct {
	Instructions any
	Levels       []string
	True, False  string
}

// MarshalJSON 编码为接口的题目格式。
func (q Question) MarshalJSON() ([]byte, error) {
	type noulCriteria struct {
		True  string `json:"true,omitempty"`
		False string `json:"false,omitempty"`
	}
	wire := struct {
		Type         string `json:"type"`
		Instructions any    `json:"instructions"`
		Criteria     any    `json:"criteria,omitempty"`
	}{Type: "noul", Instructions: q.Instructions}
	switch {
	case len(q.Levels) > 0:
		wire.Type, wire.Criteria = "score", q.Levels
	case q.True != "" || q.False != "":
		wire.Criteria = noulCriteria{q.True, q.False}
	}
	return json.Marshal(wire)
}

// Result 是一次判断的结果：Answers 按题名给出答案；Model 是实际作答的模型版本、InputTokens 是计费的输入 token（上游给出时）。
type Result struct {
	Answers     map[string]float64
	Model       string
	InputTokens int
}

// StatusError 是上游返回的非 200 状态。不含上游正文：正文可能回显密钥或候选内容。
type StatusError struct{ Status int }

func (e *StatusError) Error() string { return fmt.Sprintf("判断模型返回 %d", e.Status) }

// errRetryable 标记一次尝试的失败可以重试（网络错误、单次超时）。
var errRetryable = errors.New("可重试")

// maxResponse 是应答正文上限。
const maxResponse = 4 << 20

// Options 是一次调用的可选项。
type Options struct {
	// Gate 在每次发出请求之前调用（首发与每次重试都调，AI 数据同意的撤回对下一次外发立即生效）；返回错误时不发送，
	// Ask 原样返回这个错误。没有 Gate 时只发一次、不重试：调用方只能在别处为这一次外发判定同意（例如工程记忆的
	// 重排适配器，同意只在记忆中转那一层判定，适配器的外发必须落在那次判定之内）。
	Gate func(context.Context) error
}

// Ask 向 baseURL 上的判断模型提问。任何一题缺答案、类型不对或越界都使整批失败，不返回部分结果。
// 错误不包含上游正文、密钥或题目内容；不跟随重定向（重定向会把题目原样重放到未经同意判定的主机）。
func (p *Protocol) Ask(ctx context.Context, client *http.Client, baseURL, key, model string, state any, questions map[string]Question, opts Options) (Result, error) {
	for id, q := range questions {
		if len(q.Levels) == 1 {
			return Result{}, fmt.Errorf("题目 %s 的评分档位不足", id)
		}
	}
	body, err := p.encode(model, state, questions)
	if err != nil {
		return Result{}, err
	}
	retries := p.retries
	if opts.Gate == nil {
		retries = 0
	}
	guarded := *client
	guarded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	url := strings.TrimRight(baseURL, "/") + p.path
	for attempt := 0; ; attempt++ {
		if opts.Gate != nil {
			if err := opts.Gate(ctx); err != nil {
				return Result{}, err
			}
		}
		res, wait, err := p.once(ctx, &guarded, url, key, body, questions)
		if err == nil {
			return res, nil
		}
		if attempt >= retries || !retryable(err) {
			return Result{}, err
		}
		if wait <= 0 {
			// 0.5 秒起倍增、上限 5 秒，随机减去至多 25%（TypeSafe SDK 的默认退避）
			wait = time.Duration(float64(min(500*time.Millisecond<<attempt, 5*time.Second)) * (1 - 0.25*rand.Float64()))
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= wait {
			return Result{}, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Result{}, err
		case <-timer.C:
		}
	}
}

func retryable(err error) bool {
	if errors.Is(err, errRetryable) {
		return true
	}
	var se *StatusError
	return errors.As(err, &se) && (se.Status == http.StatusRequestTimeout || se.Status == http.StatusTooManyRequests || se.Status >= 500)
}

func (p *Protocol) encode(model string, state any, questions map[string]Question) ([]byte, error) {
	model = strings.TrimSpace(model)
	var wire any
	if p.stringState {
		input, ok := state.(string)
		if !ok {
			return nil, fmt.Errorf("%s 协议的共享上下文必须是字符串", p.Name)
		}
		wire = struct {
			Model     string              `json:"model"`
			Input     string              `json:"input"`
			Questions map[string]Question `json:"questions"`
		}{"models/" + strings.TrimPrefix(model, "models/"), input, questions}
	} else {
		wire = struct {
			Model     string              `json:"model"`
			State     any                 `json:"state"`
			Questions map[string]Question `json:"questions"`
		}{model, state, questions}
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("编码判断模型请求失败")
	}
	return body, nil
}

// once 发一次请求；wait 是上游通过 Retry-After / retry-after-ms 要求的等待（没有时为 0）。
func (p *Protocol) once(ctx context.Context, client *http.Client, url, key string, body []byte, questions map[string]Question) (res Result, wait time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, p.attempt)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Result{}, 0, fmt.Errorf("判断模型地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if p == Gemini {
		req.Header.Set("x-goog-api-key", key)
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{}, 0, fmt.Errorf("判断模型超时：%w", errRetryable)
		}
		return Result{}, 0, fmt.Errorf("判断模型不可达或请求已取消：%w", errRetryable)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponse))
		return Result{}, retryAfter(resp.Header), &StatusError{resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return Result{}, 0, fmt.Errorf("判断模型响应读取失败或过大")
	}
	var out struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Score *float64 `json:"score"`
			Noul  *float64 `json:"noul"`
		} `json:"answers"`
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, 0, fmt.Errorf("判断模型响应不是有效 JSON")
	}
	res = Result{Answers: make(map[string]float64, len(questions)), Model: out.Model, InputTokens: out.Usage.InputTokens}
	for id, q := range questions {
		a := out.Answers[id]
		v, top := a.Noul, 1.0
		if len(q.Levels) > 0 {
			v, top = a.Score, float64(len(q.Levels)-1)
		}
		if v == nil || *v < 0 || *v > top {
			return Result{}, 0, fmt.Errorf("判断模型应答缺少 %s 的答案或答案越界", id)
		}
		res.Answers[id] = *v
	}
	return res, 0, nil
}

// retryAfter 解析 retry-after-ms（毫秒）与 Retry-After（秒数或 HTTP 日期）；没有或解析不了时为 0。
func retryAfter(h http.Header) time.Duration {
	if ms, err := strconv.ParseFloat(h.Get("retry-after-ms"), 64); err == nil && ms > 0 {
		return time.Duration(ms * float64(time.Millisecond))
	}
	v := h.Get("Retry-After")
	if s, err := strconv.ParseFloat(v, 64); err == nil && s > 0 {
		return time.Duration(s * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}
