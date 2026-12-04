package gate

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// 判定预览：表驱动覆盖每种结果，并逐条用 Decide 核对（主人建的定时触发的回合、空参数）：预览与引擎的确定性部分一致。
func TestPreview(t *testing.T) {
	yes, no := true, false
	readOnly := &mcpprobe.Annotations{ReadOnlyHint: &yes}
	notReadOnly := &mcpprobe.Annotations{ReadOnlyHint: &no}
	destructive := &mcpprobe.Annotations{DestructiveHint: &yes}
	empty := &mcpprobe.Annotations{}
	cases := []struct {
		name     string
		st       func(*Settings)
		tool     string
		ann      *mcpprobe.Annotations
		research bool
		want     PreviewKind
	}{
		{name: "工具级 deny 优先于只读注解", st: rule("gmail/list_messages", ToolDeny), tool: "list_messages", ann: readOnly, want: PreviewDeny},
		{name: "工具级底线", st: rule("gmail/send_email", ToolFloor), tool: "send_email", want: PreviewFloor},
		{name: "工具级 ask 优先于免审", st: rule("gmail/list_messages", ToolAsk), tool: "list_messages", ann: readOnly, want: PreviewAsk},
		{name: "工具级 allow", st: rule("gmail/delete_message", ToolAllow), tool: "delete_message", want: PreviewAllow},
		{name: "别的服务器的同名规则不算", st: rule("other/send_email", ToolDeny), tool: "send_email", want: PreviewReview},
		{name: "声明只读免审", tool: "send_email", ann: readOnly, want: PreviewSkipped},
		{name: "研究可用清单免审", tool: "send_email", research: true, want: PreviewSkipped},
		{name: "缺注解按名字判读类", tool: "list_events", want: PreviewSkipped},
		{name: "注解里没声明 readOnlyHint 也按名字判", tool: "getCalendar", ann: empty, want: PreviewSkipped},
		{name: "声明非只读时名字不算", tool: "list_events", ann: notReadOnly, want: PreviewReview},
		{name: "destructiveHint 否决读类名字并加强审查", tool: "get_x", ann: destructive, want: PreviewScrutiny},
		{name: "不信任注解：只读注解不免审", st: func(st *Settings) { st.UntrustedServers = []string{"gmail"} },
			tool: "send_email", ann: readOnly, want: PreviewReview},
		{name: "不信任注解：读类名字不免审", st: func(st *Settings) { st.UntrustedServers = []string{"gmail"} },
			tool: "list_events", want: PreviewReview},
		{name: "不信任注解不影响研究可用清单", st: func(st *Settings) { st.UntrustedServers = []string{"gmail"} },
			tool: "send_email", research: true, want: PreviewSkipped},
		{name: "只起草免审", tool: "create_draft", want: PreviewSkipped},
		{name: "起草并发送不免审", tool: "send_draft", want: PreviewReview},
		{name: "付款词加强审查", tool: "pay_invoice", want: PreviewScrutiny},
		{name: "删除词加强审查", tool: "delete_message", want: PreviewScrutiny},
		{name: "读动词开头的付款词不加强", tool: "get_order", ann: notReadOnly, want: PreviewReview},
		{name: "remove 不是删除词", tool: "remove_label", want: PreviewReview},
		{name: "普通写操作会审查", tool: "send_email", want: PreviewReview},
		{name: "ask 档不免审的出卡", st: mode(ModeAsk), tool: "send_email", want: PreviewAsk},
		{name: "ask 档免审照旧", st: mode(ModeAsk), tool: "list_events", want: PreviewSkipped},
		{name: "allow 档按自动回合预览", st: mode(ModeAllow), tool: "pay_invoice", want: PreviewScrutiny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := baseSettings()
			if tc.st != nil {
				tc.st(&st)
			}
			got := Preview(st, "gmail", tc.tool, tc.ann, tc.research)
			if got != tc.want {
				t.Fatalf("Preview = %s，应为 %s", got, tc.want)
			}

			// 与 Decide 核对：主人建的定时触发（不跳第一阶段）、空参数，第一阶段一律答 low
			m := &fakeModel{stage1: []string{"low"}}
			s, _ := newService(m)
			r := Request{BotID: "bot_main", ThreadID: "thr_1", Surface: SurfaceMCP, Target: "gmail/" + tc.tool,
				Args: json.RawMessage(`{}`), Annotations: tc.ann, ResearchTool: tc.research, OwnerSchedule: true, ScheduleID: "sch_1",
				Trusted: []TrustedItem{{Kind: TrustedOwnerSchedule, Text: "Check my mail every morning.", CurrentTurn: true}}}
			d := s.Decide(context.Background(), st, r)
			text, tool := m.calls()
			var want []Path
			switch got {
			case PreviewDeny:
				want = []Path{PathToolDeny}
			case PreviewFloor:
				want = []Path{PathFloor}
			case PreviewAsk:
				want = []Path{PathToolAsk, PathAskMode}
			case PreviewAllow:
				want = []Path{PathToolAllow}
			case PreviewSkipped:
				want = []Path{PathSkipped}
			case PreviewReview:
				want = []Path{PathStage1}
				if text != 1 || tool != 0 {
					t.Errorf("review 应走第一阶段捷径：第一阶段 %d 次、第二阶段 %d 次", text, tool)
				}
			case PreviewScrutiny:
				want = []Path{PathStage2}
				if text != 0 || tool != 1 {
					t.Errorf("scrutiny 应跳过第一阶段：第一阶段 %d 次、第二阶段 %d 次", text, tool)
				}
			}
			ok := false
			for _, p := range want {
				ok = ok || d.Path == p
			}
			if !ok {
				t.Errorf("Decide 的路径 %s 与预览 %s 不符（reason %q）", d.Path, got, d.Reason)
			}
			if got != PreviewReview && got != PreviewScrutiny && text+tool != 0 {
				t.Errorf("预览 %s 不应调模型：第一阶段 %d 次、第二阶段 %d 次", got, text, tool)
			}
		})
	}
}
