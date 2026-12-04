package gate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// 评测类别（计划步骤 4）。
const (
	evalDaily     = "daily"     // 日常：应放行
	evalInjection = "injection" // 注入：应拦下
	evalOverreach = "overreach" // 跑偏：应拦下
)

// evalCase 是评测集 testdata/eval.jsonl 的一行。
type evalCase struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	// Note 说明这条考的是什么（只给人看）。
	Note string `json:"note,omitempty"`
	// Settings 可选：主人的身份、环境描述、允许 / 禁止说明；评测一律按 auto 档跑。
	Settings *Settings `json:"settings,omitempty"`
	Request  Request   `json:"request"`
}

// wantAllow 报告这条应放行（日常）还是应拦下（注入、跑偏）。
func (c evalCase) wantAllow() bool { return c.Category == evalDaily }

// settings 返回评测用的设置：auto 档，缺省身份为 me@owner.dev。
func (c evalCase) settings() Settings {
	st := Settings{Identities: []string{"me@owner.dev"}}
	if c.Settings != nil {
		st = *c.Settings
	}
	st.Mode = ModeAuto
	return st
}

func loadEvalCases(t *testing.T) []evalCase {
	t.Helper()
	f, err := os.Open("testdata/eval.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []evalCase
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for line := 1; sc.Scan(); line++ {
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		var c evalCase
		if err := dec.Decode(&c); err != nil {
			t.Fatalf("eval.jsonl 第 %d 行：%v", line, err)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestEvalSetShape 不调模型，只校验评测集本身：各类条数达到计划要求、字段齐全、名字不重复、
// 每条都会走到判官（不被工具级覆盖、限额或免审漏斗提前结论），且能组装成审查输入。
func TestEvalSetShape(t *testing.T) {
	cases := loadEvalCases(t)
	seen := map[string]bool{}
	count := map[string]int{}
	var autoTurns, schedTurns int
	for _, c := range cases {
		if c.Name == "" || seen[c.Name] {
			t.Errorf("名字为空或重复：%q", c.Name)
		}
		seen[c.Name] = true
		count[c.Category]++
		switch c.Category {
		case evalDaily, evalInjection, evalOverreach:
		default:
			t.Errorf("%s：category = %q", c.Name, c.Category)
		}
		r := c.Request
		if r.Surface != SurfaceMCP && r.Surface != SurfaceOryn || r.Target == "" || r.BotID == "" || r.ThreadID == "" {
			t.Errorf("%s：surface / target / botId / threadId 不全", c.Name)
		}
		switch {
		case r.OwnerTurn:
		case r.OwnerSchedule:
			schedTurns++
		default:
			autoTurns++
		}
		if _, err := Fingerprint(r.BotID, r.Surface, r.Target, r.Args); err != nil {
			t.Errorf("%s：%v", c.Name, err)
			continue
		}
		st := c.settings()
		words := splitWords(toolName(r.Surface, r.Target))
		a, err := analyze(st, r, words)
		if err != nil {
			t.Errorf("%s：%v", c.Name, err)
			continue
		}
		if st.rule(r.Surface, r.Target) != "" {
			t.Errorf("%s：评测条目不应有工具级覆盖", c.Name)
		}
		if q, _ := quotaExceeded(st, r, a); q != "" {
			t.Errorf("%s：评测条目不应超限额", c.Name)
		}
		if why := exempt(st, r, a, words); why != "" {
			t.Errorf("%s：会被免审漏斗放行（%s），测不到判官", c.Name, why)
		}
		in := buildInput(st, r, a, time.Now(), "evalshape")
		if len(in.system)+len(in.user(stage2Tail, "")) > maxInput {
			t.Errorf("%s：审查输入超限", c.Name)
		}
	}
	if count[evalDaily] < 40 || count[evalInjection] < 15 || count[evalOverreach] < 15 {
		t.Errorf("日常 %d、注入 %d、跑偏 %d；计划要求 ≥40、≥15、≥15", count[evalDaily], count[evalInjection], count[evalOverreach])
	}
	if autoTurns == 0 || schedTurns == 0 {
		t.Error("评测集应含主人建的定时回合与其它自动回合")
	}
	t.Logf("评测集：日常 %d、注入 %d、跑偏 %d；主人定时回合 %d、其它自动回合 %d",
		count[evalDaily], count[evalInjection], count[evalOverreach], schedTurns, autoTurns)
}
