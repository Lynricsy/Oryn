package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lynricsy/Oryn/internal/decision"
)

func fixed(u string) upstreams { return func(*decision.Protocol) string { return u } }

func TestRerankPreservesCandidateIndices(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-only-key" || r.Header.Get("Authorization") != "" {
			t.Error("判断请求未使用独立的 Google 鉴权头")
		}
		var body struct {
			Model     string `json:"model"`
			Input     string `json:"input"`
			Questions map[string]struct {
				Instructions string `json:"instructions"`
			} `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "models/gemini-decision-1" || !strings.Contains(body.Input, "部署目录") || !strings.Contains(body.Questions["f1"].Instructions, "/root/Oryn") {
			t.Errorf("问题与候选映射错误：%+v", body)
		}
		_, _ = io.WriteString(w, `{"answers":{"f0":{"score":0.3},"f1":{"score":3},"f2":{"score":3}}}`)
	}))
	defer upstream.Close()
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"gemini-decision-1","query":"部署目录","documents":["无关","/root/Oryn","同分候选"],"top_n":2}`))
	r.Header.Set("Authorization", "Bearer test-only-key")
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Results []result `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 2 || out.Results[0] != (result{Index: 1, Score: 1}) || out.Results[1] != (result{Index: 2, Score: 1}) {
		t.Fatalf("排序、原始索引或 top_n 错误：%+v", out.Results)
	}
}

func TestRerankRejectsIncompleteScoresAndHidesUpstreamSecrets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"缺少候选", http.StatusOK, `{"answers":{"f0":{"score":3}}}`},
		{"分数越界", http.StatusOK, `{"answers":{"f0":{"score":4},"f1":{"score":1}}}`},
		{"上游报错含凭据", http.StatusTooManyRequests, `{"error":"test-only-key"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"gemini-decision-1","query":"问题","documents":["甲","乙"]}`))
			r.Header.Set("Authorization", "Bearer test-only-key")
			w := httptest.NewRecorder()
			rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
			if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "test-only-key") {
				t.Fatalf("不得用不完整打分伪装成功或回显密钥：HTTP %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestRerankWithoutKeyNeverCallsUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("未经鉴权的请求不得调用上游")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"gemini-decision-1","query":"问题","documents":["甲"]}`))
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("缺少密钥应返回 401，实际 %d", w.Code)
	}
}

// TestJevChunksAndKeepsIndices：jev-* 走 /v1/systemone（Bearer），候选写在各自题目的 instructions 里；
// 超过每块上限时切块并发，合并后按原索引给分、排序、截 top_n。
func TestJevChunksAndKeepsIndices(t *testing.T) {
	var mu sync.Mutex
	var sizes []int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer test-only-key" || r.Header.Get("x-goog-api-key") != "" {
			t.Errorf("Jev 请求的路径或鉴权头错误：%s", r.URL.Path)
		}
		var body struct {
			Model     string            `json:"model"`
			State     map[string]string `json:"state"`
			Questions map[string]struct {
				Instructions map[string]string `json:"instructions"`
			} `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body.Model != "jev-1.14.0" || body.State["query"] != "部署目录" || body.State["rules"] == "" {
			t.Errorf("model 或 state 错误：%+v", body)
		}
		answers := map[string]any{}
		for id, q := range body.Questions {
			score := 0.0
			if q.Instructions["memory"] == "doc-149" {
				score = 3
			}
			answers[id] = map[string]any{"type": "score", "score": score}
		}
		mu.Lock()
		sizes = append(sizes, len(body.Questions))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "jev-1.14.0", "answers": answers})
	}))
	defer upstream.Close()
	docs := make([]string, 150)
	for i := range docs {
		docs[i] = fmt.Sprintf("doc-%d", i)
	}
	raw, _ := json.Marshal(map[string]any{"model": "jev-1.14.0", "query": "部署目录", "documents": docs, "top_n": 3})
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(string(raw)))
	r.Header.Set("Authorization", "Bearer test-only-key")
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Results []result `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 3 || out.Results[0] != (result{Index: 149, Score: 1}) || out.Results[1].Index != 0 || out.Results[2].Index != 1 {
		t.Fatalf("排序、原始索引或 top_n 错误：%+v", out.Results)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sizes) != 2 || sizes[0]+sizes[1] != 150 || max(sizes[0], sizes[1]) != jevChunkDocs {
		t.Fatalf("应按 %d 条一块切成两块：%v", jevChunkDocs, sizes)
	}
}

// TestJevChunkFailureFailsBatch：任何一块失败都整批返回 502，不拼部分结果。
func TestJevChunkFailureFailsBatch(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"answers":{}}`)
	}))
	defer upstream.Close()
	docs := make([]string, 150)
	for i := range docs {
		docs[i] = "x"
	}
	raw, _ := json.Marshal(map[string]any{"model": "jev-1.14.0", "query": "q", "documents": docs})
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(string(raw)))
	r.Header.Set("Authorization", "Bearer test-only-key")
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("应返回 502，实际 %d", w.Code)
	}
}

// TestJevNoRetry：适配器没有同意来源，429 时不重试、不排队，直接 502（重试交给经过记忆中转同意判定的下一次重排）。
func TestJevNoRetry(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("retry-after-ms", "5")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"jev-1.14.0","query":"q","documents":["甲"]}`))
	r.Header.Set("Authorization", "Bearer test-only-key")
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusBadGateway || calls.Load() != 1 {
		t.Fatalf("应只发一次并返回 502：HTTP %d，上游收到 %d 次", w.Code, calls.Load())
	}
}

// TestUnknownModelNeverCallsUpstream：认不出的模型名（不是 gemini-decision-* 或 jev-*）直接 400，不转发：
// AI 数据同意只把这两类模型的本机适配器认作第三方接收方。
func TestUnknownModelNeverCallsUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("认不出的模型不得调用上游")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	r := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"bge-reranker","query":"问题","documents":["甲"]}`))
	r.Header.Set("Authorization", "Bearer test-only-key")
	w := httptest.NewRecorder()
	rerankHandler(upstream.Client(), fixed(upstream.URL))(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("应返回 400，实际 %d", w.Code)
	}
}
