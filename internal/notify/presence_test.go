package notify

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

func (f *fixture) request(id, req string) {
	f.s.InputRequested(threads.InputEvent{ThreadID: id, RequestID: req, Frame: uiFrame(req)})
}

func TestPresenceInput(t *testing.T) {
	for _, leave := range []string{"失活", "切换线程", "断开", "静默过期"} {
		t.Run(leave, func(t *testing.T) {
			f := newFixture(t)
			id := f.thread("等待审批")
			p := f.s.cfg.Presence
			p.Report("a", true, "web", f.clock.Now())
			p.Focus("a", id)
			f.request(id, "r")
			f.advance(45 * time.Second)
			require.Empty(t, f.notifications())
			switch leave {
			case "失活":
				p.Report("a", false, "web", f.clock.Now())
			case "切换线程":
				p.Focus("a", "other")
			case "断开":
				p.Drop("a")
			case "静默过期":
				p.Report("a", true, "web", f.clock.Now())
				f.advance(60 * time.Second)
			}
			f.advance(2*time.Second - 1)
			require.Empty(t, f.notifications())
			f.advance(1)
			require.Len(t, f.notifications(), 1)
			p.Drop("a")
			f.advance(time.Minute)
			assert.Len(t, f.out.Notes(), 1)
		})
	}
}

func TestPresenceInactiveFocusAndSeen(t *testing.T) {
	f := newFixture(t)
	id := f.thread("审批")
	p := f.s.cfg.Presence
	p.Report("a", false, "desktop", f.clock.Now())
	p.Focus("a", id)
	f.request(id, "first")
	f.advance(time.Second)
	p.Report("a", false, "desktop", f.clock.Now())
	f.advance(time.Second)
	require.Len(t, f.notifications(), 1, "失活时重复上报不延后通知")
	f.request(id, "pending")
	f.request(id, "answered")
	f.timers.FireAll() // 去抖到点，但还没处理
	p.Report("a", true, "desktop", f.clock.Now())
	f.s.Seen(id)
	f.advance(10 * time.Second)
	require.Len(t, f.notifications(), 1)
	p.Focus("a", "")
	f.s.InputResolved(id, "answered")
	f.advance(2 * time.Second)
	ns := f.notifications()
	require.Len(t, ns, 2)
	assert.Equal(t, "pending", *ns[0].RequestID)
}

func TestPresenceMobileGrace(t *testing.T) {
	f := newFixture(t)
	id := f.thread("手机")
	p := f.s.cfg.Presence
	p.Report("m", true, "mobile", f.clock.Now())
	p.Focus("m", id)
	f.request(id, "r")
	f.advance(15 * time.Second)
	p.Report("m", true, "mobile", f.clock.Now())
	f.s.Seen(id)
	f.request(id, "r") // 重放同一请求不能重置宽限期
	f.advance(15*time.Second - 1)
	require.Empty(t, f.notifications())
	f.advance(1)
	require.Len(t, f.notifications(), 1)
	f.request(id, "cancel")
	f.s.InputResolved(id, "cancel")
	f.advance(time.Minute)
	assert.Len(t, f.out.Notes(), 1)
}

func TestPresenceMultipleAndLegacy(t *testing.T) {
	f := newFixture(t)
	id := f.thread("多端")
	p := f.s.cfg.Presence
	p.Focus("old", id)
	f.request(id, "r")
	f.advance(2 * time.Minute)
	require.Empty(t, f.notifications(), "从未上报的旧连接不会超时")
	p.Report("m", true, "mobile", f.clock.Now())
	p.Focus("m", id)
	p.Report("a", true, "web", f.clock.Now())
	p.Focus("a", id)
	p.Drop("old")
	f.advance(31 * time.Second)
	require.Empty(t, f.notifications(), "电脑仍在看")
	p.Drop("a")
	f.advance(0)
	assert.Len(t, f.notifications(), 1, "只剩手机且已过宽限期")
}

func TestPresenceStateChanges(t *testing.T) {
	for _, state := range []string{threads.StateIdle, threads.StateError} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			id := f.thread("回合")
			p := f.s.cfg.Presence
			p.Focus("a", id)
			ev := threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: state}
			p.Report("a", true, "desktop", f.clock.Now())
			f.s.StateChanged(ev)
			f.advance(time.Minute)
			require.Empty(t, f.notifications())
			f.s.StateChanged(ev)
			f.advance(time.Second)
			p.Report("a", true, "desktop", f.clock.Now())
			f.advance(3 * time.Second)
			require.Empty(t, f.notifications(), "去抖中重新在看")
			p.Report("a", false, "desktop", f.clock.Now())
			f.s.StateChanged(ev)
			f.advance(3 * time.Second)
			assert.Len(t, f.notifications(), 1)
		})
	}
}

func TestResultReadRetractsNotification(t *testing.T) {
	f := newFixture(t)
	id := f.thread("完成")
	o, err := threadstest.NewOrbs(f.st, "", t.TempDir())
	require.NoError(t, err)
	defer o.Close()
	th := threads.New(threads.Config{}, f.st, o)
	defer th.Close()
	th.AddObserver(f.s)
	f.done(id)
	require.Len(t, f.notifications(), 1)
	for _, unread := range []bool{false, true} {
		_, err := th.Patch(f.ctx, id, apigen.ThreadPatch{Unread: &unread})
		require.NoError(t, err)
		f.flush()
		ns := f.notifications()
		require.Len(t, ns, 1)
		require.NotNil(t, ns[0].ReadAt)
		require.Equal(t, []string{id}, f.out.Reads())
	}
	require.Equal(t, "完成 这里", ResultExcerpt("**完成**\n\n[这里](https://example.org)"))
	require.Len(t, []rune(ResultExcerpt(strings.Repeat("字", 501))), 400)
}

type presenceTicket struct{}

func (presenceTicket) Redeem(ticket string) (auth.Principal, bool) {
	return auth.Principal{Kind: "device", ID: ticket}, true
}

// 与 cmd/oryn 的首帧断言配对：把 attach 首连、重连的 sub 交给真实 Hub，检查未读和待推审批。
func TestAttachSubscriptionsKeepPendingApproval(t *testing.T) {
	f := newFixture(t)
	id := f.thread("待审批")
	require.NoError(t, f.st.Q.SetThreadUnread(f.ctx, db.SetThreadUnreadParams{ID: id, Unread: true}))
	orbs, err := threadstest.NewOrbs(f.st, "", t.TempDir())
	require.NoError(t, err)
	defer orbs.Close()
	th := threads.New(threads.Config{}, f.st, orbs)
	defer th.Close()
	cfg := f.s.cfg
	cfg.Presence = &th.Presence
	f.s, err = New(cfg, f.st, th, f.out)
	require.NoError(t, err)
	th.AddObserver(f.s)
	srv := httptest.NewServer(realtime.New(th, presenceTicket{}, nil, nil))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, th.RequestUI(ctx, id, uiFrame("cfm_1")))
	for range 2 {
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/?ticket=cli", nil)
		require.NoError(t, err)
		defer ws.CloseNow()
		require.NoError(t, wsjson.Write(ctx, ws, map[string]any{"type": "sub", "threadId": id, "afterSeq": 0}))
		var msg struct{ Type string }
		for msg.Type != "thread.snapshot" {
			require.NoError(t, wsjson.Read(ctx, ws, &msg))
			require.NotEqual(t, "error", msg.Type)
		}
		row, err := th.Get(ctx, id)
		require.NoError(t, err)
		require.True(t, row.Unread)
		require.False(t, f.s.Watching(id))
		f.advance(time.Second)
		require.NoError(t, ws.CloseNow())
	}
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, "cfm_1", *ns[0].RequestID)
}
