package ownermem_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ownermem"
)

// fakeDecide 是假判断模型服务（Gemini Decisions 与 TypeSafe Jev 两种协议）：按候选文本给分，记录请求。
type fakeDecide struct {
	srv *httptest.Server

	mu       sync.Mutex
	status   int
	delay    time.Duration
	scores   map[string]float64 // 候选文本 -> 期望分（缺省 0）
	volatile map[string]float64 // 候选文本 -> 易变状态的概率（Jev，缺省 0）
	current  float64            // 问题问当前状态的概率（Jev）
	// onRequest 在收到每个请求时调用（持锁，测试用来模拟请求途中撤回同意）
	onRequest func()
	keys      []string
	bodies    []map[string]any
}

func newFakeDecide(t *testing.T) *fakeDecide {
	t.Helper()
	f := &fakeDecide{status: http.StatusOK, scores: map[string]float64{}, volatile: map[string]float64{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		status, delay := f.status, f.delay
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
		answers := map[string]any{}
		switch r.URL.Path {
		case "/v1beta/decisions":
			f.keys = append(f.keys, r.Header.Get("x-goog-api-key"))
			for id, q := range body["questions"].(map[string]any) {
				instr := q.(map[string]any)["instructions"].(string)
				fact := strings.TrimPrefix(strings.SplitN(instr, "\n", 2)[0], "候选事实：")
				answers[id] = map[string]any{"type": "score", "score": f.scores[fact]}
			}
		case "/v1/systemone":
			f.keys = append(f.keys, r.Header.Get("Authorization"))
			for id, q := range body["questions"].(map[string]any) {
				switch instr := q.(map[string]any)["instructions"].(type) {
				case string:
					answers[id] = map[string]any{"type": "noul", "noul": f.current}
				case map[string]any:
					fact := instr["memory"].(string)
					if strings.HasPrefix(id, "v") {
						answers[id] = map[string]any{"type": "noul", "noul": f.volatile[fact]}
					} else {
						answers[id] = map[string]any{"type": "score", "score": f.scores[fact]}
					}
				}
			}
		default:
			status = http.StatusNotFound
		}
		if f.onRequest != nil {
			f.onRequest()
		}
		f.mu.Unlock()
		time.Sleep(delay)
		if status != http.StatusOK {
			w.Header().Set("retry-after-ms", "5")
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// decideEnv 的判断模型已同意（同意判定见 TestDecideRequiresConsent）。
func decideEnv(t *testing.T) (*env, *fakeDecide) {
	t.Helper()
	return decideEnvWith(t, aiconsent.CheckerFunc(func(context.Context, string) error { return nil }))
}

func decideEnvWith(t *testing.T, consent aiconsent.Checker) (*env, *fakeDecide) {
	t.Helper()
	return decideEnvModel(t, consent, "gemini-decision-1")
}

func decideEnvModel(t *testing.T, consent aiconsent.Checker, model string) (*env, *fakeDecide) {
	t.Helper()
	e := newEnv(t, true, func(c *ownermem.Config) {
		c.HTTP = &http.Client{Timeout: 300 * time.Millisecond}
		c.AIConsent = consent
	})
	d := newFakeDecide(t)
	key := "AQ.decide"
	_, err := e.svc.PutDecideEndpoint(context.Background(), apigen.OwnerMemoryDecideUpdate{BaseURL: d.srv.URL, Model: model, APIKey: &key})
	require.NoError(t, err)
	return e, d
}

// TestDecideRequiresConsent：判断模型（gemini-decision-*，测试里的假服务在回环上，接收方按 Google 判定）须主人已同意；
// 没有同意时不发请求、按 RRF 顺序给出并带同意错误；撤回后再次不发。
func TestDecideRequiresConsent(t *testing.T) {
	var granted atomic.Bool
	const id = "memory-decide:generativelanguage.googleapis.com"
	e, d := decideEnvWith(t, aiconsent.CheckerFunc(func(_ context.Context, r string) error {
		if r != id || !granted.Load() {
			return &aiconsent.DeniedError{Recipient: r}
		}
		return nil
	}))
	count := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.bodies)
	}
	d.scores = map[string]float64{"甲": 0.1, "乙": 2.9}

	res := e.svc.RerankTexts(context.Background(), "q", []string{"甲", "乙"})
	assert.True(t, aiconsent.IsDenied(res.Err), res.Err)
	assert.False(t, res.Reranked)
	require.Len(t, res.Items, 2, "按 RRF 顺序给出")
	assert.Equal(t, "甲", res.Items[0].Fact.Text)
	assert.Zero(t, count(), "没有同意时判断模型一个请求也收不到")

	granted.Store(true)
	res = e.svc.RerankTexts(context.Background(), "q", []string{"甲", "乙"})
	require.NoError(t, res.Err)
	assert.True(t, res.Reranked)
	assert.Equal(t, 1, count())

	granted.Store(false)
	res = e.svc.RerankTexts(context.Background(), "q", []string{"甲", "乙"})
	assert.True(t, aiconsent.IsDenied(res.Err))
	assert.Equal(t, 1, count(), "撤回之后不再发送")
}

// TestDecideRequestAndTiers:一次请求、每候选一个 score 题；按分数降序分档：≥2.0 正常、1.5–2.0 标注、<1.5 丢弃。
func TestDecideRequestAndTiers(t *testing.T) {
	e, d := decideEnv(t)
	d.scores = map[string]float64{"甲": 2.9, "乙": 1.6, "丙": 0.4, "丁": 2.1}
	res := e.svc.RerankTexts(context.Background(), "主人住在哪", []string{"甲", "乙", "丙", "丁"})
	require.NoError(t, res.Err)
	assert.True(t, res.Reranked)
	assert.False(t, res.NoDirect)
	var got []string
	for _, it := range res.Items {
		got = append(got, it.Fact.Text)
	}
	assert.Equal(t, []string{"甲", "丁", "乙"}, got)
	assert.False(t, res.Items[1].Partial)
	assert.True(t, res.Items[2].Partial)

	require.Len(t, d.bodies, 1, "一次请求打分全部候选")
	assert.Equal(t, "AQ.decide", d.keys[0])
	body := d.bodies[0]
	assert.Equal(t, "models/gemini-decision-1", body["model"])
	assert.Contains(t, body["input"], "主人的问题：主人住在哪")
	assert.Contains(t, body["input"], "3. 直接可用")
	qs := body["questions"].(map[string]any)
	require.Len(t, qs, 4)
	q0 := qs["f0"].(map[string]any)
	assert.Equal(t, "score", q0["type"])
	assert.Equal(t, []any{"无关", "不能用", "部分有用", "直接可用"}, q0["criteria"])
	assert.True(t, strings.HasPrefix(q0["instructions"].(string), "候选事实：甲\n"))
}

// TestDecideNoDirect:没有一条 ≥2.0 时标出「没有能直接回答的条目」，最多给 20 条。
func TestDecideNoDirect(t *testing.T) {
	e, d := decideEnv(t)
	var texts []string
	for i := range 60 {
		s := strings.Repeat("x", i+1)
		texts = append(texts, s)
		d.scores[s] = 1.7
	}
	res := e.svc.RerankTexts(context.Background(), "q", texts)
	require.NoError(t, res.Err)
	assert.True(t, res.NoDirect)
	assert.Len(t, res.Items, 20)
	assert.Len(t, d.bodies[0]["questions"], 50, "只送前 50 条打分")
	assert.Equal(t, "x", res.Items[0].Fact.Text, "同分保持 RRF 原序")
}

// TestDecideFallback:429、超时、未配置时按 RRF 顺序给前 20 条，标为未经重排。
func TestDecideFallback(t *testing.T) {
	ctx := context.Background()
	var texts []string
	for i := range 25 {
		texts = append(texts, strings.Repeat("y", i+1))
	}
	check := func(svc *ownermem.Service) {
		t.Helper()
		res := svc.RerankTexts(ctx, "q", texts)
		assert.False(t, res.Reranked)
		require.Error(t, res.Err)
		require.Len(t, res.Items, 20)
		assert.Equal(t, "y", res.Items[0].Fact.Text)
		assert.Equal(t, "yy", res.Items[1].Fact.Text)
	}

	e, d := decideEnv(t)
	d.mu.Lock()
	d.status = http.StatusTooManyRequests
	d.mu.Unlock()
	check(e.svc)

	d.mu.Lock()
	d.status, d.delay = http.StatusOK, time.Second
	d.mu.Unlock()
	check(e.svc)

	check(newEnv(t, true).svc)
}

// TestJevRequestShape：jev-* 走 TypeSafe（Bearer）；state 分字段放规则与主人的问题；每条候选一个 score 题（原文写在
// instructions 对象里）和一个「易变状态」noul，另加一道「问当前状态」noul；接收方按 TypeSafe 判定同意。
func TestJevRequestShape(t *testing.T) {
	var asked []string
	e, d := decideEnvModel(t, aiconsent.CheckerFunc(func(_ context.Context, r string) error {
		asked = append(asked, r)
		return nil
	}), "jev-1.14.0")
	d.scores = map[string]float64{"甲": 2.5}
	res := e.svc.RerankTexts(context.Background(), "主人住在哪", []string{"甲", "乙"})
	require.NoError(t, res.Err)
	require.True(t, res.Reranked)
	require.Len(t, res.Items, 1)
	assert.Equal(t, "甲", res.Items[0].Fact.Text)
	assert.Equal(t, []string{"memory-decide:api.typesafe.ai"}, asked)

	require.Len(t, d.bodies, 1)
	assert.Equal(t, "Bearer AQ.decide", d.keys[0])
	body := d.bodies[0]
	assert.Equal(t, "jev-1.14.0", body["model"])
	state := body["state"].(map[string]any)
	assert.Equal(t, "主人住在哪", state["owner_question"])
	assert.Contains(t, state["rules"], "对象是否一致")
	qs := body["questions"].(map[string]any)
	require.Len(t, qs, 5, "两条候选各两题，加一道问当前状态")
	f0 := qs["f0"].(map[string]any)
	assert.Equal(t, "score", f0["type"])
	assert.Equal(t, []any{"无关", "不能用", "部分有用", "直接可用"}, f0["criteria"])
	assert.Equal(t, "甲", f0["instructions"].(map[string]any)["memory"])
	assert.Equal(t, "noul", qs["v1"].(map[string]any)["type"])
	assert.Equal(t, "乙", qs["v1"].(map[string]any)["instructions"].(map[string]any)["memory"])
	assert.Equal(t, "noul", qs["current"].(map[string]any)["type"])
}

// TestJevSupersede：问当前状态时，直接可用的易变状态里比最新一条早 3 天以上的降为部分相关、排到后面；
// 长期事实与没有时间的候选不受影响；问的不是当前状态时不降。
func TestJevSupersede(t *testing.T) {
	e, d := decideEnvModel(t, aiconsent.CheckerFunc(func(context.Context, string) error { return nil }), "jev-1.14.0")
	d.scores = map[string]float64{"新状态": 2.8, "旧状态": 2.9, "两天前": 2.7, "长期事实": 2.5, "没有时间": 2.6}
	d.volatile = map[string]float64{"新状态": 0.9, "旧状态": 0.9, "两天前": 0.9, "长期事实": 0.1, "没有时间": 0.9}
	texts := []string{"旧状态", "长期事实", "新状态", "没有时间", "两天前"}
	when := []string{"2026-09-01T00:00:00Z", "2026-09-01T00:00:00Z", "2026-11-10T08:00:00+08:00", "", "2026-11-08T00:00:00Z"}
	rank := func() ([]string, []bool) {
		t.Helper()
		res := e.svc.RerankAt(context.Background(), "我现在的主力电脑是什么", texts, when)
		require.NoError(t, res.Err)
		var got []string
		var partial []bool
		for _, it := range res.Items {
			got = append(got, it.Fact.Text)
			partial = append(partial, it.Partial)
		}
		return got, partial
	}

	d.mu.Lock()
	d.current = 0.9
	d.mu.Unlock()
	got, partial := rank()
	assert.Equal(t, []string{"新状态", "两天前", "没有时间", "长期事实", "旧状态"}, got)
	assert.Equal(t, []bool{false, false, false, false, true}, partial)

	d.mu.Lock()
	d.current = 0.2
	d.mu.Unlock()
	got, partial = rank()
	assert.Equal(t, []string{"旧状态", "新状态", "两天前", "没有时间", "长期事实"}, got)
	assert.Equal(t, []bool{false, false, false, false, false}, partial)
}

// TestJevRevokeStopsRetry：Jev 收到 429 准备重试时主人撤回了同意，重试不再发出；按 RRF 顺序给出并带同意错误。
func TestJevRevokeStopsRetry(t *testing.T) {
	var granted atomic.Bool
	granted.Store(true)
	e, d := decideEnvModel(t, aiconsent.CheckerFunc(func(_ context.Context, r string) error {
		if !granted.Load() {
			return &aiconsent.DeniedError{Recipient: r}
		}
		return nil
	}), "jev-1.14.0")
	d.mu.Lock()
	d.status = http.StatusTooManyRequests
	d.mu.Unlock()
	sent := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.bodies)
	}

	// 同意一直在：429 之后重试 2 次，共 3 次
	res := e.svc.RerankTexts(context.Background(), "q", []string{"甲"})
	require.Error(t, res.Err)
	assert.Equal(t, 3, sent())

	// 第一次请求收到 429 之后撤回：重试前现查同意，不再外发
	d.mu.Lock()
	d.bodies = nil
	d.onRequest = func() { granted.Store(false) }
	d.mu.Unlock()
	res = e.svc.RerankTexts(context.Background(), "q", []string{"甲"})
	assert.True(t, aiconsent.IsDenied(res.Err), res.Err)
	assert.False(t, res.Reranked)
	assert.Equal(t, 1, sent(), "撤回之后不再外发")
}

// TestRecallTiersAndSources：recall_memory 的结果带出处（主人陈述 / 角色未确认 / 明确记忆 / 来源未确认）与分档标注；
// 判断模型不可用时整体标为未经重排。
func TestRecallTiersAndSources(t *testing.T) {
	ctx := context.Background()
	e, d := decideEnv(t)
	e.enable(t)
	e.thread(t, "c1", "assistant", "idle", 0, time.Hour)
	e.setFake(func(f *fakeHS) {
		f.recallHits = []map[string]any{
			{"id": "a", "text": "主人住在新加坡", "type": "world", "mentioned_at": "2026-11-07T00:00:00Z",
				"document_id": "conv:c1:0", "metadata": map[string]any{"seqs": "3", "roles": "owner"}},
			{"id": "b", "text": "NotionAgent 任务用新加坡时间", "type": "world",
				"document_id": "thread:w9:1", "metadata": map[string]any{"seq_from": "10", "seq_to": "14", "roles": "owner,agent"}},
			{"id": "c", "text": "主人的猫叫团子", "type": "world", "document_id": "explicit:ome_X"},
			{"id": "d", "text": "无关", "type": "observation"},
		}
	})
	d.mu.Lock()
	d.scores = map[string]float64{"主人住在新加坡": 1.8, "NotionAgent 任务用新加坡时间": 1.6, "主人的猫叫团子": 1.9, "无关": 0.2}
	d.mu.Unlock()

	res, err := e.svc.Recall(ctx, "我在哪个时区")
	require.NoError(t, err)
	assert.Equal(t, "记忆里没有能直接回答的条目。", res.Note)
	require.Len(t, res.Results, 3)
	assert.Equal(t, "明确记忆（主人要求记住的）", res.Results[0].Source)
	assert.Equal(t, "主人陈述（出自对话 c1「标题c1」 第 3 条）", res.Results[1].Source)
	assert.Equal(t, "2026-11-07T00:00:00Z", res.Results[1].When)
	assert.Equal(t, "出自线程 w9 第 10–14 条，角色未确认", res.Results[2].Source)
	for _, h := range res.Results {
		assert.Equal(t, "部分相关，可能是旧状态或属于别的对象", h.Note)
	}

	d.mu.Lock()
	d.status = http.StatusTooManyRequests
	d.mu.Unlock()
	res, err = e.svc.Recall(ctx, "我在哪个时区")
	require.NoError(t, err)
	assert.Contains(t, res.Note, "未经重排")
	require.Len(t, res.Results, 4)
	assert.Equal(t, "来源未确认", res.Results[3].Source)
}
