package decision_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/decision"
)

func TestOf(t *testing.T) {
	for model, want := range map[string]*decision.Protocol{
		"jev-1.14.0":               decision.TypeSafe,
		"JEV-latest":               decision.TypeSafe,
		"gemini-decision-1":        decision.Gemini,
		" models/gemini-decision ": decision.Gemini,
		"bge-reranker":             nil,
		"":                         nil,
	} {
		assert.Same(t, want, decision.Of(model), model)
	}
}

// allow 是总是放行的同意 Gate（有 Gate 才会重试）。
var allow = decision.Options{Gate: func(context.Context) error { return nil }}

func questions() map[string]decision.Question {
	return map[string]decision.Question{
		"s": {Instructions: map[string]string{"memory": "甲"}, Levels: []string{"无关", "有用"}},
		"n": {Instructions: "是吗？", True: "是", False: "不是"},
	}
}

// TestTypeSafeWire：Bearer 鉴权、/v1/systemone、state 原样为对象、题目类型与 criteria 的编码；读出模型版本与计费 token。
func TestTypeSafeWire(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/systemone", r.URL.Path)
		assert.Equal(t, "Bearer k", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("x-goog-api-key"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "jev-1.14.0", body["model"])
		assert.Equal(t, map[string]any{"owner_question": "q"}, body["state"])
		qs := body["questions"].(map[string]any)
		assert.Equal(t, map[string]any{"type": "score", "instructions": map[string]any{"memory": "甲"}, "criteria": []any{"无关", "有用"}}, qs["s"])
		assert.Equal(t, map[string]any{"type": "noul", "instructions": "是吗？", "criteria": map[string]any{"true": "是", "false": "不是"}}, qs["n"])
		_, _ = io.WriteString(w, `{"model":"jev-1.14.0","answers":{"s":{"type":"score","score":0.7},"n":{"type":"noul","noul":0.2}},"usage":{"input_tokens":42}}`)
	}))
	defer srv.Close()
	res, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL+"/", "k", " jev-1.14.0", map[string]string{"owner_question": "q"}, questions(), allow)
	require.NoError(t, err)
	assert.Equal(t, decision.Result{Answers: map[string]float64{"s": 0.7, "n": 0.2}, Model: "jev-1.14.0", InputTokens: 42}, res)
}

// TestGeminiWire：x-goog-api-key、/v1beta/decisions、模型名加 models/、共享上下文放 input；state 不是字符串时不发请求。
func TestGeminiWire(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1beta/decisions", r.URL.Path)
		assert.Equal(t, "k", r.Header.Get("x-goog-api-key"))
		assert.Empty(t, r.Header.Get("Authorization"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "models/gemini-decision-1", body["model"])
		assert.Equal(t, "共享", body["input"])
		_, _ = io.WriteString(w, `{"answers":{"s":{"score":1},"n":{"noul":1}}}`)
	}))
	defer srv.Close()
	res, err := decision.Gemini.Ask(context.Background(), srv.Client(), srv.URL, "k", "models/gemini-decision-1", "共享", questions(), allow)
	require.NoError(t, err)
	assert.Equal(t, map[string]float64{"s": 1, "n": 1}, res.Answers)

	_, err = decision.Gemini.Ask(context.Background(), srv.Client(), srv.URL, "k", "gemini-decision-1", map[string]string{"a": "b"}, questions(), allow)
	require.Error(t, err)
	assert.EqualValues(t, 1, calls.Load())
}

// TestRejectsIncompleteAnswers：缺题、越界、类型不对的答案都使整批失败；错误里不带上游正文与密钥。
func TestRejectsIncompleteAnswers(t *testing.T) {
	for name, body := range map[string]string{
		"缺题":       `{"answers":{"s":{"score":1}}}`,
		"score 越界": `{"answers":{"s":{"score":1.2},"n":{"noul":0.5}}}`,
		"noul 越界":  `{"answers":{"s":{"score":1},"n":{"noul":-0.1}}}`,
		"类型不对":     `{"answers":{"s":{"noul":0.5},"n":{"noul":0.5}}}`,
		"不是 JSON":  `secret-key`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
			defer srv.Close()
			_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "secret-key", "jev-1.14.0", "s", questions(), allow)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret-key")
		})
	}
}

// TestTypeSafeRetries：429 / 529 按 retry-after-ms 等待后重试，最多重试 2 次；400 不重试；错误里不带上游正文。
func TestTypeSafeRetries(t *testing.T) {
	run := func(t *testing.T, statuses ...int) (int32, error) {
		t.Helper()
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			i := int(n.Add(1)) - 1
			if i < len(statuses) {
				w.Header().Set("retry-after-ms", "5")
				w.WriteHeader(statuses[i])
				_, _ = io.WriteString(w, `{"error":"secret-key"}`)
				return
			}
			_, _ = io.WriteString(w, `{"answers":{"s":{"score":1},"n":{"noul":0}}}`)
		}))
		defer srv.Close()
		_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "secret-key", "jev-1.14.0", "s", questions(), allow)
		return n.Load(), err
	}
	n, err := run(t, http.StatusTooManyRequests, 529)
	require.NoError(t, err)
	assert.EqualValues(t, 3, n, "两次可重试的失败之后成功")

	n, err = run(t, 503, 503, 503)
	var se *decision.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 503, se.Status)
	assert.EqualValues(t, 3, n, "最多重试 2 次")
	assert.NotContains(t, err.Error(), "secret-key")

	n, err = run(t, http.StatusBadRequest)
	require.Error(t, err)
	assert.EqualValues(t, 1, n, "400 不重试")
}

// TestRetryAfterBeyondBudget：上游要求的等待超过剩余预算时不再等，直接失败；Gemini 不重试。
func TestRetryAfterBeyondBudget(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	start := time.Now()
	_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "k", "jev-1.14.0", "s", questions(), allow)
	var se *decision.StatusError
	require.True(t, errors.As(err, &se))
	assert.EqualValues(t, 1, n.Load())
	assert.Less(t, time.Since(start), 2*time.Second)

	_, err = decision.Gemini.Ask(context.Background(), srv.Client(), srv.URL, "k", "gemini-decision-1", "s", questions(), allow)
	require.Error(t, err)
	assert.EqualValues(t, 2, n.Load(), "Gemini 不重试")
}

// TestNoRedirect：不跟随重定向，题目不会被重放到别的主机。
func TestNoRedirect(t *testing.T) {
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "k", "jev-1.14.0", "s", questions(), allow)
	require.Error(t, err)
	assert.False(t, hit.Load())
	assert.True(t, strings.Contains(err.Error(), "307"))
}

// TestGateBeforeEveryAttempt：每次外发之前都过 Gate；收到 429 之后撤回同意，重试不再发出，返回 Gate 的错误。
func TestGateBeforeEveryAttempt(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("retry-after-ms", "5")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	revoked := errors.New("已撤回")
	var checks atomic.Int32
	gate := decision.Options{Gate: func(context.Context) error {
		if checks.Add(1) > 1 {
			return revoked
		}
		return nil
	}}
	_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "k", "jev-1.14.0", "s", questions(), gate)
	require.ErrorIs(t, err, revoked)
	assert.EqualValues(t, 1, sent.Load(), "撤回之后不再外发")
	assert.EqualValues(t, 2, checks.Load())
}

// TestNoGateNoRetry：没有 Gate 时只发一次（适配器没有同意来源，不能在重试前重新判定）。
func TestNoGateNoRetry(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("retry-after-ms", "5")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	_, err := decision.TypeSafe.Ask(context.Background(), srv.Client(), srv.URL, "k", "jev-1.14.0", "s", questions(), decision.Options{})
	var se *decision.StatusError
	require.ErrorAs(t, err, &se)
	assert.EqualValues(t, 1, sent.Load())
}
