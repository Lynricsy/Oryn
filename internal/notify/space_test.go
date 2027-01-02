package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// spaceChat 建一个 Space 及其协调对话；level 为空时用新建 Space 的缺省档位。
func (f *fixture) spaceChat(level string) string {
	f.t.Helper()
	id := f.thread("Alpha")
	require.NoError(f.t, f.st.Q.CreateSpace(f.ctx, db.CreateSpaceParams{ID: "spc_" + id, Name: "Alpha " + id, ThreadID: id, CreatedAt: 1, UpdatedAt: 1}))
	f.exec(`UPDATE threads SET kind = 'space', space_id = ? WHERE id = ?`, "spc_"+id, id)
	if level != "" {
		f.setLevel(id, level)
	}
	return id
}

func (f *fixture) setLevel(chat, level string) {
	f.exec(`UPDATE spaces SET notify_level = ? WHERE thread_id = ?`, level, chat)
}

// turn 模拟一个回合结束；auto 为真表示回合里只有自动消息。
func (f *fixture) turn(id string, auto bool) {
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking, Auto: auto})
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle, Auto: auto})
}

// ask 写入一张提问卡并登记通知（协调者在回合里调用 ask_owner）。
func (f *fixture) ask(chat, id, question string) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.InsertOwnerQuestion(f.ctx, db.InsertOwnerQuestionParams{ID: id, ThreadID: chat, Question: question, Options: "[]",
		CreatedAt: f.clock.Now().UnixMilli(), ExpiresAt: f.clock.Now().Add(time.Hour).UnixMilli()}))
	f.s.QuestionAsked(chat, id, true)
}

func (f *fixture) settle1(chat, id string) {
	f.exec(`UPDATE owner_questions SET state = 'answered', settled_at = 1 WHERE id = ?`, id)
	f.s.QuestionSettled(chat, id)
	f.s.processEvents(f.ctx)
}

// pushed 返回真正推送出去的通知种类（写入时没有标为已读的）。
func (f *fixture) pushed() []string {
	var out []string
	for _, n := range f.out.Notes() {
		if n.ReadAt == nil {
			out = append(out, string(n.Kind))
		}
	}
	return out
}

// 三档设置 × 每种情况。
func TestSpaceNotifyLevels(t *testing.T) {
	owner := func(f *fixture, id string) { f.turn(id, false) }
	auto := func(f *fixture, id string) { f.turn(id, true) }
	ask := func(f *fixture, id string) { f.ask(id, "oqs_1", "发不发？"); f.turn(id, true) }
	fail := func(f *fixture, id string) {
		f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateError, Reason: "boom", Auto: true})
	}
	notice := func(f *fixture, id string) {
		_, err := f.s.SpaceNotice(f.ctx, id, "0.5.0 已发布")
		require.NoError(f.t, err)
	}
	cases := []struct {
		name string
		do   func(*fixture, string)
		// 各档推送的种类；listed 是 off 时仍写进通知列表的种类
		all, important, listed []string
	}{
		{"主人发起的回合", owner, []string{KindDone}, []string{KindDone}, nil},
		{"自动回合", auto, []string{KindDone}, nil, nil},
		{"提问卡", ask, []string{KindInput}, []string{KindInput}, []string{KindInput}},
		{"出错", fail, []string{KindError}, []string{KindError}, []string{KindError}},
		{"主动通知", notice, []string{KindDone}, []string{KindDone}, []string{KindDone}},
	}
	for _, c := range cases {
		for level, want := range map[string][]string{"all": c.all, "": c.important, "important": c.important, "off": nil} {
			t.Run(c.name+"/"+level, func(t *testing.T) {
				f := newFixture(t)
				h := newHook(t)
				f.webhookChannel(h.srv.URL+"/in", "", apigen.NotificationKindDone, apigen.NotificationKindError, apigen.NotificationKindInput)
				id := f.spaceChat(level)
				c.do(f, id)
				f.advance(time.Minute)
				assert.Equal(t, want, f.pushed())
				var listed []string
				for _, n := range f.notifications() {
					listed = append(listed, n.Kind)
					assert.Len(t, f.deliveries(n.ID), len(want), "off 时不排投递")
				}
				if level == "off" {
					want = c.listed
				}
				assert.Equal(t, want, listed)
			})
		}
	}
}

// 改档位立即生效：同一个对话，每次按发出那一刻的档位。
func TestSpaceNotifyLevelTakesEffectAtOnce(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	for _, step := range []struct {
		level string
		want  int
	}{{"important", 0}, {"all", 1}, {"off", 1}, {"all", 2}, {"important", 2}} {
		f.setLevel(id, step.level)
		f.turn(id, true)
		f.advance(time.Minute)
		assert.Len(t, f.pushed(), step.want, step.level)
	}
}

// 普通工作线程不受影响：自动回合照常通知。
func TestWorkThreadAutoTurnStillNotifies(t *testing.T) {
	f := newFixture(t)
	f.turn(f.thread("t"), true)
	f.advance(time.Minute)
	assert.Equal(t, []string{KindDone}, f.pushed())
}

// 主人的回合刚结束，线程回报就开启了下一个回合：去抖中的通知被取消，但不能丢，下一个回合结束时补上；主人已经看过就不再补。
func TestOwnerTurnFollowedByReport(t *testing.T) {
	for _, seen := range []bool{false, true} {
		f := newFixture(t)
		id := f.spaceChat("")
		f.turn(id, false)
		f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking, Auto: true})
		f.advance(time.Minute)
		require.Empty(t, f.pushed())
		if seen {
			f.s.Seen(id)
		}
		f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle, Auto: true})
		f.advance(time.Minute)
		if seen {
			assert.Empty(t, f.pushed())
			continue
		}
		assert.Equal(t, []string{KindDone}, f.pushed())
		// 只补一次
		f.turn(id, true)
		f.advance(time.Minute)
		assert.Len(t, f.pushed(), 1)
	}
}

// 提问卡从挂出到解决：同一回合连挂的几张合成一条，落点是第一张；全部结掉之后才标为已解决并撤回。
func TestQuestionNotificationLifecycle(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking, Auto: true})
	f.ask(id, "oqs_1", "发不发？")
	f.advance(10 * time.Second)
	f.ask(id, "oqs_2", "发到\n哪个频道？")
	f.ask(id, "oqs_3", "回合里就撤回了")
	f.settle1(id, "oqs_3")
	assert.Empty(t, f.pushed(), "回合还没结束")
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle, Auto: true})
	f.advance(2 * time.Second)

	notes := f.out.Notes()
	require.Len(t, notes, 1)
	n := notes[0]
	assert.Equal(t, apigen.NotificationKindInput, n.Kind)
	assert.Equal(t, "Alpha", n.Title)
	assert.Equal(t, "1. 发不发？\n2. 发到 哪个频道？", n.Body)
	assert.Equal(t, "/t/"+id, n.URL, "推送标签与清除都按线程地址算")
	assert.Equal(t, []string{"oqs_1", "oqs_2"}, n.QuestionIds)

	f.settle1(id, "oqs_1")
	assert.Empty(t, f.out.Resolved(), "还有一张没答")
	f.settle1(id, "oqs_2")
	assert.Equal(t, []string{n.ID}, f.out.Resolved())
	f.advance(time.Minute)
	assert.Len(t, f.pushed(), 1)

	// 下一个回合再问，另发一条
	f.ask(id, "oqs_4", "还发吗？")
	f.turn(id, true)
	f.advance(2 * time.Second)
	assert.Len(t, f.pushed(), 2)
}

func TestQuestionResolutionReason(t *testing.T) {
	for _, tc := range []struct {
		state, second string
		want          apigen.WsServerNotificationsResolvedReason
	}{
		{"answered", "", apigen.ResolutionAnswered},
		{"expired", "", apigen.ResolutionExpired},
		{"withdrawn", "", ""},
		{"dismissed", "", ""},
		{"closed", "", ""},
		{"answered", "expired", ""},
		{"withdrawn", "answered", ""},
		{"expired", "expired", apigen.ResolutionExpired},
	} {
		t.Run(tc.state+"-"+tc.second, func(t *testing.T) {
			f := newFixture(t)
			chat := f.spaceChat("")
			f.ask(chat, "oqs_a", "第一张")
			if tc.second != "" {
				f.ask(chat, "oqs_b", "第二张")
			}
			f.turn(chat, true)
			f.advance(2 * time.Second)
			require.Len(t, f.out.Notes(), 1)
			id := f.out.Notes()[0].ID
			// 撤回理由即使提到主人在对话里说清了，也不算作答。
			f.exec(`UPDATE owner_questions SET state=?, settled_at=1, reason='已在对话里回答' WHERE id='oqs_a'`, tc.state)
			f.s.QuestionSettled(chat, "oqs_a")
			f.s.processEvents(f.ctx)
			if tc.second != "" {
				require.Empty(t, f.out.Resolved())
				f.exec(`UPDATE owner_questions SET state=?, settled_at=2 WHERE id='oqs_b'`, tc.second)
				f.s.QuestionSettled(chat, "oqs_b")
			}
			f.s.QuestionSettled(chat, "oqs_a")
			f.s.processEvents(f.ctx)
			require.Equal(t, []string{id}, f.out.Resolved())
			assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{tc.want}, f.out.reasons)

			list, err := f.newService().List(f.ctx, 50, 0, false)
			require.NoError(t, err)
			require.Len(t, list.Notifications, 1)
			assertResolution(t, list.Notifications[0], tc.want)
		})
	}
}

// 已经送到设备上的提问推送，答完后撤回；还没送出（渠道暂时失败、等着重试）的不再发。
func TestQuestionPushWithdrawn(t *testing.T) {
	f := newFixture(t)
	rec := newPushRecorder(t)
	c := f.webpushClient(rec.srv.URL + "/push/1")
	id := f.spaceChat("")
	f.ask(id, "oqs_1", "发不发？")
	f.turn(id, true)
	f.advance(2 * time.Second)
	require.Equal(t, 1, f.deliverDue())
	_, p := rec.next(t, c)
	assert.Equal(t, "发不发？", p["body"])
	f.settle1(id, "oqs_1")
	_, p = rec.next(t, c)
	assert.Equal(t, "withdraw", p["kind"])

	f.ask(id, "oqs_2", "还发吗？")
	f.turn(id, true)
	f.advance(2 * time.Second)
	f.settle1(id, "oqs_2")
	f.deliverDue()
	assert.Empty(t, rec.reqs, "答完之后不再推送")
	assert.Zero(t, f.deliverDue(), "不留在待投递里")
}

// 主人一直看着、没答的旧卡，不吞掉下一个回合的完成通知。
func TestOldQuestionDoesNotSwallowNextTurn(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.s.cfg.Presence.Focus("c", id)
	f.ask(id, "oqs_1", "发不发？")
	f.turn(id, true)
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking})
	f.s.cfg.Presence.Focus("c", "")
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle})
	f.advance(time.Minute)
	assert.ElementsMatch(t, []string{KindInput, KindDone}, f.pushed())
}

// 回合很长：不等它结束，到上限就发；这之后主人发起的回合结束照常通知。
func TestQuestionNotificationDoesNotWaitForever(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking})
	f.ask(id, "oqs_1", strings.Repeat("长", 900))
	f.advance(questionTurnWait - time.Second)
	require.Empty(t, f.pushed())
	f.advance(time.Second)
	assert.Equal(t, []string{KindInput}, f.pushed())
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle})
	f.advance(time.Minute)
	assert.Equal(t, []string{KindInput, KindDone}, f.pushed())
}

// 发出之前就答了：不通知。主人正看着时暂缓，没答就离开再通知。
func TestQuestionNotificationWhileWatching(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.ask(id, "oqs_1", "发不发？")
	f.settle1(id, "oqs_1")
	f.turn(id, false)
	f.advance(time.Minute)
	assert.Equal(t, []string{KindDone}, f.pushed(), "只有回合完成")

	f.s.cfg.Presence.Focus("c", id)
	f.ask(id, "oqs_2", "发到哪？")
	f.turn(id, true)
	f.advance(10 * time.Second)
	require.Len(t, f.pushed(), 1)
	f.s.cfg.Presence.Focus("c", "")
	f.advance(10 * time.Second)
	assert.Equal(t, []string{KindDone, KindInput}, f.pushed())
}

// orynd 重启：还没发出的补发，已经发过的不重复。
func TestQuestionNotificationSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.ask(id, "oqs_1", "已经通知过")
	f.turn(id, true)
	f.advance(10 * time.Second)
	require.Len(t, f.pushed(), 1)
	f.ask(id, "oqs_2", "还没通知")
	f.timers.ts = nil // 重启丢掉内存里的定时器

	f.s = f.newService()
	f.s.QuestionAsked(id, "oqs_1", false)
	f.s.QuestionAsked(id, "oqs_2", false)
	f.advance(10 * time.Second)
	notes := f.out.Notes()
	require.Len(t, notes, 2)
	assert.Equal(t, "还没通知", notes[1].Body)
}

// 提问卡里的 Markdown：通知与推送只显示纯文本。
func TestQuestionNoticePlainText(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	f.ask(id, "oqs_1", "**发不发** `0.5.0`？见 [说明](https://x.dev/n)")
	f.turn(id, true)
	f.advance(10 * time.Second)
	notes := f.out.Notes()
	require.Len(t, notes, 1)
	assert.Equal(t, "发不发 0.5.0？见 说明", notes[0].Body)
}

// 定时投递失败等直接生成的出错通知：off 时也写进列表、不推送。
func TestPostErrorWhenOff(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("off")
	require.NoError(t, f.s.Post(f.ctx, id, "", "定时投递失败"))
	require.Len(t, f.notifications(), 1)
	assert.Empty(t, f.pushed())
}

func TestSpaceNoticeStatus(t *testing.T) {
	f := newFixture(t)
	id := f.spaceChat("")
	send := func() string {
		st, err := f.s.SpaceNotice(f.ctx, id, "0.5.0 已发布")
		require.NoError(t, err)
		return st
	}
	assert.Equal(t, NoticeSent, send())
	f.setLevel(id, "off")
	assert.Equal(t, NoticeOff, send())
	f.setLevel(id, "important")
	f.s.cfg.Presence.Focus("c", id)
	assert.Equal(t, NoticeWatching, send())
	require.Len(t, f.pushed(), 1)
	assert.Equal(t, "0.5.0 已发布", f.out.Notes()[0].Body)
}
