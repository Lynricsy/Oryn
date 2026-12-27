package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/notify/notifytest"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const linkedChat = int64(777)

func newTestBot(t *testing.T) *notifytest.Bot {
	b := notifytest.NewBot("123456:ABC-secret-token", "oryn_test_bot")
	t.Cleanup(b.Close)
	return b
}

func (f *fixture) telegramChannel(b *notifytest.Bot) apigen.NotificationChannel {
	f.t.Helper()
	ch, err := f.s.CreateChannel(f.ctx, apigen.NotificationChannelInput{Kind: apigen.NotificationChannelKindTelegram, Name: "tg",
		Telegram: &apigen.TelegramChannelConfig{BotToken: b.Token, APIBase: new(b.URL())}})
	require.NoError(f.t, err)
	return ch
}

// push 塞一条更新并同步处理一次 getUpdates。
func (f *fixture) push(b *notifytest.Bot, chID string, u map[string]any) {
	f.t.Helper()
	b.Push(u)
	require.NoError(f.t, f.s.pollOnce(f.ctx, chID))
}

func next(t *testing.T, b *notifytest.Bot, method string) notifytest.Call {
	t.Helper()
	c, ok := b.Next(5 * time.Second)
	require.True(t, ok, "等待 %s 调用超时", method)
	require.Equal(t, method, c.Method, "%+v", c.Body)
	return c
}

// linked 创建并绑定一个 Telegram 渠道。
func (f *fixture) linked(b *notifytest.Bot) apigen.NotificationChannel {
	f.t.Helper()
	ch := f.telegramChannel(b)
	link, err := f.s.LinkTelegram(f.ctx, ch.ID)
	require.NoError(f.t, err)
	f.push(b, ch.ID, notifytest.PrivateMessage(linkedChat, "/start "+link.Code))
	next(f.t, b, "sendMessage")
	return ch
}

func TestTelegramCreateAndLink(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)

	_, err := f.s.CreateChannel(f.ctx, apigen.NotificationChannelInput{Kind: apigen.NotificationChannelKindTelegram, Name: "tg",
		Telegram: &apigen.TelegramChannelConfig{BotToken: "wrong", APIBase: new(b.URL())}})
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "invalid_channel", e.Code)
	assert.Contains(t, e.Message, "Unauthorized", "带 Telegram 的 description")

	ch := f.telegramChannel(b)
	assert.Equal(t, "@oryn_test_bot", ch.Summary)
	require.NotNil(t, ch.Telegram)
	assert.False(t, ch.Telegram.Linked)
	_, err = f.s.CreateChannel(f.ctx, apigen.NotificationChannelInput{Kind: apigen.NotificationChannelKindTelegram, Name: "tg2",
		Telegram: &apigen.TelegramChannelConfig{BotToken: b.Token, APIBase: new(b.URL())}})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "channel_exists", e.Code)
	assert.Equal(t, http.StatusConflict, e.Status)

	// 未绑定：测试 → 409；真实投递 → 不可重试的失败
	_, err = f.s.TestChannel(f.ctx, ch.ID)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "channel_not_linked", e.Code)
	d := f.onlyDelivery(f.thread("t"))
	f.deliverDue()
	d = f.delivery(d.ID)
	assert.Equal(t, statusFailed, d.Status)
	assert.Contains(t, *d.LastError, "not linked")

	link, err := f.s.LinkTelegram(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.Regexp(t, `^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`, link.Code)
	assert.Equal(t, "oryn_test_bot", link.BotUsername)
	assert.Equal(t, f.clock.Now().Add(10*time.Minute).UnixMilli(), link.ExpiresAt)

	// 错码：不绑定，回 notLinked
	f.push(b, ch.ID, notifytest.PrivateMessage(linkedChat, "/start ZZZZ-ZZZZ"))
	c := next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "notLinked"), c.Str("text"))
	// 群聊里的正确码：不绑定
	grp := notifytest.PrivateMessage(-100, "/start "+link.Code)
	grp["message"].(map[string]any)["chat"].(map[string]any)["type"] = "group"
	f.push(b, ch.ID, grp)
	// 过期码：不绑定
	f.clock.Advance(11 * time.Minute)
	f.push(b, ch.ID, notifytest.PrivateMessage(linkedChat, "/start "+link.Code))
	next(t, b, "sendMessage")
	got, err := f.s.GetChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.False(t, got.Telegram.Linked)

	// 新码，小写、去掉连字符也认
	link, err = f.s.LinkTelegram(f.ctx, ch.ID)
	require.NoError(t, err)
	f.push(b, ch.ID, notifytest.PrivateMessage(linkedChat, "/start "+strings.ToLower(strings.ReplaceAll(link.Code, "-", ""))))
	c = next(t, b, "sendMessage")
	assert.EqualValues(t, linkedChat, c.Int("chat_id"))
	assert.Equal(t, text("zh-CN", "linked"), c.Str("text"))
	got, err = f.s.GetChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.True(t, got.Telegram.Linked)
	assert.Equal(t, "Tester", *got.Telegram.ChatTitle)
	assert.Empty(t, b.Drain(), "群聊的 /start 被静默丢弃")

	// 绑定后：别的私聊发来的 /start 与消息静默丢弃
	f.push(b, ch.ID, notifytest.PrivateMessage(999, "/start "+link.Code))
	f.push(b, ch.ID, notifytest.PrivateMessage(999, "hello"))
	assert.Empty(t, b.Drain())
	// 已绑定的聊天：非回复消息 → replyHint
	f.push(b, ch.ID, notifytest.PrivateMessage(linkedChat, "hello"))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "replyHint"), c.Str("text"))

	res, err := f.s.TestChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.True(t, res.Ok)
	c = next(t, b, "sendMessage")
	assert.Contains(t, c.Str("text"), text("zh-CN", "testTitle"))
}

// inputDelivery 生成一条 select 待答通知并投递到 Telegram，返回投递 id 与消息 id。
func (f *fixture) inputDelivery(b *notifytest.Bot, threadID, req string) (string, int64) {
	f.t.Helper()
	return f.deliverTelegramInput(f.inputNotification(threadID, req, uiFrame(req)))
}

func (f *fixture) deliverTelegramInput(n db.Notification) (string, int64) {
	f.t.Helper()
	ds := f.deliveries(n.ID)
	require.Len(f.t, ds, 1)
	require.Equal(f.t, 1, f.deliverDue())
	d := f.delivery(ds[0].ID)
	require.Equal(f.t, statusSent, d.Status, "%v", d.LastError)
	require.NotNil(f.t, d.ExternalRef)
	_, msg, ok := parseRef(*d.ExternalRef)
	require.True(f.t, ok)
	return d.ID, msg
}

func TestTelegramDesktopAsk(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
		req  json.RawMessage
	}{
		{"桌面登录", "needDesktop", frame(map[string]any{"method": "select", "title": "需要你操作桌面（登录）：登录 GitHub", "options": []string{"完成", "跳过"}})},
		{"显式标记", "needDesktop", frame(map[string]any{"method": "select", "source": "desktop_ask", "title": "请操作", "options": []string{"完成", "跳过"}})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			b := newTestBot(t)
			ch := f.linked(b)
			id := f.thread("登录")
			del, msg := f.deliverTelegramInput(f.inputNotification(id, "r1", tc.req))
			checkLink := func() {
				t.Helper()
				c := next(t, b, "sendMessage")
				assert.Empty(t, c.Buttons())
				assert.Contains(t, c.Str("text"), text("zh-CN", tc.key))
				assert.Contains(t, c.Str("text"), "https://oryn.test/t/"+id)
				assert.NotContains(t, c.Str("text"), text("zh-CN", "answerHint"))
				assert.NotContains(t, c.Str("text"), "1. 完成")
			}
			checkLink()

			for _, reply := range []string{"完成", "2"} {
				f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, reply))
				assert.Empty(t, f.th.UICalls(), "文字回复 %q 不得作答", reply)
				assert.Empty(t, f.th.Commands())
				checkLink()
			}

			// 手工构造旧消息的「完成」回调，不依赖本次投递是否真的生成了按钮。
			f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, "o:"+del+":0"))
			assert.Empty(t, f.th.UICalls(), "旧按钮不得作答")
			assert.Empty(t, f.th.Commands())
			assert.Contains(t, next(t, b, "answerCallbackQuery").Str("text"), text("zh-CN", tc.key))
			checkLink()
			assert.EqualValues(t, msg, next(t, b, "editMessageReplyMarkup").Int("message_id"))
		})
	}
}

func TestTelegramOrdinaryDoneSkip(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("进度")
	req := frame(map[string]any{"method": "select", "title": "任务进度？", "options": []string{"完成", "跳过"}})
	_, msg := f.deliverTelegramInput(f.inputNotification(id, "r1", req))
	require.Len(t, next(t, b, "sendMessage").Buttons(), 2)
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "完成"))
	ui := f.th.UICalls()
	require.Len(t, ui, 1)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"完成"}`, string(ui[0].Frame))
}

func TestTelegramInputButtonsAndCallback(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("修复登录")

	del, msg := f.inputDelivery(b, id, "r1")
	c := next(t, b, "sendMessage")
	txt := c.Str("text")
	assert.True(t, strings.HasPrefix(txt, "❓ 修复登录\n选 A 还是 B？"), txt)
	assert.Contains(t, txt, "1. A\n2. B")
	assert.Contains(t, txt, text("zh-CN", "answerHint"))
	assert.Contains(t, txt, "https://oryn.test/t/"+id)
	btns := c.Buttons()
	require.Len(t, btns, 2)
	assert.Equal(t, "B", btns[1]["text"])
	assert.Equal(t, fmt.Sprintf("o:%s:1", del), btns[1]["callback_data"])
	assert.Equal(t, fmt.Sprintf("%d:%d", linkedChat, msg), *f.delivery(del).ExternalRef)

	// 点第 2 个按钮 → UIResponse 收到 value=B；回答回调、去掉按钮
	f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, fmt.Sprintf("o:%s:1", del)))
	ui := f.th.UICalls()
	require.Len(t, ui, 1)
	assert.Equal(t, id, ui[0].ThreadID)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"B"}`, string(ui[0].Frame))
	c = next(t, b, "answerCallbackQuery")
	assert.Equal(t, text("zh-CN", "answered"), c.Str("text"))
	c = next(t, b, "editMessageReplyMarkup")
	assert.EqualValues(t, msg, c.Int("message_id"))
	assert.Empty(t, c.Buttons())

	// 已在别处作答（先到先得）
	f.th.mu.Lock()
	f.th.uiErr = threads.ErrUIResolved
	f.th.mu.Unlock()
	f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, fmt.Sprintf("o:%s:0", del)))
	c = next(t, b, "answerCallbackQuery")
	assert.Equal(t, text("zh-CN", "answeredElsewhere"), c.Str("text"))
	next(t, b, "editMessageReplyMarkup")

	// 非绑定聊天的回调被忽略
	f.push(b, ch.ID, notifytest.Callback(999, msg, fmt.Sprintf("o:%s:0", del)))
	assert.Empty(t, b.Drain())
}

func TestTelegramTextAnswerAndSteer(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("t")

	_, msg := f.inputDelivery(b, id, "r2")
	next(t, b, "sendMessage")
	// 选项文字不匹配 → 提示用选项作答（select 不接受自由文本）
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "C"))
	c := next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "answerHint"), c.Str("text"))
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "2"))
	ui := f.th.UICalls()
	require.Len(t, ui, 1)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r2","value":"B"}`, string(ui[0].Frame))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "answered"), c.Str("text"))

	// 回复 done 通知：线程已空闲 → prompt（开启新回合；带 streamingBehavior 的消息在回合结束后不会开启回合）
	f.done(id)
	require.Equal(t, 1, f.deliverDue())
	c = next(t, b, "sendMessage")
	assert.True(t, strings.HasPrefix(c.Str("text"), "✅ t\n"), c.Str("text"))
	assert.Contains(t, c.Str("text"), text("zh-CN", "replyHint"))
	assert.Nil(t, c.Buttons())
	d := f.deliveries(f.notifications()[0].ID)[0]
	_, doneMsg, _ := parseRef(*d.ExternalRef)
	f.push(b, ch.ID, notifytest.Reply(linkedChat, doneMsg, "再输出一行 TG-STEER-OK"))
	cmds := f.th.Commands()
	require.Len(t, cmds, 1)
	assert.Equal(t, id, cmds[0].ThreadID)
	assert.JSONEq(t, `{"type":"prompt","message":"再输出一行 TG-STEER-OK"}`, string(cmds[0].Frame))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "sent"), c.Str("text"))

	// 线程正在跑回合 → steer（与 Web 输入区「忙时 Enter = steer」一致）
	require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{State: threads.StateWorking, StateChangedAt: 2, ID: id}))
	f.push(b, ch.ID, notifytest.Reply(linkedChat, doneMsg, "顺便看看日志"))
	cmds = f.th.Commands()
	require.Len(t, cmds, 2)
	assert.JSONEq(t, `{"type":"steer","message":"顺便看看日志"}`, string(cmds[1].Frame))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "sent"), c.Str("text"))
	require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{State: threads.StateIdle, StateChangedAt: 3, ID: id}))

	// 应答失败 → failed: <error>
	f.th.mu.Lock()
	f.th.cmdReply = json.RawMessage(`{"type":"response","success":false,"error":"no orb"}`)
	f.th.mu.Unlock()
	f.push(b, ch.ID, notifytest.Reply(linkedChat, doneMsg, "x"))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "failed")+": no orb", c.Str("text"))

	// 另一个聊天回复同一条通知：忽略
	f.push(b, ch.ID, notifytest.Reply(999, doneMsg, "evil"))
	assert.Len(t, f.th.Commands(), 3)
	assert.Empty(t, b.Drain())
}

// 回复待答通知只用于作答（NT1-06）：请求已在别处作答后再回复，提示「已在别处作答」；没有请求帧的待答通知提示去网页作答。
// 两种情况都不得变成发给线程的 prompt / steer。
func TestTelegramReplyToResolvedInputNotForwarded(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("t")
	_, msg := f.inputDelivery(b, id, "r1")
	next(t, b, "sendMessage")

	// Web / 手机先作答：请求解决，按钮被撤回
	f.s.InputResolved(id, "r1")
	f.s.processEvents(f.ctx)
	next(t, b, "editMessageReplyMarkup")
	require.NotNil(t, f.notifications()[0].ResolvedAt)

	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "2"))
	c := next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "answeredElsewhere"), c.Str("text"))

	// 没有请求帧的待答通知
	id2 := f.thread("u")
	_, msg2 := f.inputDelivery(b, id2, "r2")
	next(t, b, "sendMessage")
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE notifications SET request = NULL WHERE thread_id = ?`, id2)
	require.NoError(t, err)
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg2, "2"))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "needWeb"), c.Str("text"))

	assert.Empty(t, f.th.Commands(), "回复待答通知不得变成线程命令")
	assert.Empty(t, f.th.UICalls())
}

func TestTelegramOffsetPersistsAcrossRestart(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id1 := b.Push(notifytest.PrivateMessage(linkedChat, "a"))
	id2 := b.Push(notifytest.PrivateMessage(linkedChat, "b"))
	require.NoError(t, f.s.pollOnce(f.ctx, ch.ID))
	next(t, b, "sendMessage")
	next(t, b, "sendMessage")
	row, err := f.st.Q.GetNotificationChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.Equal(t, id2+1, parseTgState(row.State).Offset)
	assert.Greater(t, id2, id1)

	// 重建服务（控制面重启）后从库里的 offset 继续：旧更新不会重放
	f.s = f.newService()
	id3 := b.Push(notifytest.PrivateMessage(linkedChat, "c"))
	require.NoError(t, f.s.pollOnce(f.ctx, ch.ID))
	offs := b.Offsets()
	assert.Equal(t, id2+1, offs[len(offs)-1])
	next(t, b, "sendMessage")
	assert.Empty(t, b.Drain(), "a / b 没有被再处理一次")
	row, _ = f.st.Q.GetNotificationChannel(f.ctx, ch.ID)
	assert.Equal(t, id3+1, parseTgState(row.State).Offset)

	// getUpdates 失败（409：别处在轮询）→ 返回错误，offset 不变
	b.FailPolls(1)
	require.Error(t, f.s.pollOnce(f.ctx, ch.ID))
}

func TestTelegramRevokeButtonsWhenResolvedElsewhere(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
	id := f.thread("t")
	_, msg := f.inputDelivery(b, id, "r9")
	next(t, b, "sendMessage")

	f.s.InputResolved(id, "r9")
	f.s.processEvents(f.ctx)
	c := next(t, b, "editMessageReplyMarkup")
	assert.EqualValues(t, msg, c.Int("message_id"))
	assert.EqualValues(t, linkedChat, c.Int("chat_id"))
	assert.Empty(t, c.Buttons())
}

func TestTelegramPatchTokenResetsLink(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	got, err := f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{Name: new("renamed")})
	require.NoError(t, err)
	assert.True(t, got.Telegram.Linked, "只改名不影响绑定")

	b2 := newTestBot(t)
	b2.Username = "other_bot"
	got, err = f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{Telegram: &apigen.TelegramChannelConfig{BotToken: b2.Token, APIBase: new(b2.URL())}})
	require.NoError(t, err)
	assert.False(t, got.Telegram.Linked, "换 bot 清掉绑定")
	assert.Equal(t, "@other_bot", got.Summary)

	_, err = f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{Webhook: &apigen.WebhookChannelConfig{URL: "https://x.example"}})
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "invalid_channel", e.Code)
}

// 渠道 PATCH 只写请求里给出的字段（NT1-08）：只换 Telegram 配置的 PATCH 卡在 getMe 期间，另一条 PATCH 停用并改名、
// 已提交；前者返回后不得把读到的旧 enabled / 名字写回。
func TestTelegramPatchKeepsConcurrentUpdate(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.telegramChannel(b)
	require.True(t, ch.Enabled)

	entered, release := make(chan struct{}), make(chan struct{})
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getMe") {
			http.NotFound(w, r)
			return
		}
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 42, "is_bot": true, "username": "oryn_test_bot"}})
	}))
	t.Cleanup(gate.Close)

	// A：只换 apiBase，阻塞在 getMe
	errA := make(chan error, 1)
	go func() {
		_, err := f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{
			Telegram: &apigen.TelegramChannelConfig{BotToken: b.Token, APIBase: new(gate.URL)},
		})
		errA <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("A 未进入 getMe")
	}

	// B：停用并改名
	got, err := f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{Enabled: new(false), Name: new("renamed")})
	require.NoError(t, err)
	require.False(t, got.Enabled)

	close(release)
	require.NoError(t, <-errA)
	row, err := f.st.Q.GetNotificationChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	assert.False(t, row.Enabled, "B 的停用不被 A 的旧快照覆盖")
	assert.Equal(t, "renamed", row.Name)
	raw, err := f.s.openConfig(row)
	require.NoError(t, err)
	assert.Contains(t, string(raw), gate.URL, "A 的配置照常生效")
}

// Run 期间的轮询 goroutine：启用即开始轮询，停用即停止。
func TestTelegramPollerLifecycle(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		f.s.Run(ctx)
		close(done)
	}()
	b.Push(notifytest.PrivateMessage(linkedChat, "ping"))
	c := next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "replyHint"), c.Str("text"))

	_, err := f.s.UpdateChannel(f.ctx, ch.ID, apigen.NotificationChannelPatch{Enabled: new(false)})
	require.NoError(t, err)
	f.s.tgMu.Lock()
	assert.Empty(t, f.s.pollers)
	f.s.tgMu.Unlock()
	cancel()
	<-done
}

// 没有线程的预算通知：文本以 💰 开头、带链接、不提示回复；回复它 → noThread，不发任何线程命令。
func TestTelegramBudgetNotification(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)

	require.NoError(t, f.s.PostSystem(f.ctx, KindBudget, "Daily budget exceeded", "Spent $12.00 of $10.00 today", "/stats/usage"))
	require.Equal(t, 1, f.deliverDue())
	c := next(t, b, "sendMessage")
	txt := c.Str("text")
	assert.True(t, strings.HasPrefix(txt, "💰 Daily budget exceeded\n"), txt)
	assert.Contains(t, txt, "Spent $12.00 of $10.00 today")
	assert.Contains(t, txt, "https://oryn.test/stats/usage")
	assert.NotContains(t, txt, text("zh-CN", "replyHint"))
	assert.Nil(t, c.Buttons())

	d := f.deliveries(f.notifications()[0].ID)[0]
	require.NotNil(t, d.ExternalRef)
	_, msg, ok := parseRef(*d.ExternalRef)
	require.True(t, ok)
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "收到"))
	c = next(t, b, "sendMessage")
	assert.Equal(t, text("zh-CN", "noThread"), c.Str("text"))
	assert.Empty(t, f.th.Commands(), "无线程通知的回复不路由到任何线程")
	assert.Empty(t, f.th.UICalls())

	// 有线程的 done 仍提示回复
	done, _ := telegramText(Message{Kind: KindDone, ThreadID: "T-1", Title: "t", URL: "https://oryn.test/t/T-1", Locale: "zh-CN"})
	assert.Contains(t, done, text("zh-CN", "replyHint"))
}

// 处理完一条、还没向 Telegram 确认就退出：同一条再送来时键不变（线程服务据此只执行一次）；正文相同的另一条是另一个键。
// 键随排着的消息交给页面，不含聊天号与 token；换 token 不变，换机器人就变。
func TestTelegramUpdateKeys(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("t")
	f.done(id)
	require.Equal(t, 1, f.deliverDue())
	next(t, b, "sendMessage")
	d := f.deliveries(f.notifications()[0].ID)[0]
	_, msg, _ := parseRef(*d.ExternalRef)
	first := b.Push(notifytest.Reply(linkedChat, msg, "继续"))
	f.push(b, ch.ID, notifytest.Reply(linkedChat, msg, "继续"))
	_, err := f.s.updateState(f.ctx, ch.ID, func(st *tgState) { st.Offset = first })
	require.NoError(t, err)
	f.s = f.newService()
	require.NoError(t, f.s.pollOnce(f.ctx, ch.ID))

	k := f.th.keys
	require.Len(t, k, 4)
	assert.Equal(t, k[:2], k[2:])
	assert.NotEqual(t, k[0], k[1])
	assert.True(t, strings.HasPrefix(k[0], threads.TelegramKeyPrefix))
	assert.LessOrEqual(t, len(k[0]), 64)
	assert.NotContains(t, k[0], strconv.FormatInt(linkedChat, 10))
	assert.Equal(t, tgKeyPrefix(tgConfig{BotToken: "1:a"}, 5), tgKeyPrefix(tgConfig{BotToken: "1:b"}, 5))
	assert.NotEqual(t, tgKeyPrefix(tgConfig{BotToken: "1:a"}, 5), tgKeyPrefix(tgConfig{BotToken: "2:a"}, 5))
}

// 重启后的结局：Telegram 发来的回到绑定的聊天，别的机器人的不回；命令行发来的每个线程合成一条通知。
func TestSendOutcomes(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	row, err := f.st.Q.GetNotificationChannel(f.ctx, ch.ID)
	require.NoError(t, err)
	raw, err := f.s.openConfig(row)
	require.NoError(t, err)
	var cfg tgConfig
	require.NoError(t, json.Unmarshal(raw, &cfg))
	id := f.thread("t")
	mine, other := tgKeyPrefix(cfg, linkedChat), tgKeyPrefix(tgConfig{BotToken: "9:x"}, linkedChat)
	f.s.SendOutcomes(f.ctx, false, []threads.SendOutcome{
		{ThreadID: id, Key: mine + "1", Delivered: true},
		{ThreadID: id, Key: mine + "2"}, {ThreadID: id, Key: mine + "3"},
		{ThreadID: id, Key: other + "1"},
		{ThreadID: id, Key: "nokey_a"}, {ThreadID: id, Key: "nokey_b"},
		{ThreadID: id, Key: "snd-1", Auto: true}, {ThreadID: id, Subagent: "Scout"},
	})
	assert.Equal(t, text("zh-CN", "sent"), next(t, b, "sendMessage").Str("text"))
	assert.Equal(t, "(2) "+text("zh-CN", "notSent"), next(t, b, "sendMessage").Str("text"))
	assert.Empty(t, b.Drain())
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, KindError, ns[0].Kind)
	for _, part := range []string{"命令行发来的 2 条", "自动发来的 1 条", "子 agent Scout 的 1 条"} {
		assert.Contains(t, ns[0].Body, part)
	}
}

// 审批在 Telegram 上一点就能批：高风险写在最前，没显示全的写明，对话链接始终在。
func TestTelegramApproval(t *testing.T) {
	for _, tc := range []struct {
		name, title   string
		high, partial bool
	}{
		{"普通命令", "Allow tool: bash\nCommand: git status", false, false},
		{"高风险", "Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash", true, false},
		{"只有文件名的编辑", "Allow tool: edit\nFile: a.ts", false, true},
		{"超过一条消息的命令", "Allow tool: bash\nCommand: " + strings.Repeat("长", 5000), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			b := newTestBot(t)
			ch := f.linked(b)
			id := f.thread("审批")
			req := frame(map[string]any{"method": "select", "title": tc.title, "options": []string{"Approve", "Approve bash for this session", "Deny"}})
			del, msg := f.deliverTelegramInput(f.inputNotification(id, "r1", req))
			c := next(t, b, "sendMessage")
			txt := c.Str("text")
			assert.LessOrEqual(t, utf8Len(txt), maxTelegramText)
			assert.Equal(t, tc.high, strings.Contains(txt, text("zh-CN", "highRisk")))
			assert.Equal(t, tc.partial, strings.Contains(txt, text("zh-CN", "partial")))
			assert.Contains(t, txt, "https://oryn.test/t/"+id)
			assert.Len(t, c.Buttons(), 2, "只有批这一次与拒绝")
			f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, "o:"+del+":0"))
			ui := f.th.UICalls()
			require.Len(t, ui, 1)
			assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Approve"}`, string(ui[0].Frame))
		})
	}
}

func TestTelegramApprovalUnclear(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	ch := f.linked(b)
	id := f.thread("审批")
	req := func(rid string) json.RawMessage {
		return frame(map[string]any{"id": rid, "method": "select", "title": "Allow tool: edit\nFile: a.ts", "options": []string{"Approve", "Deny"}})
	}
	del, msg := f.deliverTelegramInput(f.inputNotification(id, "r1", req("r1")))
	next(t, b, "sendMessage")
	f.deliverTelegramInput(f.inputNotification(id, "r2", req("r2")))
	next(t, b, "sendMessage")
	f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, "o:"+del+":0"))
	assert.Empty(t, f.th.UICalls())
	assert.Contains(t, next(t, b, "answerCallbackQuery").Str("text"), text("zh-CN", "needPick"))
	assert.Contains(t, next(t, b, "sendMessage").Str("text"), "https://oryn.test/t/"+id)
}

// 两条长命令：Telegram 上差别看得见就照常能批，截掉了才要打开对话。
func TestTelegramLongApprovals(t *testing.T) {
	for _, tc := range []struct {
		same    int
		unclear bool
	}{{2900, false}, {5000, true}} {
		f := newFixture(t)
		b := newTestBot(t)
		ch := f.linked(b)
		id := f.thread("审批")
		req := func(tail string) json.RawMessage {
			return frame(map[string]any{"method": "select", "title": "Allow tool: bash\nCommand: " + strings.Repeat("x", tc.same) + tail, "options": []string{"Approve", "Deny"}})
		}
		del, msg := f.deliverTelegramInput(f.inputNotification(id, "r1", req("A")))
		next(t, b, "sendMessage")
		f.deliverTelegramInput(f.inputNotification(id, "r2", req("B")))
		next(t, b, "sendMessage")
		f.push(b, ch.ID, notifytest.Callback(linkedChat, msg, "o:"+del+":0"))
		assert.Equal(t, tc.unclear, len(f.th.UICalls()) == 0, tc.same)
	}
}
