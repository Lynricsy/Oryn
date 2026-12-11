//go:build ownermem_eval

package ownermem

// eval_test.go：M17 R23 回归。默认测试不运行（需要构建标签 ownermem_eval 与下面的环境变量）：
//   - TestEvalRecall / TestEvalTopics：对真实 Hindsight 与判断模型运行 testdata/eval/cases.json 的用例，输出每题的排名、
//     分数与通过与否；
//   - TestEvalPools：不连 Hindsight，只用判断模型给 testdata/eval/pools.json 的离线候选池重排（换判断模型、改提示词时
//     先在这里对照）。
//
//	ORYN_OWNERMEM_EVAL_URL          Hindsight 根地址（TestEvalRecall / TestEvalTopics 必需）
//	ORYN_OWNERMEM_EVAL_KEY          Hindsight API key（同上）
//	ORYN_OWNERMEM_EVAL_BANK         默认 bank（缺省 omem-real）
//	ORYN_OWNERMEM_EVAL_DECIDE_KEY   判断模型 API key（必需）
//	ORYN_OWNERMEM_EVAL_DECIDE_URL   缺省按模型名取官方地址（gemini-decision-* 为 Google，jev-* 为 TypeSafe）
//	ORYN_OWNERMEM_EVAL_DECIDE_MODEL 缺省 gemini-decision-1
//
//	go test -tags ownermem_eval ./internal/ownermem/ -run Eval -v

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/decision"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

type evalCase struct {
	Name     string     `json:"name"`
	Bank     string     `json:"bank"`
	Query    string     `json:"query"`
	Relevant [][]string `json:"relevant"`
	Trap     [][]string `json:"trap"`
	MustNot  []string   `json:"mustNot"`
	// Expect：top1 = 第一条是相关事实且 ≥2.0；noDirect = 没有 ≥2.0 的条目；partial = 没有 ≥2.0、相关事实在 1.5–2.0 档；
	// clean = 召回的前 50 条候选里没有 mustNot 的说法（写入阶段的负例）。
	Expect string `json:"expect"`
}

type evalTopic struct {
	Name         string   `json:"name"`
	MustNotMatch []string `json:"mustNotMatch"`
	RequireWith  []struct {
		Trigger string   `json:"trigger"`
		Also    []string `json:"also"`
	} `json:"requireWith"`
}

// matches 是「与-或」匹配：每一组至少命中一个子串；没有组时为假。
func matches(text string, groups [][]string) bool {
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		hit := false
		for _, s := range g {
			hit = hit || strings.Contains(text, s)
		}
		if !hit {
			return false
		}
	}
	return true
}

type evalEnv struct {
	base, key, bank string
	svc             *Service
	http            *http.Client
}

func (e *evalEnv) call(ctx context.Context, method, path string, in, out any) error {
	var body *bytes.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(e.base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		return fmt.Errorf("%s %s -> %d: %s", method, path, resp.StatusCode, truncate(b.String(), 300))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func newEvalEnv(t *testing.T) *evalEnv {
	t.Helper()
	base, key := os.Getenv("ORYN_OWNERMEM_EVAL_URL"), os.Getenv("ORYN_OWNERMEM_EVAL_KEY")
	if base == "" || key == "" {
		t.Skip("需要 ORYN_OWNERMEM_EVAL_URL、ORYN_OWNERMEM_EVAL_KEY")
	}
	return &evalEnv{base: base, key: key, bank: evalEnvOr("ORYN_OWNERMEM_EVAL_BANK", "omem-real"), svc: newDecideService(t, time.Now), http: &http.Client{Timeout: 5 * time.Minute}}
}

func evalEnvOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// newDecideService 构造只配了判断模型接口的服务。
func newDecideService(t *testing.T, now func() time.Time) *Service {
	t.Helper()
	dkey := os.Getenv("ORYN_OWNERMEM_EVAL_DECIDE_KEY")
	if dkey == "" {
		t.Skip("需要 ORYN_OWNERMEM_EVAL_DECIDE_KEY")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	decideModel := evalEnvOr("ORYN_OWNERMEM_EVAL_DECIDE_MODEL", DefaultDecideModel)
	decideURL := DefaultDecideBaseURL
	if p := decision.Of(decideModel); p != nil {
		decideURL = p.BaseURL()
	}
	decideURL = evalEnvOr("ORYN_OWNERMEM_EVAL_DECIDE_URL", decideURL)
	// 运行评测并给出判断模型 key，就是授权把评测数据发给这一个接收方；只放行它，其余接收方照常拒绝
	allowed, _ := aiconsent.EndpointRecipient(aiconsent.PrefixMemoryDecide, decideURL, decideModel)
	consent := aiconsent.CheckerFunc(func(_ context.Context, recipient string) error {
		if recipient != allowed {
			return &aiconsent.DeniedError{Recipient: recipient}
		}
		return nil
	})
	svc := New(Config{Q: st.Q, Box: box, HTTP: &http.Client{Timeout: time.Minute}, AIConsent: consent, Now: now})
	_, err = svc.PutDecideEndpoint(ctx, apigen.OwnerMemoryDecideUpdate{BaseURL: decideURL, Model: decideModel, APIKey: &dkey})
	require.NoError(t, err)
	return svc
}

type poolFact struct {
	Text  string `json:"text"`
	When  string `json:"when"`
	Grade int    `json:"grade"`
}

type evalPools struct {
	Today   string     `json:"today"`
	Fillers []poolFact `json:"fillers"`
	Pools   []struct {
		Name       string     `json:"name"`
		Query      string     `json:"query"`
		Candidates []poolFact `json:"candidates"`
	} `json:"pools"`
}

// poolCandidates 给出一题的候选（模拟召回顺序）：本题候选倒序（相关的排在后面）与无关事实交错；无关事实与本题候选重复的跳过。
func poolCandidates(fillers, cands []poolFact) []poolFact {
	seen := map[string]bool{}
	for _, c := range cands {
		seen[c.Text] = true
	}
	var fill []poolFact
	for _, f := range fillers {
		if !seen[f.Text] {
			fill = append(fill, f)
		}
	}
	var out []poolFact
	for i := range max(len(cands), len(fill)) {
		if i < len(fill) {
			out = append(out, fill[i])
		}
		if i < len(cands) {
			out = append(out, cands[len(cands)-1-i])
		}
	}
	return out
}

// judgePool 按候选的 grade 判定一题：有 3 档时，第一条必须是 3 档且直接给出；最高 2 档时，不能有直接给出的条目且至少给出
// 一条 2 档（标注部分相关）；最高 1 档以下时，不能有直接给出的条目。任何时候 0–1 档的候选都不能直接给出。
func judgePool(cands []poolFact, r rerankResult) (bool, string) {
	if !r.Reranked {
		return false, "判断模型不可用：" + fmt.Sprint(r.Err)
	}
	grade := map[string]int{}
	top := 0
	for _, c := range cands {
		grade[c.Text] = c.Grade
		top = max(top, c.Grade)
	}
	var direct, partial, wrong []string
	kept2 := false
	for _, it := range r.Items {
		g := grade[it.Fact.Text]
		label := fmt.Sprintf("%s(g%d %.2f)", truncate(it.Fact.Text, 24), g, it.Score)
		if it.Partial {
			partial = append(partial, label)
			kept2 = kept2 || g == 2
			continue
		}
		direct = append(direct, label)
		if g <= 1 {
			wrong = append(wrong, label)
		}
	}
	detail := fmt.Sprintf("直接 %v；部分 %v", direct, partial)
	switch {
	case len(wrong) > 0:
		return false, detail + "；误入直接档 " + fmt.Sprint(wrong)
	case top == 3:
		return len(r.Items) > 0 && !r.Items[0].Partial && grade[r.Items[0].Fact.Text] == 3, detail
	case top == 2:
		return r.NoDirect && kept2, detail
	}
	return r.NoDirect, detail
}

// TestEvalPools 用判断模型给离线候选池重排并按 grade 判定（见 judgePool）。
func TestEvalPools(t *testing.T) {
	raw, err := os.ReadFile("testdata/eval/pools.json")
	require.NoError(t, err)
	var f evalPools
	require.NoError(t, json.Unmarshal(raw, &f))
	today, err := time.Parse(time.DateOnly, f.Today)
	require.NoError(t, err)
	svc := newDecideService(t, func() time.Time { return today })
	ctx := context.Background()
	failed := 0
	for _, p := range f.Pools {
		cands := poolCandidates(f.Fillers, p.Candidates)
		facts := make([]hsFact, len(cands))
		for i, c := range cands {
			when := c.When + "T00:00:00Z"
			facts[i] = hsFact{ID: fmt.Sprintf("p%d", i), Text: c.Text, MentionedAt: &when}
		}
		ok, detail := judgePool(cands, svc.rerank(ctx, p.Query, facts))
		mark := "通过"
		if !ok {
			mark, failed = "不通过", failed+1
		}
		t.Logf("[%s] %s｜%s｜%s", mark, p.Name, p.Query, detail)
	}
	if failed > 0 {
		t.Errorf("%d / %d 题不通过", failed, len(f.Pools))
	}
}

func loadCases(t *testing.T) (cases []evalCase, topics []evalTopic) {
	t.Helper()
	raw, err := os.ReadFile("testdata/eval/cases.json")
	require.NoError(t, err)
	var f struct {
		Recall []evalCase  `json:"recall"`
		Topics []evalTopic `json:"topics"`
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	return f.Recall, f.Topics
}

// TestEvalRecall 对每道题：召回前 50 条（与 recall_memory 相同的请求）→ 判断模型重排分档 → 按 expect 判定。
func TestEvalRecall(t *testing.T) {
	e := newEvalEnv(t)
	cases, _ := loadCases(t)
	ctx := context.Background()
	failed := 0
	for _, c := range cases {
		bank := c.Bank
		if bank == "" {
			bank = e.bank
		}
		var resp struct {
			Results []hsFact `json:"results"`
		}
		err := e.call(ctx, http.MethodPost, "/v1/default/banks/"+url.PathEscape(bank)+"/memories/recall", map[string]any{
			"query": c.Query, "types": []string{"world", "observation"}, "max_tokens": recallTokens, "budget": "mid",
		}, &resp)
		require.NoError(t, err, c.Name)
		ok, detail := judge(c, resp.Results, e.svc.rerank(ctx, c.Query, resp.Results))
		mark := "通过"
		if !ok {
			mark, failed = "不通过", failed+1
		}
		t.Logf("[%s] %s｜%s｜%s", mark, c.Name, c.Query, detail)
	}
	if failed > 0 {
		t.Errorf("%d / %d 题不通过", failed, len(cases))
	}
}

// judge 按 expect 判定一题，返回是否通过与说明（候选数、首个相关事实的原排名与重排后排名、最高分、陷阱事实的分数）。
func judge(c evalCase, cands []hsFact, r rerankResult) (bool, string) {
	firstRel := -1
	for i, f := range cands {
		if matches(f.Text, c.Relevant) {
			firstRel = i + 1
			break
		}
	}
	top := 0.0
	if len(r.Items) > 0 {
		top = r.Items[0].Score
	}
	relRank, trapScore := -1, -1.0
	for i, it := range r.Items {
		if relRank < 0 && matches(it.Fact.Text, c.Relevant) {
			relRank = i + 1
		}
		if trapScore < 0 && matches(it.Fact.Text, c.Trap) {
			trapScore = it.Score
		}
	}
	detail := fmt.Sprintf("候选 %d，RRF 首个相关第 %d，重排后第 %d，最高分 %.2f，给出 %d 条", len(cands), firstRel, relRank, top, len(r.Items))
	if trapScore >= 0 {
		detail += fmt.Sprintf("，陷阱事实 %.2f", trapScore)
	}
	if !r.Reranked {
		return false, detail + "，判断模型不可用：" + fmt.Sprint(r.Err)
	}
	switch c.Expect {
	case "top1":
		return relRank == 1 && top >= directScore, detail
	case "noDirect":
		return r.NoDirect, detail
	case "partial":
		return r.NoDirect && relRank > 0 && r.Items[relRank-1].Partial, detail
	case "clean":
		for _, f := range cands {
			for _, bad := range c.MustNot {
				if strings.Contains(f.Text, bad) {
					return false, detail + "，候选含「" + bad + "」：" + truncate(f.Text, 120)
				}
			}
		}
		return true, detail
	}
	return false, "未知的 expect：" + c.Expect
}

// TestEvalTopics 检查 bank 里各主题当前内容不再出现负例 1–3 的写法。
func TestEvalTopics(t *testing.T) {
	e := newEvalEnv(t)
	_, topics := loadCases(t)
	ctx := context.Background()
	var resp struct {
		Items []struct {
			ID      string  `json:"id"`
			Name    string  `json:"name"`
			Content *string `json:"content"`
		} `json:"items"`
	}
	require.NoError(t, e.call(ctx, http.MethodGet, "/v1/default/banks/"+url.PathEscape(e.bank)+"/mental-models?detail=content&limit=100", nil, &resp))
	failed := 0
	for _, c := range topics {
		var problems []string
		for _, m := range resp.Items {
			if m.Content == nil {
				continue
			}
			for _, p := range c.MustNotMatch {
				if loc := regexp.MustCompile(p).FindString(*m.Content); loc != "" {
					problems = append(problems, m.Name+"：「"+loc+"」")
				}
			}
			for _, item := range strings.FieldsFunc(*m.Content, func(r rune) bool { return r == '\n' || r == '；' }) {
				for _, rw := range c.RequireWith {
					if !strings.Contains(item, rw.Trigger) {
						continue
					}
					if !matches(item, [][]string{rw.Also}) {
						problems = append(problems, m.Name+"：「"+truncate(strings.TrimSpace(item), 80)+"」缺少场景")
					}
				}
			}
		}
		mark := "通过"
		if len(problems) > 0 {
			mark, failed = "不通过", failed+1
		}
		t.Logf("[%s] %s（%d 个主题）%s", mark, c.Name, len(resp.Items), strings.Join(problems, "；"))
	}
	if failed > 0 {
		t.Errorf("%d / %d 条主题检查不通过", failed, len(topics))
	}
}
