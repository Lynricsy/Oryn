package orbs

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (h *harness) setLinkGrace(d time.Duration) {
	h.svc.mu.Lock()
	h.svc.linkGrace = d
	h.svc.mu.Unlock()
}

func (h *harness) addThread(orbID, state string) {
	h.t.Helper()
	id := ids.Thread()
	require.NoError(h.t, h.st.Q.CreateThread(context.Background(), db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orbID, TitleSource: "auto",
		State: state, SessionDir: "~/" + id, CreatedAt: 1, UpdatedAt: 1}))
}

// 退出触发的断链只摘掉连接，不再查库、通知订阅方或尝试唤醒。
func TestLinkDownDuringClose(t *testing.T) {
	b := newBare(t, nil)
	orb := b.orb(StateReady, 1)
	l := &orbLink{orbID: orb.ID}
	b.svc.links[orb.ID] = l
	b.svc.closed = true // Close 已标记关闭，正在逐个关会话
	b.svc.onLinkDown(l)
	_, linked := b.svc.Ctl(orb.ID)
	assert.False(t, linked)
	assert.Empty(t, b.events)
}

// 已经摘掉连接、还在处理断链的回调不会被 Close 遍历到，关库前仍须等它用完连接。
func TestCloseWaitsForLinkDown(t *testing.T) {
	b := newBare(t, nil)
	orb := b.orb(StateReady, 1)
	l := &orbLink{orbID: orb.ID}
	b.svc.links[orb.ID] = l
	synctest.Test(t, func(t *testing.T) {
		held, release := make(chan struct{}), make(chan struct{})
		b.svc.HookLinkDown(func(string) { close(held); <-release })
		go b.svc.onLinkDown(l)
		<-held
		done := make(chan struct{})
		go func() { b.svc.Close(); close(done) }()
		synctest.Wait()
		select {
		case <-done:
			t.Error("断链回调还要查库，Close 已经返回")
		default:
		}
		close(release)
		<-done
	})
}

func TestLateOrbTasksAfterClose(t *testing.T) {
	b := newBare(t, nil)
	ready, stopping := b.orb(StateReady, 1), b.orb(StateStopping, 1)
	b.svc.Close()

	// 收到迟到的 hello，或对账循环此时才准备补发停机任务。
	l := &orbLink{orbID: ready.ID, prepared: make(chan struct{})}
	b.svc.goAdvance(ready.ID, func() { b.svc.onHello(l) })
	b.svc.shutdownThenPauseStop(stopping.ID, 0)
	b.waitBG()
	assert.Empty(t, b.events)
	assert.Empty(t, b.pending(stopping.ID))
}

// 机器没了、orb 仍记作 ready：有人发消息（Wake）就在 linkGrace 后重新拉起，不等 ConnectTimeout；没人用的不提前拉起。
// 断线期间 linkDownAt 有值，界面不再显示就绪。
func TestLostMachineRevivedSoonWhenWanted(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	h.setLinkGrace(200 * time.Millisecond)
	orb, _ := h.readyOrb(drv, "")
	view := func() apigen.Orb {
		v := h.orbView(orb.ID)
		h.svc.ApplyLink(&v)
		return v
	}
	assert.Nil(t, view().LinkDownAt)

	before := drv.countOps("spawn")
	drv.orbd(orb.ID).disconnect()
	require.Eventually(t, func() bool { return !h.svc.Connected(orb.ID) }, 5*time.Second, 5*time.Millisecond)
	assert.NotNil(t, view().LinkDownAt, "机器没了不再显示就绪")
	time.Sleep(600 * time.Millisecond)
	assert.Equal(t, before, drv.countOps("spawn"), "没人在用：不提前拉起")

	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	require.Eventually(t, func() bool { return h.svc.Connected(orb.ID) }, 5*time.Second, 5*time.Millisecond)
	h.waitState(orb.ID, StateReady, 5*time.Second)
	assert.Equal(t, before+1, drv.countOps("spawn"))
	assert.Nil(t, view().LinkDownAt)
}

// 重新拉起的机器启动得慢，超过 linkGrace 还没连上：不是又断了线，不再拉起第二次；连上后照常就绪。
func TestSlowStartRevivedOnce(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	h.setLinkGrace(100 * time.Millisecond)
	orb, _ := h.readyOrb(drv, "")
	before := drv.countOps("spawn")
	drv.mu.Lock()
	drv.noConnect = true
	drv.mu.Unlock()
	drv.orbd(orb.ID).disconnect()
	require.Eventually(t, func() bool { return !h.svc.Connected(orb.ID) }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateConnecting, 5*time.Second)

	// 两次 Wake 挨得很近时，第二次看到的仍是 ready，会在拉起之后又排一次检查
	h.svc.reviveSoon(orb.ID)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, before+1, drv.countOps("spawn"))
	require.NoError(t, drv.orbd(orb.ID).connect())
	h.waitState(orb.ID, StateReady, 5*time.Second)
	assert.Equal(t, before+1, drv.countOps("spawn"))
}

// 判断断线之后、真正拉起之前机器已经连着（自己连回来，或由另一次检查拉起并就绪）：不再拉起，正连着的 link 不被换掉。
func TestReviveSkipsConnected(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb, _ := h.readyOrb(drv, "")
	before := drv.countOps("spawn")
	h.svc.mu.Lock()
	gen := h.svc.linkUps[orb.ID]
	h.svc.mu.Unlock()

	require.NoError(t, h.svc.Revive(context.Background(), orb.ID))
	assert.Equal(t, StateReady, h.waitState(orb.ID, StateReady, time.Second).State)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, before, drv.countOps("spawn"))
	assert.True(t, h.svc.Connected(orb.ID))
	h.svc.mu.Lock()
	defer h.svc.mu.Unlock()
	assert.Equal(t, gen, h.svc.linkUps[orb.ID], "还是原来那条 link")
	assert.False(t, h.svc.respawning[orb.ID], "没有拉起就不留标记，之后真的掉线照常处理")
}

// 只是断了一下网：orbd 在 linkGrace 内自己连回来，不重新拉起。
func TestBriefDisconnectNotRevived(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	h.setLinkGrace(400 * time.Millisecond)
	orb, _ := h.readyOrb(drv, "")
	before := drv.countOps("spawn")
	o := drv.orbd(orb.ID)
	o.disconnect()
	require.Eventually(t, func() bool { return !h.svc.Connected(orb.ID) }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	require.NoError(t, o.connect())
	time.Sleep(800 * time.Millisecond)
	assert.Equal(t, before, drv.countOps("spawn"))
	h.waitState(orb.ID, StateReady, time.Second)
}

// 有线程正在跑的 orb 机器没了：没人来点也会自动拉起。
func TestLostMachineRevivedWhileWorking(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	h.setLinkGrace(100 * time.Millisecond)
	orb, _ := h.readyOrb(drv, "")
	h.addThread(orb.ID, "working")
	before := drv.countOps("spawn")
	drv.orbd(orb.ID).disconnect()
	require.Eventually(t, func() bool { return drv.countOps("spawn") == before+1 }, 5*time.Second, 5*time.Millisecond)
	h.waitState(orb.ID, StateReady, 5*time.Second)
}

// 控制面重启时机器已经不在：线程正在跑、有消息还没送到、或正在准备的，从能接受 link 起算满 linkGrace 拉起；没人用的不动。
func TestRecoverRevivesOrbInUse(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	b.svc.linkGrace = 300 * time.Millisecond
	thread := func(orbID, state string) string {
		id := ids.Thread()
		require.NoError(t, b.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orbID, TitleSource: "auto",
			State: state, SessionDir: "~/" + id, CreatedAt: 1, UpdatedAt: 1}))
		return id
	}
	busy, queued, preparing, idle := b.orb(StateReady, 1), b.orb(StateReady, 1), b.orb(StateResuming, 1), b.orb(StateReady, 1)
	thread(busy.ID, "working")
	require.NoError(t, b.st.Q.InsertThreadSend(ctx, db.InsertThreadSendParams{ThreadID: thread(queued.ID, "idle"), Key: "k", State: "queued",
		Frame: []byte(`{"type":"prompt","message":"hi"}`), CreatedAt: 1}))
	thread(idle.ID, "idle")
	time.Sleep(400 * time.Millisecond) // 构造之后的启动工作不算在断线时长里
	run, stop := context.WithCancel(ctx)
	defer stop()
	go b.svc.Run(run)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, StateReady, b.state(busy.ID), "留出重连的时间")
	for _, o := range []db.Orb{busy, queued, preparing} {
		require.Eventually(t, func() bool { return b.state(o.ID) == StateWaking }, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, []string{"spawn:"}, b.pending(o.ID))
	}
	assert.Equal(t, StateReady, b.state(idle.ID))
}

// 准备途中机器死掉：自动重来一次就绪，不用手动重试；重来的那台又死掉则按连接超时报错，不反复重试。
func TestPreparingOrbRetriedOnce(t *testing.T) {
	for _, c := range []struct {
		name  string
		dies  int
		state string
	}{{"死一次", 1, StateReady}, {"死两次", 2, StateFailed}} {
		t.Run(c.name, func(t *testing.T) {
			drv := newFakeDriver()
			left := make(chan struct{}, c.dies)
			for range c.dies {
				left <- struct{}{}
			}
			drv.onSetup = func(orbID, _ string, _ apigen.LinkCtlSetupRunParams) apigen.LinkCtlSetupRunResult {
				select {
				case <-left:
					go drv.orbd(orbID).disconnect()
					time.Sleep(50 * time.Millisecond)
				default:
				}
				return apigen.LinkCtlSetupRunResult{Ok: true, SetupRan: true, DurationMs: 3}
			}
			h := newHarness(t, drv, nil, func(cfg *Config) { cfg.ConnectTimeout = 1500 * time.Millisecond })
			h.setLinkGrace(100 * time.Millisecond)
			orb, err := h.svc.Create(context.Background(), CreateParams{})
			require.NoError(t, err)
			h.waitState(orb.ID, c.state, 10*time.Second)
			assert.Equal(t, 2, drv.countOps("spawn"))
			failed := 0
			for _, e := range h.eventSeq(orb.ID) {
				if strings.HasSuffix(e, StateFailed) {
					failed++
				}
			}
			assert.Equal(t, c.dies-1, failed, "能自动恢复的不先报一次错")
		})
	}
}
