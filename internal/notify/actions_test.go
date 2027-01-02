package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
	"github.com/Lynricsy/Oryn/internal/webpush/webpushtest"
)

func frame(v map[string]any) json.RawMessage {
	v["type"], v["id"] = "extension_ui_request", "r1"
	b, _ := json.Marshal(v)
	return b
}

// 推送载荷只给能一触作答、且正文完整说明了问题的 input 带按钮。
func TestPushPayloadActions(t *testing.T) {
	approval := "Allow tool: bash\nReason: writes outside cwd\nCommand: rm -rf /tmp/x"
	risky := "Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash"
	long := "Allow tool: bash\nCommand: " + strings.Repeat("x", 300)
	edit := "Allow tool: edit\nFile: a.ts"
	lines := "Allow tool: bash\nCommand: 1\n2\n3\n4\n5\n6\n7\n8"
	type act = map[string]any
	cases := []struct {
		name string
		m    Message
		acts []act
		body string
	}{
		{"两项 select", Message{Request: frame(map[string]any{"method": "select", "title": "选 A 还是 B？", "options": []string{"A", "B"}})},
			[]act{{"i": 0.0, "label": "A"}, {"i": 1.0, "label": "B"}}, "选 A 还是 B？"},
		{"工具审批：正文是完整多行标题（含命令）", Message{Request: frame(map[string]any{"method": "select", "title": approval, "options": []string{"Approve", "Deny"}})},
			[]act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}}, approval},
		{"confirm：带说明，按钮标 yes / no 供客户端本地化", Message{Request: frame(map[string]any{"method": "confirm", "title": "Overwrite?", "message": "a.md exists"})},
			[]act{{"i": 0.0, "label": "Yes", "role": "yes"}, {"i": 1.0, "label": "No", "role": "no"}}, "Overwrite?\na.md exists"},
		{"单题单选 ask", Message{Request: frame(map[string]any{"method": "ask", "questions": []any{map[string]any{"id": "q", "question": "继续？", "options": []any{map[string]any{"label": "是"}, map[string]any{"label": "否"}, map[string]any{"label": "稍后"}}}}})},
			[]act{{"i": 0.0, "label": "是"}, {"i": 1.0, "label": "否"}, {"i": 2.0, "label": "稍后"}}, "继续？"},
		{"四个选项", Message{Body: "摘要", Request: frame(map[string]any{"method": "select", "title": "选", "options": []string{"a", "b", "c", "d"}})}, nil, "摘要"},
		{"一个选项", Message{Body: "摘要", Request: frame(map[string]any{"method": "select", "title": "选", "options": []string{"a"}})}, nil, "摘要"},
		{"选项过长", Message{Body: "摘要", Request: frame(map[string]any{"method": "select", "title": "选", "options": []string{"a", strings.Repeat("长", 25)}})}, nil, "摘要"},
		{"命中危险规则的审批：照样能批，标高风险", Message{Body: risky, Request: frame(map[string]any{"method": "select", "title": risky, "options": []string{"Approve", "Deny"}})}, []act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}}, text("zh-CN", "highRisk") + "\n" + risky},
		{"编辑审批只有文件名：写明没显示全", Message{Body: edit, Request: frame(map[string]any{"method": "select", "title": edit, "options": []string{"Approve", "Deny"}})}, []act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}}, edit + "\n" + text("zh-CN", "partial")},
		{"八行短命令", Message{Body: lines, Request: frame(map[string]any{"method": "select", "title": lines, "options": []string{"Approve", "Deny"}})}, []act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}}, lines},
		{"审批放不下：截断并写明，照样能批", Message{Body: long, Request: frame(map[string]any{"method": "select", "title": long, "options": []string{"Approve", "Deny"}})}, []act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}},
			truncate(long, maxPushBody-utf8Len(text("zh-CN", "partial"))-1) + "\n" + text("zh-CN", "partial")},
		{"提问放不下：不给按钮", Message{Body: "摘要", Request: frame(map[string]any{"method": "select", "title": strings.Repeat("长", 301), "options": []string{"a", "b"}})}, nil, "摘要"},
		{"文字输入", Message{Body: "名字？", Request: frame(map[string]any{"method": "input", "title": "名字？"})}, nil, "名字？"},
		{"密钥输入", Message{Body: "Token", Request: frame(map[string]any{"method": "input", "title": "Token", "secret": true})}, nil, "Token"},
		{"多选 ask", Message{Body: "选", Request: frame(map[string]any{"method": "ask", "questions": []any{map[string]any{"id": "q", "question": "选", "multi": true, "options": []any{map[string]any{"label": "a"}, map[string]any{"label": "b"}}}}})}, nil, "选"},
		{"单字段单选表单", Message{Body: "表单", Request: frame(map[string]any{"method": "form", "sections": []any{map[string]any{"blocks": []any{map[string]any{"kind": "field", "field": map[string]any{"kind": "choice", "name": "x", "options": []any{map[string]any{"value": "a", "label": []any{map[string]any{"text": "A"}}}, map[string]any{"value": "b", "label": []any{map[string]any{"text": "B"}}}}}}}}}})}, nil, "表单"},
		{"提问里的排版符号去掉", Message{Request: frame(map[string]any{"method": "ask", "questions": []any{map[string]any{"id": "q", "question": "把 `main` **直接**合并？见 [PR](https://x.dev/1)", "options": []any{map[string]any{"label": "是"}, map[string]any{"label": "否"}}}}})},
			[]act{{"i": 0.0, "label": "是"}, {"i": 1.0, "label": "否"}}, "把 main 直接合并？见 PR"},
		{"提问带代码块时用原文", Message{Request: frame(map[string]any{"method": "ask", "questions": []any{map[string]any{"id": "q", "question": "执行？\n~~~\ngit fetch\ngit reset --hard\n~~~", "options": []any{map[string]any{"label": "是"}, map[string]any{"label": "否"}}}}})},
			[]act{{"i": 0.0, "label": "是"}, {"i": 1.0, "label": "否"}}, "执行？\n~~~\ngit fetch\ngit reset --hard\n~~~"},
		{"审批的命令原样", Message{Request: frame(map[string]any{"method": "select", "title": "Allow tool: bash\nCommand: rm **/`a`*", "options": []string{"Approve", "Deny"}})},
			[]act{{"i": 0.0, "label": "Approve"}, {"i": 1.0, "label": "Deny"}}, "Allow tool: bash\nCommand: rm **/`a`*"},
		{"计划审批", Message{Body: "", Request: json.RawMessage(`{"type":"plan_proposal","title":"计划"}`)}, nil, ""},
		{"已解决", Message{Body: "选 A 还是 B？", Resolved: true, Request: uiFrame("r1")}, nil, "选 A 还是 B？"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.m.NotificationID, c.m.Kind, c.m.ThreadID, c.m.Title = "ntf_1", KindInput, "T-1", "线程"
			b, err := pushPayload(c.m)
			require.NoError(t, err)
			var p map[string]any
			require.NoError(t, json.Unmarshal(b, &p))
			assert.Equal(t, c.body, p["body"])
			if c.acts == nil {
				assert.NotContains(t, p, "actions")
				return
			}
			got := []act{}
			for _, a := range p["actions"].([]any) {
				got = append(got, a.(map[string]any))
			}
			assert.Equal(t, c.acts, got)
		})
	}
	// 不是 input：从不带按钮
	b, err := pushPayload(Message{NotificationID: "ntf_1", Kind: KindDone, ThreadID: "T-1", Title: "t", Request: uiFrame("r1")})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "actions")
	// 撤回消息只有 v / kind / id / tag
	b, err = pushPayload(Message{NotificationID: "ntf_1", Kind: KindInput, ThreadID: "T-0123456789abcdef", Title: "t", Body: "b", Withdraw: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1,"kind":"withdraw","id":"ntf_1","tag":"oryn-456789abcdef"}`, string(b))
}

// 系统通知与第三方渠道没有 Nerd 字体：卡片的 Nerd 字形图标去掉，emoji 卡片原样。
func TestDeliveredTitleDropsNerdIcon(t *testing.T) {
	var p struct{ Title string }
	b, err := pushPayload(Message{NotificationID: "ntf_1", Kind: KindDone, ThreadID: "T-1", Title: "\U000F0668 WS: Rework reconnect"})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &p))
	assert.Equal(t, "WS: Rework reconnect", p.Title)
	assert.Equal(t, "WS: Rework reconnect", displayTitle(Message{Title: "\U000F0668 WS: Rework reconnect"}))
	assert.Equal(t, "🧪 FLAKY: Fix tests", displayTitle(Message{Title: "🧪 FLAKY: Fix tests"}))
}

func TestApplePush(t *testing.T) {
	assert.True(t, applePush("https://web.push.apple.com/QF0abc"))
	assert.True(t, applePush("https://api.push.apple.com/x"))
	assert.False(t, applePush("https://fcm.googleapis.com/fcm/send/x"))
	assert.False(t, applePush("https://evilpush.apple.com.example/x"))
}

// inputNotification 发出一条 input 通知并返回它。
func (f *fixture) inputNotification(threadID, requestID string, fr json.RawMessage) db.Notification {
	f.t.Helper()
	f.s.InputRequested(threads.InputEvent{ThreadID: threadID, RequestID: requestID, Frame: fr})
	f.flush()
	for _, n := range f.notifications() {
		if n.RequestID != nil && *n.RequestID == requestID {
			return n
		}
	}
	f.t.Fatalf("no notification for %s", requestID)
	return db.Notification{}
}

func TestWorkspaceDeletionNotification(t *testing.T) {
	f := newFixture(t)
	id := f.thread("审批")
	const warning = `要删除共享电脑上的 "/home/user/workspace" 吗？Oryn 没有备份。`
	const detail = "Arguments:\n  command: rm -rf ~/workspace"
	const title = "Allow tool: computer_bash\nReason: Critical pattern detected\nWorkspace deletion: " + warning + "\n" + detail
	req := frame(map[string]any{"method": "select", "title": title, "options": []string{"Approve", "Deny"}})
	n := f.inputNotification(id, "r1", req)
	assert.Equal(t, warning, n.Body, "收件箱一句话")
	quick := QuickAnswer(n)
	require.NotNil(t, quick)
	assert.Equal(t, title, quick.Question, "快答协议保留头部，交网页按固定行识别")
	assert.NotNil(t, quick.High)
	m := Message{Kind: KindInput, ThreadID: id, Request: req, Locale: "zh-CN"}
	_, body, ok := pushActions(m)
	require.True(t, ok)
	assert.Equal(t, text("zh-CN", "highRisk")+"\n"+warning+"\n"+detail, body)
	msg, _ := telegramText(m)
	assert.Contains(t, msg, body)
	assert.NotContains(t, msg, "Workspace deletion:")
}

func TestQuickChoiceDesktopAsk(t *testing.T) {
	both := []string{"完成", "跳过"}
	for _, tc := range []struct {
		name    string
		title   string
		options []string
		allow   bool
	}{
		{"登录", "需要你操作桌面（登录）：登录 GitHub", both, false},
		{"验证码", "需要你操作桌面（输入验证码）：短信", both, false},
		{"多行原因", "需要你操作桌面（人工验证）：完成验证\n再继续", both, false},
		{"其他", "需要你操作桌面：确认", both, false},
		{"普通二选一", "任务进度？", both, true},
		{"选项顺序不同", "需要你操作桌面：确认", []string{"跳过", "完成"}, true},
		{"未知事项", "需要你操作桌面（未知）：确认", both, true},
		{"缺少原因", "需要你操作桌面：", both, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := frame(map[string]any{"method": "select", "title": tc.title, "options": tc.options})
			_, ok := quickChoice(req)
			assert.Equal(t, tc.allow, ok)
		})
	}
	for _, key := range []string{"kind", "source"} {
		t.Run(key, func(t *testing.T) {
			req := frame(map[string]any{"method": "select", "title": "请操作", "options": both, key: "desktop_ask"})
			_, ok := quickChoice(req)
			assert.False(t, ok)
		})
	}
}

func TestDesktopAskOnlyOpensThread(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	req := frame(map[string]any{"method": "select", "title": "需要你操作桌面（登录）：登录 GitHub", "options": []string{"完成", "跳过"}})
	n := f.inputNotification(id, "r1", req)
	assert.Nil(t, QuickAnswer(n))
	b, err := pushPayload(Message{NotificationID: n.ID, Kind: KindInput, ThreadID: id, Request: req, Body: n.Body})
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(b, &payload))
	assert.NotContains(t, payload, "actions")
	assert.Equal(t, "/t/"+id, payload["url"])
	for _, option := range []int{0, 1} {
		_, err := f.s.Answer(f.ctx, n.ID, option)
		assert.ErrorIs(t, err, errNotAnswerable)
	}
	assert.Empty(t, f.th.UICalls())
}

// 同一线程两处改同一个文件：提示写得一样、都看不到改了什么，分不清是哪一件，不能在对话以外批；处理掉一件后另一件照常。
func TestAnswerUnclear(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	edit := func(req, title string) db.Notification {
		b, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": req, "method": "select", "title": title, "options": []string{"Approve", "Deny"}})
		return f.inputNotification(id, req, b)
	}
	a, b := edit("r1", "Allow tool: edit\nFile: a.ts"), edit("r2", "Allow tool: edit\nFile: a.ts")
	other := edit("r3", "Allow tool: edit\nFile: b.ts")
	same, again := edit("r4", "Allow tool: bash\nCommand: ls"), edit("r5", "Allow tool: bash\nCommand: ls")
	for _, n := range []db.Notification{a, b} {
		_, err := f.s.Answer(f.ctx, n.ID, 0)
		assert.ErrorIs(t, err, errNotAnswerable)
	}
	assert.Empty(t, f.th.UICalls())
	for _, n := range []db.Notification{other, same, again} {
		_, err := f.s.Answer(f.ctx, n.ID, 0)
		assert.NoError(t, err)
	}
	f.s.InputResolved(id, "r1")
	f.flush()
	_, err := f.s.Answer(f.ctx, b.ID, 0)
	require.NoError(t, err)
	calls := f.th.UICalls()
	assert.Contains(t, string(calls[len(calls)-1].Frame), `"r2"`)
}

// 没有人作答就过期、撤回了的：不交给线程，说清楚是过期，不说成别处答过。
func TestAnswerExpired(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	req := frame(map[string]any{"method": "select", "title": "Allow tool: bash\nCommand: ls", "options": []string{"Approve", "Deny"}})
	n := f.inputNotification(id, "r1", req)
	f.th.mu.Lock()
	f.th.uiErr = threads.ErrUIExpired // 还没记成已解决就点了
	f.th.mu.Unlock()
	_, err := f.s.Answer(f.ctx, n.ID, 0)
	assert.ErrorIs(t, err, errInputExpired)
	f.th.mu.Lock()
	f.th.uiErr, f.th.uiExpired = nil, []string{"r1"}
	f.th.mu.Unlock()
	f.s.InputResolved(id, "r1")
	f.flush()
	_, err = f.s.Answer(f.ctx, n.ID, 0)
	assert.ErrorIs(t, err, errInputExpired)
	assert.Empty(t, f.th.UICalls())
}

// 两条长命令，推送上截掉的那段才不同：分不清是哪一件，后到的那条不带按钮，但标记还在；差别看得见、或内容全在的照常能批。
func TestPushUnclear(t *testing.T) {
	for _, locale := range []string{"zh-CN", "en"} {
		f := newFixture(t)
		id := f.thread("t")
		shown := func(_ json.RawMessage, c uiprompt.Choice) string { return approvalText(locale, c, maxPushBody) }
		same := func(a db.Notification, seen func(json.RawMessage, uiprompt.Choice) string) bool {
			c, ok := quickChoice(json.RawMessage(*a.Request))
			require.True(t, ok)
			got, err := f.s.unclear(f.ctx, a, c, requestWindow, seen)
			require.NoError(t, err)
			return got
		}
		n := 0
		cmd := func(at int, tail string) db.Notification {
			n++
			title := "Allow tool: bash\nCommand: " + strings.Repeat("x", at) + tail + strings.Repeat("y", 200)
			return f.inputNotification(id, fmt.Sprint("r", n), frame(map[string]any{"method": "select", "title": title, "options": []string{"Approve", "Deny"}}))
		}
		keep := maxPushBody - utf8Len("\n"+text(locale, "partial")) - 1 - utf8Len("Allow tool: bash\nCommand: ") // 推送上留得下的字数
		a := cmd(keep, "A")
		assert.False(t, same(a, shown), "只有一件")
		cmd(keep-1, "B")
		assert.False(t, same(a, shown), "差别看得见")
		cmd(keep, "B")
		assert.True(t, same(a, shown), "差别被截掉了")
		assert.False(t, same(a, wholeText), "站内显示全文")
		acts, body, ok := pushActions(Message{Kind: KindInput, ThreadID: id, Locale: locale, Request: json.RawMessage(*a.Request), Unclear: true})
		assert.True(t, ok)
		assert.Empty(t, acts)
		assert.Contains(t, body, text(locale, "partial"))
	}
}

type waitingAnswerThreads struct {
	*fakeThreads
	threadID string
	entered  chan struct{}
	release  chan struct{}
}

func (w *waitingAnswerThreads) UIResponse(ctx context.Context, threadID string, frame json.RawMessage) error {
	if threadID == w.threadID {
		close(w.entered)
		select {
		case <-w.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return w.fakeThreads.UIResponse(ctx, threadID, frame)
}

func TestAnswerWhileAnotherThreadWaits(t *testing.T) {
	f := newFixture(t)
	a, b := f.thread("a"), f.thread("b")
	first := f.inputNotification(a, "r1", uiFrame("r1"))
	second := f.inputNotification(b, "r2", uiFrame("r2"))
	w := &waitingAnswerThreads{f.th, a, make(chan struct{}), make(chan struct{})}
	f.s.th = w

	// 两次独立的通知按钮请求，第一条在等线程确认，不应拖住另一条。
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	one := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/notifications/"+first.ID+"/answer", nil)
	two := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+second.ID+"/answer", nil)
	done := make(chan error, 1)
	go func() {
		_, err := f.s.Answer(one.Context(), first.ID, 1)
		done <- err
	}()
	select {
	case <-w.entered:
	case err := <-done:
		t.Fatalf("first answer did not reach UIResponse: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tid, err := f.s.Answer(two.Context(), second.ID, 1)
	close(w.release)
	require.NoError(t, <-done)
	require.NoError(t, err)
	assert.Equal(t, b, tid)
	calls := f.th.UICalls()
	require.Len(t, calls, 2)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r2","value":"B"}`, string(calls[0].Frame))
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"B"}`, string(calls[1].Frame))
}

func TestAnswer(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	n := f.inputNotification(id, "r1", uiFrame("r1"))

	tid, err := f.s.Answer(f.ctx, n.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, id, tid)
	calls := f.th.UICalls()
	require.Len(t, calls, 1)
	assert.Equal(t, id, calls[0].ThreadID)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"B"}`, string(calls[0].Frame))

	var ne *Error
	_, err = f.s.Answer(f.ctx, n.ID, 2)
	require.ErrorAs(t, err, &ne)
	assert.Equal(t, "invalid_option", ne.Code)

	// 已在别处作答：线程服务先到先得
	f.th.mu.Lock()
	f.th.uiErr = threads.ErrUIResolved
	f.th.mu.Unlock()
	_, err = f.s.Answer(f.ctx, n.ID, 0)
	require.ErrorAs(t, err, &ne)
	assert.Equal(t, 409, ne.Status)
	assert.Equal(t, "input_resolved", ne.Code)
	f.th.mu.Lock()
	f.th.uiErr = nil
	f.th.mu.Unlock()

	// 通知已标为已解决：不再调线程服务
	f.s.InputResolved(id, "r1")
	f.flush()
	_, err = f.s.Answer(f.ctx, n.ID, 0)
	require.ErrorAs(t, err, &ne)
	assert.Equal(t, "input_resolved", ne.Code)
	assert.Len(t, f.th.UICalls(), 1)

	// 不能一触作答：文字输入、done
	text := f.inputNotification(id, "r2", frame(map[string]any{"method": "input", "title": "名字？"}))
	_, err = f.s.Answer(f.ctx, text.ID, 0)
	require.ErrorAs(t, err, &ne)
	assert.Equal(t, 422, ne.Status)
	assert.Equal(t, "not_answerable", ne.Code)
	f.done(id)
	for _, x := range f.notifications() {
		if x.Kind == KindDone {
			_, err = f.s.Answer(f.ctx, x.ID, 0)
			require.ErrorAs(t, err, &ne)
			assert.Equal(t, "not_answerable", ne.Code)
		}
	}

	_, err = f.s.Answer(f.ctx, "ntf_missing", 0)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestPrepareHeldNotification(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	ask := f.inputNotification(id, "pick", json.RawMessage(`{"type":"extension_ui_request","id":"pick","method":"ask",
		"questions":[{"id":"q","question":"选哪个？","options":[{"label":"甲"},{"label":"乙"}]}]}`))
	first, text := 0, "1"
	tid, resp, err := f.s.PrepareHeldNotification(f.ctx, ask.ID, &first, nil)
	require.NoError(t, err)
	assert.Equal(t, id, tid)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"pick","answers":[{"id":"q","selectedOptions":["甲"]}]}`, string(resp))

	// 四个选项的提问不能用通知按钮答，但能自己写；「1」不是第一项。
	many := f.inputNotification(id, "r1", asks["ask"])
	tid, resp, err = f.s.PrepareHeldNotification(f.ctx, many.ID, nil, &text)
	require.NoError(t, err)
	assert.Equal(t, id, tid)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","answers":[{"id":"q","selectedOptions":[],"customInput":"1"}]}`, string(resp))
	_, _, err = f.s.PrepareHeldNotification(f.ctx, many.ID, &first, nil)
	assert.ErrorIs(t, err, errNotAnswerable)

	var te *threads.Error
	_, _, err = f.s.PrepareHeldNotification(f.ctx, ask.ID, nil, nil)
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "invalid_request", te.Code)
	_, _, err = f.s.PrepareHeldNotification(f.ctx, ask.ID, &first, &text)
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "invalid_request", te.Code)

	outside, blank := 2, " \n"
	_, _, err = f.s.PrepareHeldNotification(f.ctx, ask.ID, &outside, nil)
	assert.ErrorIs(t, err, errInvalidOption)
	_, _, err = f.s.PrepareHeldNotification(f.ctx, ask.ID, nil, &blank)
	assert.ErrorIs(t, err, errInvalidText)
	f.s.InputResolved(id, "pick")
	f.flush()
	_, _, err = f.s.PrepareHeldNotification(f.ctx, ask.ID, &first, nil)
	assert.ErrorIs(t, err, errInputResolved)
	assert.Empty(t, f.th.UICalls(), "准备应答不能提前送出")
}

func TestPrepareHeldNotificationRejectsApproval(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	approval := frame(map[string]any{"method": "select", "title": "Allow tool: bash\nCommand: ls", "options": []string{"Approve", "Deny"}})
	n := f.inputNotification(id, "r1", approval)
	first := 0
	_, resp, err := f.s.PrepareHeldNotification(f.ctx, n.ID, &first, nil)
	assert.ErrorIs(t, err, errNotAnswerable)
	assert.Nil(t, resp)
	assert.Empty(t, f.th.UICalls())

	// 审批仍能通过原来的通知按钮直接答。
	_, err = f.s.Answer(f.ctx, n.ID, first)
	require.NoError(t, err)
	calls := f.th.UICalls()
	require.Len(t, calls, 1)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Approve"}`, string(calls[0].Frame))
}

// API 列表上的 quickAnswer：可一触作答的未决 input 带完整问题与选项（不受推送正文上限约束）；
// 已解决、文字输入与非 input 不带；请求解决时广播 notifications.resolved（站内作答按钮据此消失）。
func TestQuickAnswerAPI(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	long := "Allow tool: bash\nCommand: " + strings.Repeat("x", 300)
	f.inputNotification(id, "r1", frame(map[string]any{"method": "select", "title": long, "options": []string{"Approve", "Deny"}}))
	f.inputNotification(id, "r2", frame(map[string]any{"method": "confirm", "title": "Overwrite?", "message": "a.md exists"}))
	f.inputNotification(id, "r3", frame(map[string]any{"method": "input", "title": "名字？"}))
	r4 := f.inputNotification(id, "r4", uiFrame("r4"))
	f.inputNotification(id, "r5", frame(map[string]any{"method": "select", "title": "Allow tool: bash\nReason: Critical pattern detected\nCommand: rm -rf /", "options": []string{"Approve", "Deny"}}))
	require.Empty(t, f.out.Resolved())
	f.s.InputResolved(id, "r4")
	f.flush()
	assert.Equal(t, []string{r4.ID}, f.out.Resolved())

	list, err := f.s.List(f.ctx, 50, 0, false)
	require.NoError(t, err)
	got := map[string]*apigen.NotificationQuickAnswer{}
	for _, n := range list.Notifications {
		got[n.Body] = n.QuickAnswer
	}
	require.Len(t, got, 5)
	for body, q := range got {
		switch {
		case strings.Contains(body, "Critical pattern"):
			require.NotNil(t, q)
			assert.True(t, *q.High)
			assert.Nil(t, q.Partial)
		case strings.HasPrefix(body, "Allow tool"):
			require.NotNil(t, q)
			assert.Equal(t, long, q.Question)
			assert.Nil(t, q.Markdown, "审批的命令逐字显示")
			assert.Equal(t, []apigen.NotificationQuickOption{{I: 0, Label: "Approve"}, {I: 1, Label: "Deny"}}, q.Options)
		case body == "Overwrite?":
			require.NotNil(t, q)
			assert.Equal(t, "Overwrite?\na.md exists", q.Question)
			require.Len(t, q.Options, 2)
			assert.Equal(t, apigen.Yes, *q.Options[0].Role)
			assert.Equal(t, apigen.No, *q.Options[1].Role)
		default: // 文字输入、已解决
			assert.Nil(t, q, body)
		}
	}
}

// asks 是对话以外按原文作答用得到的几种提问，正文里的 `只在原文里` 不该出现在推送里。
var asks = map[string]json.RawMessage{
	"ask": frame(map[string]any{"id": "ask", "method": "ask", "questions": []any{map[string]any{"id": "q", "question": "用哪种？",
		"options": []any{map[string]any{"label": "甲", "description": "只在原文里"}, map[string]any{"label": "乙"}, map[string]any{"label": "丙"}, map[string]any{"label": "丁"}}}}}),
	"many": frame(map[string]any{"id": "many", "method": "askDialog", "questions": []any{
		map[string]any{"id": "a", "question": "第一题", "options": []any{map[string]any{"label": "只在原文里"}}},
		map[string]any{"id": "b", "question": "第二题", "multi": true, "options": []any{}}}}),
	"secret": frame(map[string]any{"id": "secret", "method": "input", "title": "填部署密钥", "secret": true, "placeholder": "只在原文里"}),
}

// 自己写的回答原样交上去：写「1」不当成选第一项，选项多于三个的提问也能答。审批、多题与要密码的不收。
func TestAnswerWritten(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	n := f.inputNotification(id, "ask", asks["ask"])
	code := func(id, text string) string {
		t.Helper()
		_, err := f.s.AnswerWritten(f.ctx, id, text)
		var ne *Error
		require.ErrorAs(t, err, &ne)
		return ne.Code
	}
	assert.Equal(t, "invalid_text", code(n.ID, " \n "))
	assert.Equal(t, "invalid_text", code(n.ID, strings.Repeat("长", maxWritten+1)))
	assert.Empty(t, f.th.UICalls())

	tid, err := f.s.AnswerWritten(f.ctx, n.ID, "1")
	require.NoError(t, err)
	assert.Equal(t, id, tid)
	require.Len(t, f.th.UICalls(), 1)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","answers":[{"id":"q","selectedOptions":[],"customInput":"1"}]}`, string(f.th.UICalls()[0].Frame))

	for req, fr := range map[string]json.RawMessage{
		"many": asks["many"], "secret": asks["secret"], "sel": uiFrame("sel"),
		"confirm": frame(map[string]any{"id": "confirm", "method": "confirm", "title": "Overwrite?"}),
	} {
		assert.Equal(t, "not_answerable", code(f.inputNotification(id, req, fr).ID, "是"), req)
	}
	f.s.InputResolved(id, "ask")
	f.flush()
	assert.Equal(t, "input_resolved", code(n.ID, "晚了"))
	assert.Len(t, f.th.UICalls(), 1)
	_, err = f.s.AnswerWritten(f.ctx, "ntf_missing", "x")
	assert.ErrorIs(t, err, ErrNotFound)
}

func assertResolution(t *testing.T, n apigen.Notification, want apigen.WsServerNotificationsResolvedReason) {
	t.Helper()
	require.NotNil(t, n.ResolvedAt)
	raw, err := json.Marshal(n)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	if want == "" {
		assert.NotContains(t, fields, "resolvedReason")
	} else {
		assert.Equal(t, string(want), fields["resolvedReason"])
	}
}

func TestInputResolutionOnReconnect(t *testing.T) {
	f := newFixture(t)
	id := f.thread("提问")
	other := f.thread("另一条")
	answered := f.inputNotification(id, "ask", uiFrame("ask"))
	f.inputNotification(id, "gone", uiFrame("gone"))
	now := f.clock.Now().UnixMilli()
	for _, row := range []struct{ thread, key, tag string }{
		{id, "answer:first", "ask"}, {other, "answer:other", "gone"}, {id, "not-an-answer", "gone"},
	} {
		require.NoError(t, f.st.Q.InsertThreadSend(f.ctx, db.InsertThreadSendParams{
			ThreadID: row.thread, Key: row.key, Tag: row.tag, State: "done", Attachments: "[]", CreatedAt: now,
		}))
	}
	f.s.InputResolvedWithReason(id, "ask", apigen.ResolutionAnswered)
	f.s.InputResolved(id, "ask")
	f.s.InputResolved(id, "gone")
	f.flush()
	require.Equal(t, []apigen.WsServerNotificationsResolvedReason{apigen.ResolutionAnswered, ""}, f.out.reasons)
	list, err := f.newService().List(f.ctx, 50, 0, false)
	require.NoError(t, err)
	require.Len(t, list.Notifications, 2)
	for _, note := range list.Notifications {
		if note.ID == answered.ID {
			assertResolution(t, note, apigen.ResolutionAnswered)
		} else {
			assertResolution(t, note, "")
		}
	}
	assert.Len(t, f.out.Resolved(), 2)
}

// 提问原文只给应用内的清单：审批不带（内容在 quickAnswer 里）、太长的不带，答完就没有；主人写的字哪里都不留。
func TestQuestionFrame(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	for req, fr := range asks {
		f.inputNotification(id, req, fr)
	}
	f.inputNotification(id, "sel", uiFrame("sel"))
	form := map[string]any{"id": "form", "method": "form", "html": "<input name=a>"}
	f.inputNotification(id, "form", frame(form))
	f.inputNotification(id, "huge", frame(map[string]any{"id": "huge", "method": "input", "title": strings.Repeat("x", maxQuestionFrame)}))
	f.s.InputRequested(threads.InputEvent{ThreadID: id, RequestID: "form2", Frame: frame(form), Ask: true})
	f.flush()
	carried := func() map[string]string {
		list, err := f.s.List(f.ctx, 50, 0, false)
		require.NoError(t, err)
		out := map[string]string{}
		for i, n := range list.Notifications {
			if n.Request != nil {
				b, err := json.Marshal(n.Request)
				require.NoError(t, err)
				out[*f.notifications()[i].RequestID] = string(b)
			}
		}
		return out
	}
	got := carried()
	assert.ElementsMatch(t, []string{"ask", "many", "secret", "form2"}, slices.Collect(maps.Keys(got)))
	for req, fr := range asks {
		assert.JSONEq(t, string(fr), got[req])
	}

	for _, n := range f.notifications() {
		if *n.RequestID == "ask" {
			_, err := f.s.AnswerWritten(f.ctx, n.ID, "主人写的密钥")
			require.NoError(t, err)
		}
	}
	f.s.InputResolved(id, "ask")
	f.flush()
	assert.NotContains(t, carried(), "ask")
	for _, n := range f.notifications() {
		row, err := json.Marshal(n)
		require.NoError(t, err)
		assert.NotContains(t, string(row), "主人写的密钥")
	}
}

// 推到手机和浏览器的内容不带提问原文：键就这几个，长度上限照旧。
func TestPushOmitsQuestionFrame(t *testing.T) {
	for name, fr := range asks {
		b, err := pushPayload(Message{NotificationID: "ntf_1", ThreadID: "t_1", Kind: KindInput, Title: "线程", Body: "摘要", Request: fr})
		require.NoError(t, err)
		var p map[string]any
		require.NoError(t, json.Unmarshal(b, &p))
		assert.Subset(t, []string{"v", "id", "kind", "title", "body", "url", "tag", "ts", "avatar", "actions"}, slices.Collect(maps.Keys(p)), name)
		assert.NotContains(t, string(b), "只在原文里", name)
		assert.Equal(t, "摘要", p["body"], name)
		assert.NotContains(t, p, "actions", name)
	}
}

type pushRecorder struct {
	srv  *httptest.Server
	reqs chan pushReq

	mu sync.Mutex
	// onRequest 非空时在应答前调用一次（模拟发送途中请求被作答）。
	onRequest func()
}

type pushReq struct {
	h    http.Header
	body []byte
}

func newPushRecorder(t *testing.T) *pushRecorder {
	r := &pushRecorder{reqs: make(chan pushReq, 8)}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		fn := r.onRequest
		r.onRequest = nil
		r.mu.Unlock()
		if fn != nil {
			fn()
		}
		r.reqs <- pushReq{req.Header.Clone(), b}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *pushRecorder) next(t *testing.T, c *webpushtest.Client) (http.Header, map[string]any) {
	t.Helper()
	select {
	case g := <-r.reqs:
		plain, err := c.Decrypt(g.body)
		require.NoError(t, err)
		var p map[string]any
		require.NoError(t, json.Unmarshal(plain, &p))
		return g.h, p
	default:
		t.Fatal("no push request")
		return nil, nil
	}
}

func (f *fixture) webpushClient(endpoint string) *webpushtest.Client {
	f.t.Helper()
	c, err := webpushtest.NewClient(endpoint)
	require.NoError(f.t, err)
	_, err = f.s.CreatePushSubscription(f.ctx, apigen.PushSubscriptionInput{Endpoint: new(c.Sub.Endpoint), Keys: &apigen.PushSubscriptionKeys{P256Dh: c.Sub.P256dh, Auth: c.Sub.Auth}}, Owner{}, "UA")
	require.NoError(f.t, err)
	return c
}

// 请求在别处作答后，已收到带按钮推送的订阅收到撤回消息；没带按钮的推送不撤回。
func TestWithdrawOnResolve(t *testing.T) {
	f := newFixture(t)
	rec := newPushRecorder(t)
	c := f.webpushClient(rec.srv.URL + "/push/1")
	id := f.thread("t")
	tag := "oryn-" + id[len(id)-12:]

	n := f.inputNotification(id, "r1", uiFrame("r1"))
	require.Equal(t, 1, f.deliverDue())
	_, p := rec.next(t, c)
	require.Contains(t, p, "actions")

	f.s.InputResolved(id, "r1")
	f.flush()
	h, p := rec.next(t, c)
	assert.Equal(t, map[string]any{"v": 1.0, "kind": "withdraw", "id": n.ID, "tag": tag}, p)
	assert.Empty(t, h.Get("Topic"), "撤回不设 Topic，不顶掉同线程尚未送达的通知")
	assert.Equal(t, "normal", h.Get("Urgency"))

	// 文字输入（没有按钮）：作答后不撤回
	f.inputNotification(id, "r2", frame(map[string]any{"method": "input", "title": "名字？"}))
	require.Equal(t, 1, f.deliverDue())
	_, p = rec.next(t, c)
	require.NotContains(t, p, "actions")
	f.s.InputResolved(id, "r2")
	f.flush()
	assert.Empty(t, rec.reqs)

	// 推送尚未送出就已作答：送出时不带按钮，也不撤回
	f.inputNotification(id, "r3", uiFrame("r3"))
	f.s.InputResolved(id, "r3")
	f.flush()
	assert.Empty(t, rec.reqs)
	require.Equal(t, 1, f.deliverDue())
	_, p = rec.next(t, c)
	assert.NotContains(t, p, "actions")
	assert.Empty(t, rec.reqs)
}

// 发送途中请求被作答（resolve 时投递还没记成 sent）：送出后复查并补发撤回。
func TestWithdrawAfterRacingSend(t *testing.T) {
	f := newFixture(t)
	rec := newPushRecorder(t)
	c := f.webpushClient(rec.srv.URL + "/push/1")
	id := f.thread("t")
	n := f.inputNotification(id, "r1", uiFrame("r1"))
	rec.mu.Lock()
	rec.onRequest = func() {
		_, err := f.st.Q.ResolveNotificationRequest(f.ctx, db.ResolveNotificationRequestParams{Now: f.s.now(), ThreadID: id, RequestID: "r1"})
		if err != nil {
			panic(errors.Join(errors.New("resolve"), err))
		}
	}
	rec.mu.Unlock()
	require.Equal(t, 1, f.deliverDue())
	_, p := rec.next(t, c)
	require.Contains(t, p, "actions")
	_, p = rec.next(t, c)
	assert.Equal(t, "withdraw", p["kind"])
	assert.Equal(t, n.ID, p["id"])
}

// 守门人卡的标题在推送、Telegram、ntfy 等处按渠道语言写，别的提问原样。
func TestGateTitleLocale(t *testing.T) {
	frame := json.RawMessage(`{"type":"extension_ui_request","id":"1","method":"select","title":"The bot wants to act outside Oryn: Email the report\nNew address.","options":["Approve once","Deny"],"oryn":{"action":"gate_review"}}`)
	m := Message{Kind: KindInput, ThreadID: "T-1", Locale: "zh-CN", Request: frame, Body: "The bot wants to act outside Oryn: Email the report New address."}
	if _, body, ok := pushActions(m); !ok || body != "想在 Oryn 外操作：Email the report\nNew address." {
		t.Fatalf("推送正文 = %q, %v", body, ok)
	}
	if body := displayBody(m); body != "想在 Oryn 外操作：Email the report New address." {
		t.Fatalf("渠道正文 = %q", body)
	}
	if text, _ := telegramText(m); !strings.Contains(text, "想在 Oryn 外操作：Email the report") || strings.Contains(text, "The bot wants") {
		t.Fatalf("Telegram = %q", text)
	}
	m.Locale = "en"
	if body := displayBody(m); body != "Wants to act outside Oryn: Email the report New address." {
		t.Fatalf("英文正文 = %q", body)
	}
	m.Body = "选哪个？"
	if body := displayBody(m); body != "选哪个？" {
		t.Fatalf("普通提问 = %q", body)
	}
}

// 两条同名线程的删除确认卡：标题一样、编号只在卡面详情里，推送上分不清，要打开对话；同一条线程的两张卡批哪张都一样。
func TestUnclearSameNameDifferentTarget(t *testing.T) {
	f := newFixture(t)
	id := f.thread("t")
	card := func(rid, path string) db.Notification {
		return f.inputNotification(id, rid, frame(map[string]any{"method": "confirm", "title": "删除线程 · 旧清单", "message": "",
			"oryn": map[string]any{"card": map[string]any{"kind": "api_call", "facts": []map[string]string{{"key": "request", "value": path}}}}}))
	}
	unclear := func(n db.Notification) bool {
		c, ok := quickChoice(json.RawMessage(*n.Request))
		require.True(t, ok)
		assert.NotContains(t, c.Text, "DELETE")
		got, err := f.s.unclear(f.ctx, n, c, requestWindow, wholeText)
		require.NoError(t, err)
		return got
	}
	a := card("r1", "DELETE /threads/T-1")
	assert.False(t, unclear(a), "只有一件")
	card("r2", "DELETE /threads/T-1")
	assert.False(t, unclear(a), "同一件事")
	card("r3", "DELETE /threads/T-2")
	assert.True(t, unclear(a), "同名的另一条")
}

// 没显示全的审批都写明「内容不完整」；「打开对话看全文」只在对话里真有全文时写：卡面本身就不全的，打开了也看不到。
func TestApprovalIncomplete(t *testing.T) {
	for name, tc := range map[string]struct {
		card map[string]any
		want string
	}{
		"正文放不下，卡面是全的": {map[string]any{"kind": "write_skill", "params": "全文", "summaryTruncated": true}, "内容不完整，请打开对话看全文。"},
		"卡面的内容被截断":    {map[string]any{"kind": "write_skill", "params": "x", "paramsTruncated": true}, "内容不完整。"},
		"改动太大没附上":     {map[string]any{"kind": "config_put", "diff": map[string]any{"path": "config.yml", "omitted": true}}, "内容不完整。"},
	} {
		t.Run(name, func(t *testing.T) {
			req := frame(map[string]any{"method": "confirm", "title": "改配置？", "message": "说明", "oryn": map[string]any{"card": tc.card}})
			acts, body, ok := pushActions(Message{Kind: KindInput, ThreadID: "T-1", Locale: "zh-CN", Request: req})
			require.True(t, ok)
			assert.Len(t, acts, 2, "照样能批")
			q := QuickAnswer(db.Notification{Kind: KindInput, ThreadID: new("T-1"), Request: new(string(req))})
			require.NotNil(t, q)
			require.Len(t, q.Options, 2)
			assert.Equal(t, tc.want == "内容不完整。", q.FullTextUnavailable != nil && *q.FullTextUnavailable)
			lines := strings.Split(body, "\n")
			assert.Equal(t, tc.want, lines[len(lines)-1])
		})
	}
}

// 参数改写成逐行、守门人标题换成中文后正文变短，不能因此把原来分不清的两件放出来直接批：原始请求很长、前面都一样的，
// 或守门人请求按原文截断后一样的，仍要打开对话。
func TestUnclearSurvivesShorterText(t *testing.T) {
	f := newFixture(t)
	n := 0
	unclear := func(th string, req json.RawMessage, window func(uiprompt.Choice) int, seen func(json.RawMessage, uiprompt.Choice) string) bool {
		n++
		row := f.inputNotification(th, fmt.Sprint("req", n), req)
		c, ok := quickChoice(req)
		require.True(t, ok)
		got, err := f.s.unclear(f.ctx, row, c, window(c), seen)
		require.NoError(t, err)
		return got
	}
	site := func(uiprompt.Choice) int { return requestWindow }
	push := func(_ json.RawMessage, c uiprompt.Choice) string { return approvalText("zh-CN", c, maxPushBody) }
	card := func(at int, end string) json.RawMessage {
		value := strings.Repeat("a", at) + end
		return frame(map[string]any{"method": "confirm", "title": "保存密钥 · T", "message": "名字：" + end,
			"oryn": map[string]any{"card": map[string]any{"kind": "api_call", "facts": []map[string]string{{"key": "request", "value": "PUT /s\n\n" + value}}}}})
	}
	for _, tc := range []struct {
		name   string
		at     int
		window func(uiprompt.Choice) int
		seen   func(json.RawMessage, uiprompt.Choice) string
		want   bool
	}{
		{"站内，差别在 2000 字以后", 2100, site, wholeText, true},
		{"站内，差别靠前", 500, site, wholeText, false},
		{"推送，差别在 300 字以后", 400, pushWindow, push, true},
		{"推送，差别靠前", 20, pushWindow, push, false},
	} {
		th := f.thread(tc.name)
		assert.False(t, unclear(th, card(tc.at, "A"+strings.Repeat("z", 200)), tc.window, tc.seen), tc.name+"：只有一件")
		assert.Equal(t, tc.want, unclear(th, card(tc.at, "B"+strings.Repeat("z", 200)), tc.window, tc.seen), tc.name)
	}

	gate := func(at int, end string) json.RawMessage {
		return frame(map[string]any{"method": "select", "title": uiprompt.GateTitle + strings.Repeat("a", at) + end + strings.Repeat("z", 300),
			"options": []string{"Approve once", "Deny"}, "oryn": map[string]any{"action": "gate_review"}})
	}
	// 按原文截断时留得下的字数；中文标题更短，也不多露
	keep := maxPushBody - utf8Len("\n"+text("zh-CN", "partial")) - 1 - utf8Len(uiprompt.GateTitle)
	for at, want := range map[int]bool{keep: true, keep - 1: false} {
		th := f.thread(fmt.Sprint("gate", at))
		unclear(th, gate(at, "A"), pushWindow, push)
		assert.Equal(t, want, unclear(th, gate(at, "B"), pushWindow, push), at)
	}
}
