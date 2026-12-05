package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/memory"
)

// fakeJudgeModel 是假判官模型（chat completions 格式），按 replies 依次回 pick_responders 的参数：
// "HTTP" 回 500，"HANG" 等到请求取消，"TEXT" 只回文本不调工具。
type fakeJudgeModel struct {
	mu      sync.Mutex
	replies []string
	bodies  []map[string]any
}

func (f *fakeJudgeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	reply := `{"memberIds":[]}`
	if i := len(f.bodies); i < len(f.replies) {
		reply = f.replies[i]
	}
	f.bodies = append(f.bodies, body)
	f.mu.Unlock()
	switch reply {
	case "HANG":
		<-r.Context().Done()
	case "HTTP":
		http.Error(w, "upstream failed", http.StatusInternalServerError)
	case "TEXT":
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"everyone"}}]}`)
	default:
		q, _ := json.Marshal(reply)
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function",
			"function":{"name":"pick_responders","arguments":%s}}]}}]}`, q)
	}
}

func (f *fakeJudgeModel) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

// fakeJudgeUpstreams 按模型 id 给出假模型。
type fakeJudgeUpstreams map[string]*fakeJudgeModel

func (f fakeJudgeUpstreams) Upstream(_ context.Context, _, id string) (memory.ModelUpstream, error) {
	m, ok := f[id]
	if !ok {
		return memory.ModelUpstream{}, errors.New("unknown model")
	}
	return memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: m}, nil
}

// newTestJudge 用 config.yml 内容解析 judge 链，模型 small / big 分别是两个假模型。
func newTestJudge(config string, small, big *fakeJudgeModel) *Judge {
	up := fakeJudgeUpstreams{"small": small, "big": big}
	j := NewJudge(gate.NewCaller(gate.Config{
		Upstream: up,
		Models: func(context.Context) ([]gate.ModelRef, error) {
			return gate.ResolveModels([]byte(config), gate.JudgeRole)
		},
	}))
	j.boundary = func() string { return "b0undary" }
	return j
}

const bothModels = "modelRoles: { guard: acme/guard, smol: acme/small, default: acme/big }\n"

func judgeInput() JudgeInput {
	in := JudgeInput{
		Line:   "Can someone check last night's server logs?",
		Author: "owner",
		Candidates: []Candidate{
			{BotID: "b1", Name: "Ops", Title: "SRE", Persona: "You keep the servers healthy."},
			{BotID: "b2", Name: "Writer", Title: "Docs", Persona: "You write the docs."},
		},
	}
	for i := range 15 {
		in.Recent = append(in.Recent, Line{Author: "Writer", Text: fmt.Sprintf("line %02d", i)})
	}
	return in
}

func TestJudgePick(t *testing.T) {
	small, big := &fakeJudgeModel{replies: []string{`{"memberIds":["b1"]}`}}, &fakeJudgeModel{}
	j := newTestJudge(bothModels, small, big)
	res, err := j.Pick(context.Background(), judgeInput())
	if err != nil || !slices.Equal(res.BotIDs, []string{"b1"}) || res.Model != "acme/small" {
		t.Fatalf("Pick = %+v, %v", res, err)
	}
	if res.LatencyMs < 0 || small.calls() != 1 || big.calls() != 0 {
		t.Fatalf("latency %d，调用 small %d / big %d", res.LatencyMs, small.calls(), big.calls())
	}

	body := small.bodies[0]
	if body["model"] != "small" {
		t.Fatalf("model = %v", body["model"])
	}
	tc, _ := json.Marshal(body["tool_choice"])
	if !strings.Contains(string(tc), `"name":"pick_responders"`) {
		t.Fatalf("tool_choice = %s", tc)
	}
	tools, _ := json.Marshal(body["tools"])
	if !strings.Contains(string(tools), `"enum":["b1","b2"]`) {
		t.Fatalf("memberIds 应枚举候选：%s", tools)
	}
	msgs := body["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	user := msgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(sys, "untrusted") || !strings.Contains(sys, "empty list") {
		t.Fatalf("系统提示缺不可信声明或空选说明：%s", sys)
	}
	for _, want := range []string{
		"- id: b1 | name: Ops | title: SRE | persona: You keep the servers healthy.",
		"<room-data-b0undary>", "</room-data-b0undary>", "line 03", "line 14",
		"Latest line, from owner:\nCan someone check last night's server logs?",
	} {
		if !strings.Contains(user, want) {
			t.Fatalf("用户消息缺 %q：\n%s", want, user)
		}
	}
	if strings.Contains(user, "line 02") {
		t.Fatalf("历史应只给最后 12 行：\n%s", user)
	}
	if strings.Index(user, "- id: b2") > strings.Index(user, "<room-data-") {
		t.Fatalf("成员列表应在数据块之外：\n%s", user)
	}
}

func TestJudgePickResults(t *testing.T) {
	cases := []struct {
		name  string
		reply string
		want  []string
	}{
		{"空选", `{"memberIds":[]}`, []string{}},
		{"非法 id 丢弃、去重、按候选顺序", `{"memberIds":["b9","b2","b1","b2",""]}`, []string{"b1", "b2"}},
		{"全是非法 id", `{"memberIds":["owner"]}`, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			small, big := &fakeJudgeModel{replies: []string{tc.reply}}, &fakeJudgeModel{}
			res, err := newTestJudge(bothModels, small, big).Pick(context.Background(), judgeInput())
			if err != nil || !slices.Equal(res.BotIDs, tc.want) || res.BotIDs == nil {
				t.Fatalf("Pick = %+v, %v；应为 %v", res, err, tc.want)
			}
			if big.calls() != 0 {
				t.Fatal("成功时不应换模型")
			}
		})
	}
}

func TestJudgeFallback(t *testing.T) {
	cases := []struct {
		name  string
		first string
	}{
		{"上游出错", "HTTP"},
		{"没调工具", "TEXT"},
		{"参数缺 memberIds", `{"ids":["b1"]}`},
		{"单次超时", "HANG"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			small, big := &fakeJudgeModel{replies: []string{tc.first}}, &fakeJudgeModel{replies: []string{`{"memberIds":["b2"]}`}}
			j := newTestJudge(bothModels, small, big)
			j.callTimeout = 50 * time.Millisecond
			res, err := j.Pick(context.Background(), judgeInput())
			if err != nil || !slices.Equal(res.BotIDs, []string{"b2"}) || res.Model != "acme/big" {
				t.Fatalf("Pick = %+v, %v", res, err)
			}
			if small.calls() != 1 || big.calls() != 1 {
				t.Fatalf("调用 small %d / big %d", small.calls(), big.calls())
			}
		})
	}
}

func TestJudgeFailures(t *testing.T) {
	t.Run("两个模型都失败，不试第三个", func(t *testing.T) {
		small, big := &fakeJudgeModel{replies: []string{"HTTP"}}, &fakeJudgeModel{replies: []string{"HTTP"}}
		third := &fakeJudgeModel{}
		j := NewJudge(gate.NewCaller(gate.Config{
			Upstream: fakeJudgeUpstreams{"small": small, "big": big, "third": third},
			Models: func(context.Context) ([]gate.ModelRef, error) {
				return gate.ResolveModels([]byte("modelRoles: { smol: 'acme/small, acme/big', default: acme/third }\n"), gate.JudgeRole)
			},
		}))
		res, err := j.Pick(context.Background(), judgeInput())
		if err == nil || res.BotIDs != nil || res.Model != "acme/big" || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("Pick = %+v, %v", res, err)
		}
		if third.calls() != 0 {
			t.Fatal("至多换一次模型")
		}
	})
	t.Run("整体超时不再换模型", func(t *testing.T) {
		small, big := &fakeJudgeModel{replies: []string{"HANG"}}, &fakeJudgeModel{}
		j := newTestJudge(bothModels, small, big)
		j.callTimeout, j.totalTimeout = time.Second, 50*time.Millisecond
		res, err := j.Pick(context.Background(), judgeInput())
		if !errors.Is(err, context.DeadlineExceeded) || res.BotIDs != nil || res.Model != "acme/small" {
			t.Fatalf("Pick = %+v, %v", res, err)
		}
		if big.calls() != 0 {
			t.Fatal("整体超时后不应换模型")
		}
	})
	t.Run("未配置模型", func(t *testing.T) {
		small, big := &fakeJudgeModel{}, &fakeJudgeModel{}
		res, err := newTestJudge("modelRoles: { guard: acme/guard }\n", small, big).Pick(context.Background(), judgeInput())
		if !errors.Is(err, gate.ErrModelUnresolved) || res.BotIDs != nil || res.Model != "" {
			t.Fatalf("Pick = %+v, %v", res, err)
		}
		if small.calls()+big.calls() != 0 {
			t.Fatal("未配置时不应调模型")
		}
	})
	t.Run("没有同意", func(t *testing.T) {
		small, big := &fakeJudgeModel{}, &fakeJudgeModel{}
		j := NewJudge(gate.NewCaller(gate.Config{
			Upstream: fakeJudgeUpstreams{"small": small, "big": big},
			Models: func(context.Context) ([]gate.ModelRef, error) {
				return gate.ResolveModels([]byte(bothModels), gate.JudgeRole)
			},
			Consent: func(context.Context, string, string) error { return errors.New("not consented") },
		}))
		_, err := j.Pick(context.Background(), judgeInput())
		if err == nil || !strings.Contains(err.Error(), "AI data consent") || small.calls()+big.calls() != 0 {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestJudgeNoCandidates(t *testing.T) {
	small, big := &fakeJudgeModel{}, &fakeJudgeModel{}
	in := judgeInput()
	in.Candidates = nil
	res, err := newTestJudge(bothModels, small, big).Pick(context.Background(), in)
	if err != nil || len(res.BotIDs) != 0 || small.calls() != 0 {
		t.Fatalf("Pick = %+v, %v", res, err)
	}
}
