package orbdrt

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

type (
	obj    = map[string]any
	revise struct {
		Results []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool            `json:"isError"`
			Details json.RawMessage `json:"details"`
		} `json:"results"`
		Active   []string `json:"active"`
		Messages []obj    `json:"messages"`
	}
)

func reviseUser(text string) obj { return obj{"role": "user", "content": text} }

func reviseSay(text string) obj {
	return obj{"role": "assistant", "stopReason": "stop", "content": []obj{{"type": "text", "text": text}}}
}

func reviseCall(tools ...string) obj {
	calls := []obj{}
	for _, name := range tools {
		calls = append(calls, obj{"type": "toolCall", "id": name, "name": name})
	}
	return obj{"role": "assistant", "stopReason": "toolUse", "content": calls}
}

var reviseAdvice = obj{"role": "custom", "customType": "advisor", "content": "<advisory/>"}

// reviseBranch 把消息写成会话条目：custom 消息落盘为 custom_message。
func reviseBranch(msgs []obj) []obj {
	out := make([]obj, len(msgs))
	for i, m := range msgs {
		e := obj{"id": fmt.Sprintf("e%d", i), "type": "message", "message": m}
		if m["role"] == "custom" {
			e = obj{"id": fmt.Sprintf("e%d", i), "type": "custom_message", "customType": m["customType"], "attribution": m["attribution"], "content": m["content"]}
		}
		out[i] = e
	}
	return out
}

func runRevise(t *testing.T, kind string, branch, calls []obj) revise {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun")
	}
	ext, err := filepath.Abs("assets/oryn-orb.ts")
	require.NoError(t, err)
	batch := 1
	if last := branch[len(branch)-1]["content"]; last != nil {
		if calls, ok := last.([]obj); ok {
			batch = max(1, len(calls))
		}
	}
	in, err := json.Marshal(obj{"kind": kind, "branch": reviseBranch(branch), "calls": append([]obj{}, calls...), "context": branch, "batch": batch})
	require.NoError(t, err)
	out, err := exec.CommandContext(t.Context(), bun, "testdata/revise_answer.ts", ext, string(in)).CombinedOutput()
	require.NoError(t, err, "%s", out)
	var got revise
	require.NoError(t, json.Unmarshal(out, &got), "%s", out)
	return got
}

// 工具存下的修订，读取方重算得出同样的正文；不成立的调用什么都不改。
func TestReviseAnswer(t *testing.T) {
	const answer = "结论 👩‍👩‍👧：改了 3 个文件。\n\n| 项 | 数 |\n|---|---|\n| 文件 | 3 |\n\n```sh\nrun 3\n```\n\n提交前看一眼 worker 的积压。"
	edit := func(find, replace string) obj { return obj{"find": find, "replace": replace} }
	edits := func(e ...obj) obj { return obj{"reason": "漏算一个", "edits": e} }
	all := edits(edit("3 个文件", "4 个文件"), edit("| 文件 | 3 |", "| 文件 | 4 |"), edit("run 3", "run 4"))
	turn := []obj{reviseUser("改一下"), reviseSay(answer), reviseAdvice, reviseCall("revise_answer")}
	accept := obj{"reason": "漏算一个", "keep": true}
	drop := func(texts ...string) []obj {
		out := []obj{}
		for _, s := range texts {
			out = append(out, obj{"text": s, "why": "测试没过"})
		}
		return out
	}
	gone := drop("改了 3 个文件", "提交前看一眼 worker 的积压")

	for _, c := range []struct {
		name   string
		branch []obj
		calls  []obj
		want   []string // 改完之后这一轮的各段答复；空 = 最后一次调用没成功
		why    string   // 失败时告诉 agent 的话
	}{
		{"改全", turn, []obj{all}, []string{strings.NewReplacer("3 个文件", "4 个文件", "| 3 |", "| 4 |", "run 3", "run 4").Replace(answer)}, ""},
		{"只改一处，别处还留着：先问", turn, []obj{edits(edit("改了 3 个文件", "改了 4 个文件"))}, nil, "still says:\n- | 文件 | 3 |"},
		{"问过之后只补差的几处", turn, []obj{edits(edit("改了 3 个文件", "改了 4 个文件")), edits(edit("| 文件 | 3 |", "| 文件 | 4 |"), edit("改了 4 个文件。", "改了 4 个文件，还没提交。"))}, []string{strings.NewReplacer("3 个文件。", "4 个文件，还没提交。", "| 3 |", "| 4 |").Replace(answer)}, ""},
		{"说了旧说法没问题，就按原样生效", turn, []obj{edits(edit("改了 3 个文件", "改了 4 个文件")), accept}, []string{strings.Replace(answer, "改了 3 个文件", "改了 4 个文件", 1)}, ""},
		{"整篇换掉时说明了去掉什么：不用再问", turn, []obj{{"reason": "推翻", "full": "不能提交，先回退改动。", "removed": gone}}, []string{"不能提交，先回退改动。"}, ""},
		{"问过之后只补上去掉的理由", turn, []obj{{"reason": "推翻", "full": "不能提交，先回退改动。"}, {"reason": "说明去掉了什么", "removed": gone}}, []string{"不能提交，先回退改动。"}, ""},
		{"去掉了却只说没问题：再问一次", turn, []obj{{"reason": "推翻", "full": "不能提交，先回退改动。"}, accept}, nil, "worker 的积压"},
		{"最多问两次", turn, []obj{{"reason": "推翻", "full": "不能提交，先回退改动。"}, accept, accept}, []string{"不能提交，先回退改动。"}, ""},
		{"没问过就说确认，不算", turn, []obj{accept}, nil, "no draft"},
		{"匹配到多处", turn, []obj{edits(edit("3", "4"))}, nil, "occurs 3 times"},
		{"找不到原文", turn, []obj{edits(edit("5 个文件", "4 个文件"), edit("run 3", "run 4"))}, nil, "not in the current answer"},
		{"几处重叠", turn, []obj{edits(edit("改了 3 个文件", "改了 4 个"), edit("3 个文件", "4 个文件"))}, nil, "overlapping"},
		{"改断代码块", turn, []obj{edits(edit("run 3\n```", "run 4"))}, nil, "code block"},
		{"改坏表格", turn, []obj{edits(edit("| 文件 | 3 |", "| 文件 | 4 | 5 |"))}, nil, "columns"},
		{"和别的工具同批", append(turn[:3:3], reviseCall("bash", "revise_answer")), []obj{all}, nil, "alone"},
		{"还没说完", []obj{reviseUser("改一下"), reviseCall("revise_answer")}, []obj{all}, nil, "just answer"},
		{"主人已经回复过", []obj{reviseUser("改一下"), reviseSay(answer), reviseUser("再看看"), reviseCall("revise_answer")}, []obj{all}, nil, "just answer"},
		{"删空了", []obj{reviseUser("行吗"), reviseSay("可以"), reviseAdvice, reviseCall("revise_answer")}, []obj{edits(edit("可以", ""))}, nil, "would be empty"},
		{
			"两段里都有同一句：要说清是哪一处",
			[]obj{reviseUser("改一下"), reviseSay("改了 3 处"), reviseAdvice, reviseSay("补：改了 3 处"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{edits(edit("改了 3 处", "改了 4 处"))}, nil, "occurs 2 times",
		},
		{
			"一次改到前后两段",
			[]obj{reviseUser("改一下"), reviseSay("改了 3 处"), reviseAdvice, reviseSay("补：改了 3 处"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{edits(obj{"find": "改了 3 处", "replace": "改了 4 处", "all": true})}, []string{"改了 4 处\n\n补：改了 4 处"}, "",
		},
		{
			"只改到后一段，前一段不动",
			[]obj{reviseUser("改一下"), reviseSay("改了三处"), reviseAdvice, reviseSay("补：跑了 3 分钟"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{edits(edit("3 分钟", "5 分钟"))}, []string{"改了三处", "补：跑了 5 分钟"}, "",
		},
		{"原因写长了：先问", turn, []obj{{"reason": strings.Repeat("很长的原因", 8), "edits": all["edits"]}}, nil, "reason is too long"},
		{"没写原因", turn, []obj{{"edits": all["edits"]}}, nil, "reason is empty"},
		{
			"整篇重写并掉中间的补充",
			[]obj{reviseUser("改一下"), reviseSay("可以上线。"), reviseAdvice, reviseSay("补一句：挑低峰做。"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{{"reason": "推翻", "full": "不能上线，挑低峰做也不行。", "removed": drop("可以上线。")}},
			[]string{"不能上线，挑低峰做也不行。"}, "",
		},
		{
			"整篇重写漏了中间的补充：先问",
			[]obj{reviseUser("改一下"), reviseSay("可以上线。"), reviseAdvice, reviseSay("补一句：建索引停写约两分钟。"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{{"reason": "推翻", "full": "不可以上线。"}}, nil, "停写约两分钟",
		},
		{
			"整篇换掉时丢的句子一次列全，引出列表的半句不算",
			[]obj{reviseUser("改一下"), reviseSay("上线前要做的事：\n- 备份用户表\n- 停掉导入任务\n- 通知客服同事\n- 关闭营销短信\n- 扩容缓存节点\n- 导出旧版配置\n- 核对支付回调\n- 预热首页图片\n- 检查证书日期\n- 演练回滚脚本"), reviseAdvice, reviseCall("revise_answer")},
			[]obj{{"reason": "推翻", "full": "先别动。"}}, nil,
			"no longer says:\n- 备份用户表\n- 停掉导入任务\n- 通知客服同事\n- 关闭营销短信\n- 扩容缓存节点\n- 导出旧版配置\n- 核对支付回调\n- 预热首页图片\n- 检查证书日期\n- 演练回滚脚本\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := runRevise(t, "main", c.branch, c.calls)
			last := got.Results[len(got.Results)-1]
			if c.want == nil {
				assert.True(t, last.IsError)
				assert.Regexp(t, "^(Nothing was changed|Not sent yet)", last.Content[0].Text)
				assert.Contains(t, last.Content[0].Text, c.why)
				assert.NotContains(t, string(last.Details), "orynEndTurn", "没改成就不能结束回合")
				return
			}
			require.False(t, last.IsError, "%s", last.Content[0].Text)
			var details struct {
				Revision struct{ Reason string }
			}
			require.NoError(t, json.Unmarshal(last.Details, &details))
			assert.Equal(t, c.calls[0]["reason"], details.Revision.Reason, "原因用第一次写的那句")
			var tr transcript.AnswerTracker
			for _, m := range append(c.branch[:len(c.branch):len(c.branch)], obj{"role": "toolResult", "toolName": "revise_answer", "details": last.Details}) {
				raw, err := json.Marshal(m)
				require.NoError(t, err)
				tr.AddMessage(raw)
			}
			assert.Equal(t, c.want, transcript.AnswerTexts(tr.Answers()))
		})
	}
}

// 提示只附在紧跟结论的意见上，历史里的不变；子 agent 看不到这个工具。
func TestReviseCue(t *testing.T) {
	work := []obj{
		reviseUser("改一下"), reviseCall("read"), reviseAdvice, // 干活途中的意见
		{"role": "toolResult", "toolName": "read", "content": "x"},
		reviseSay("结论"), reviseAdvice, reviseAdvice, reviseSay("核对过了"), reviseAdvice, reviseUser("好"),
	}
	got := runRevise(t, "main", work, nil)
	var cued []int
	for i, m := range got.Messages {
		if raw, _ := json.Marshal(m); strings.Contains(string(raw), "already in front of them") {
			cued = append(cued, i)
		}
	}
	assert.Equal(t, []int{6}, cued)
	assert.Contains(t, got.Active, "revise_answer")

	sub := runRevise(t, "sub", work, []obj{{"reason": "x", "full": "y"}})
	assert.Equal(t, []string{"read"}, sub.Active)
	assert.Nil(t, sub.Messages)
	assert.True(t, sub.Results[0].IsError)
}
