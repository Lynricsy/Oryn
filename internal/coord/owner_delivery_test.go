package coord

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// 主人作答是最后一次操作。不能等下一条聊天消息、常驻检查或人工点重试才让主线收到回答。
func TestOwnerDeliveryWakesMain(t *testing.T) {
	for _, scenario := range []string{"frozen", "relinked", "restart", "startFailed"} {
		t.Run(scenario, func(t *testing.T) {
			e, _, _ := inboxEnv(t)
			main := warmMain(t, e)
			id := e.ask(main, yesNo)
			th, c := e.th, e.c
			switch scenario {
			case "frozen":
				// 冻结关闭进程和流，却不发 agent.exited，线程仍记着 ready。
				require.NoError(t, e.orbs.Pause(e.ctx, e.coordOrb, orbs.PauseFreeze))
			case "relinked":
				// 宿主重新接上，旧流已断，新的 orbd 还没收到这条主线的 agent.start。
				require.NoError(t, e.orbs.Relink(e.coordOrb))
			case "restart":
				// 重启前还有排队的消息。新控制面已经有 link，但恢复扫描还没轮到这条主线。
				require.NoError(t, e.orbs.Pause(e.ctx, e.coordOrb, orbs.PauseFreeze))
				e.orbs.HoldWake(e.coordOrb)
				_, err := th.Deliver(e.ctx, main.ID, threads.AutoMessage{Text: "上一条排队消息"}, nil)
				require.NoError(t, err)
				th.Close()
				e.orbs.Rebind()
				require.NoError(t, e.orbs.Relink(e.coordOrb))
				e.orbs.SetState(e.coordOrb, orbs.StateReady)
				th = threads.New(threads.Config{DataDir: t.TempDir()}, e.st, e.orbs)
				t.Cleanup(th.Close)
				c = New(Config{Now: e.clk.Now}, e.st, th, nil, hostStub{}, e.sched)
				th.SetCoordinator(c)
				th.AddObserver(c)
				ctx, cancel := context.WithCancel(e.ctx)
				done := make(chan struct{})
				go func() { c.Run(ctx); close(done) }()
				t.Cleanup(func() { cancel(); <-done })
			case "startFailed":
				th.RefreshAgent(e.ctx, main.ID)
				require.Eventually(t, func() bool { return th.AgentCold(e.ctx, main.ID) }, 5*time.Second, 5*time.Millisecond)
				e.orbs.SetFeature("coordinator", false)
				require.NoError(t, th.KeepWarm(e.ctx, main.ID))
				require.Eventually(t, func() bool { return e.row(main.ID).State == threads.StateError }, 5*time.Second, 5*time.Millisecond)
				e.orbs.SetFeature("coordinator", true)
			}
			require.Eventually(t, func() bool {
				_, known := th.AgentVariant(e.ctx, main.ID)
				return !known && !th.AgentCold(e.ctx, main.ID)
			}, 5*time.Second, 5*time.Millisecond, "必须进入变体未知且不冷的窗口")
			require.NoError(t, c.AnswerQuestion(e.ctx, main.ID, id, []int{1}, "周一再说"))
			want := *e.question(id).Message
			require.EventuallyWithT(t, func(check *assert.CollectT) {
				v, known := th.AgentVariant(e.ctx, main.ID)
				assert.True(check, known)
				assert.Empty(check, v)
				rows, err := e.st.Q.ListEntriesAfter(e.ctx, db.ListEntriesAfterParams{ThreadID: main.ID, Limit: 100})
				require.NoError(check, err)
				var got []string
				for _, r := range rows {
					m, ok := transcript.ParseMessage(transcript.Entry{Type: r.Type, Payload: r.Payload})
					if ok && m.Role == "user" {
						got = append(got, m.Text)
					}
				}
				if scenario == "restart" {
					assert.Equal(check, []string{"上一条排队消息", want}, got)
				} else {
					assert.Equal(check, []string{want}, got)
				}
			}, 5*time.Second, 10*time.Millisecond, "回答未自动送到完整主线")
		})
	}
}

// 完整主线的 fake orbd 与旧宿主一样，每次 agent.start 都只回 pid，不带 variant。
// 启动应答和接流分别卡住时不能停它；就绪后两种消息都不能等下一次分钟巡检。
func TestOwnerDeliveryWithoutVariant(t *testing.T) {
	e, _, _ := inboxEnv(t)
	main := coldMain(t, e)
	id := e.ask(main, yesNo)
	resultMap(t, e.call(main, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	starting, start := e.orbs.GateStart("")
	ready, attach := e.orbs.GateStream()
	stops := countCalls(e.orbs.Calls(), "agent.stop")
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	select {
	case <-starting:
	case <-time.After(5 * time.Second):
		t.Fatal("主线未开始启动")
	}
	require.NoError(t, e.c.AnswerQuestion(e.ctx, main.ID, id, []int{1}, ""))
	_, evs, err := e.c.items.Comment(e.ctx, it.ID, "补文档", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	checkWaiting := func() {
		t.Helper()
		e.c.questionTick(e.ctx)
		e.c.flushItemMail(e.ctx)
		assert.Nil(t, e.question(id).SentAt)
		assert.Equal(t, "owed", e.itemMail(evs[0].Action))
		assert.Equal(t, stops, countCalls(e.orbs.Calls(), "agent.stop"))
	}
	checkWaiting()
	start()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("主线未就绪")
	}
	checkWaiting()
	attach()
	require.Eventually(t, func() bool {
		return e.question(id).DeliveredAt != nil && e.itemMail(evs[0].Action) == "sent"
	}, 5*time.Second, 10*time.Millisecond, "应答一直不带 variant，仍须及时交接回答和事项通知")
	v, known := e.th.AgentVariant(e.ctx, main.ID)
	assert.True(t, known)
	assert.Empty(t, v)
	assert.Equal(t, stops, countCalls(e.orbs.Calls(), "agent.stop"), "不能重启正在启动的完整主线")
}

// 主线还是冷的。检查已经通过，在线程服务接手之前让受限收件尝试切换；不能让随后启动的受限 agent 收到主人的消息。
func TestRestrictedSwitchDuringOwnerDelivery(t *testing.T) {
	for _, kind := range []string{"question", "item"} {
		t.Run(kind, func(t *testing.T) {
			e, fa, sent := inboxEnv(t)
			main := coldMain(t, e)
			e.c.autoDeliver = func(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
				e.c.PostFinding(ctx, restrictedFinding("外部来信"))
				e.c.flushInbox(ctx)
				return e.th.Deliver(ctx, threadID, m, ack)
			}
			switch kind {
			case "question":
				id := e.ask(main, yesNo)
				require.NoError(t, e.c.AnswerQuestion(e.ctx, main.ID, id, []int{0}, ""))
				e.delivered(id)
			case "item":
				resultMap(t, e.call(main, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
				it, err := e.c.items.Get(e.ctx, "1")
				require.NoError(t, err)
				_, evs, err := e.c.items.Comment(e.ctx, it.ID, "补文档", workitems.Actor{Kind: workitems.ActorOwner})
				require.NoError(t, err)
				e.c.flushItemMail(e.ctx)
				require.Eventually(t, func() bool { return e.itemMail(evs[0].Action) == "sent" }, 10*time.Second, time.Millisecond)
				// 事项通知里的 asks 会让 fakeomp 弹出选择框。答完这一回合，才能切换到受限进程。
				require.Eventually(t, func() bool { return len(pending(t, e.th, main.ID)) == 1 }, 5*time.Second, time.Millisecond)
				var req struct{ ID string }
				require.NoError(t, json.Unmarshal(pending(t, e.th, main.ID)[0], &req))
				require.NoError(t, e.th.UIResponse(e.ctx, main.ID, answer(req.ID, true)))
			}
			starts := e.orbs.Starts(main.ID)
			require.NotEmpty(t, starts)
			require.Nil(t, starts[len(starts)-1].Variant, "收下主人消息的 agent 不应受限")
			assert.Contains(t, waitSent(t, e, fa, sent), "外部来信", "受限收件仍要交给受限 agent")
		})
	}
}

// 已交给线程服务，但还没写给 agent：重启后也要让完整主线先接手，不能只保护 Deliver 调用本身。
func TestRestrictedSwitchAfterOwnerDelivery(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	id := e.ask(main, yesNo)
	require.NoError(t, e.c.AnswerQuestion(e.ctx, main.ID, id, []int{0}, ""))
	require.Eventually(t, func() bool {
		rows, err := e.st.Q.ListOpenThreadSends(e.ctx, main.ID)
		return err == nil && len(rows) == 1 && rows[0].State == "queued"
	}, 5*time.Second, time.Millisecond)
	fa := &fakeAfter{}
	th := threads.New(threads.Config{DataDir: t.TempDir()}, e.st, e.orbs)
	defer th.Close()
	next := New(Config{Now: e.clk.Now, AfterFunc: fa.AfterFunc}, e.st, th, nil, hostStub{}, e.sched)
	th.SetCoordinator(next)
	next.PostFinding(e.ctx, restrictedFinding("外部来信"))
	require.True(t, fa.fireInbox())
	assert.False(t, next.mainRestricted(main.ID), "回答还排在发送队列里，不能切到受限主线")
}

// 切换先开始时，两张卡同时作答都不交给受限进程，恢复后按各自的键各送一次。
func TestBotQuestionsDuringRestrictedSwitch(t *testing.T) {
	e, fa, sent := inboxEnv(t)
	main := warmMain(t, e)
	first, second := e.ask(main, yesNo), e.ask(main, yesNo)
	arrived, release := e.orbs.GateStart("main_restricted")
	e.c.PostFinding(e.ctx, restrictedFinding("外部来信"))
	require.True(t, fa.fireInbox())
	// 完整进程先停，再由重查启动受限进程。测试接管了定时器，必须像生产环境一样驱动重查。
	require.Eventually(t, func() bool {
		fa.fireLastOf(mainModeRetry)
		select {
		case <-arrived:
			return true
		default:
			return false
		}
	}, 10*time.Second, 10*time.Millisecond)
	start := make(chan struct{})
	errs := make(chan error, 2)
	for i, id := range []string{first, second} {
		go func() {
			<-start
			errs <- e.c.AnswerQuestion(e.ctx, main.ID, id, []int{i}, "")
		}()
	}
	close(start)
	for range 2 {
		require.NoError(t, <-errs)
	}
	e.c.questionTick(e.ctx)
	assert.Nil(t, e.question(first).SentAt)
	assert.Nil(t, e.question(second).SentAt)
	release()
	require.Contains(t, waitSent(t, e, fa, sent), "外部来信")
	require.Eventually(t, func() bool {
		return e.question(first).DeliveredAt != nil && e.question(second).DeliveredAt != nil
	}, 5*time.Second, 10*time.Millisecond, "受限一段结束后不靠手动巡检也要及时交接")
	starts := e.orbs.Starts(main.ID)
	require.GreaterOrEqual(t, len(starts), 3)
	require.True(t, slices.ContainsFunc(starts, func(p apigen.LinkCtlAgentStartParams) bool {
		return p.Variant != nil && *p.Variant == apigen.AgentVariantMainRestricted
	}))
	require.Nil(t, starts[len(starts)-1].Variant)
	e.c.questionTick(e.ctx)
	want := []string{*e.question(first).Message, *e.question(second).Message}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		rows, err := e.st.Q.ListEntriesAfter(e.ctx, db.ListEntriesAfterParams{ThreadID: main.ID, Limit: 100})
		require.NoError(c, err)
		var got []string
		for _, row := range rows {
			m, ok := transcript.ParseMessage(transcript.Entry{Type: row.Type, Payload: row.Payload})
			if ok && m.Role == "user" && isQuestionAnswer(m.Text) {
				got = append(got, m.Text)
			}
		}
		assert.ElementsMatch(c, want, got)
	}, 10*time.Second, 5*time.Millisecond)
}
