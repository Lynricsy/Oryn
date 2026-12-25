package github

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

func TestMain(m *testing.M) { os.Exit(threadstest.Main(m)) }

const heldPull = 77

// heldEnv 是真实线程服务上一条正在换环境的线程，关联 PR #77；换完只看 swap_ops，这里不真的搬。
type heldEnv struct {
	*listenEnv
	dir, thr, orb string
	o             *threadstest.Orbs
	ts            *threads.Service
}

func newHeldEnv(t *testing.T) *heldEnv {
	t.Helper()
	e := &heldEnv{listenEnv: newListenEnv(t), dir: t.TempDir()}
	bin, err := threadstest.FakeOmp()
	require.NoError(t, err)
	e.o, err = threadstest.NewOrbs(e.st, bin, filepath.Join(e.dir, "orbs"), "FAKEOMP_DELAY_MS=1")
	require.NoError(t, err)
	t.Cleanup(e.o.Close)
	t.Cleanup(func() { e.ts.Close() })
	e.start()
	thr, err := e.ts.Create(e.ctx, threads.CreateParams{Prompt: "setup"})
	require.NoError(t, err)
	e.thr = thr.ID
	require.Eventually(t, e.idle, 20*time.Second, 10*time.Millisecond)
	_, err = e.st.DB.Exec(`UPDATE threads SET project_id = ? WHERE id = ?`, e.prj, e.thr)
	require.NoError(t, err)
	e.linkPull(e.thr, heldPull)
	row, err := e.st.Q.GetThread(e.ctx, e.thr)
	require.NoError(t, err)
	e.orb = *row.OrbID
	op, snap := ids.New("swp"), ids.Snapshot()
	require.NoError(t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: op, Kind: threads.SwapKindSnapshot, Stage: threads.SwapStageQuiesce,
		FromOrbID: &e.orb, SnapshotID: &snap, TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: 1}))
	require.NoError(t, e.st.Q.AddSwapOpThread(e.ctx, db.AddSwapOpThreadParams{OpID: op, ThreadID: e.thr}))
	return e
}

func (e *heldEnv) start() {
	e.ts = threads.New(threads.Config{DataDir: e.dir}, e.st, e.o)
	e.s.outboxMu.Lock()
	e.s.th, e.s.outboxSending = e.ts, nil // 在途的记账只在内存里
	e.s.outboxMu.Unlock()
}

// restart 重启控制面。
func (e *heldEnv) restart() {
	e.t.Helper()
	e.ts.Close()
	e.o.Rebind()
	require.NoError(e.t, e.o.Relink(e.orb))
	e.start()
	e.ts.ResumeSends()
}

func (e *heldEnv) idle() bool {
	th, err := e.ts.Get(e.ctx, e.thr)
	return err == nil && th.State == threads.StateIdle
}

// flushDue 跑一轮已到期的投递。
func (e *heldEnv) flushDue() { e.clock.Add(16 * time.Second); e.s.flush(e.ctx) }

// owed 是还没销账的回流行数。
func (e *heldEnv) owed() int {
	e.t.Helper()
	rows, err := e.st.Q.ListPendingGithubOutboxByKey(e.ctx, db.ListPendingGithubOutboxByKeyParams{ThreadID: e.thr, RepoID: 42, Number: heldPull})
	require.NoError(e.t, err)
	return len(rows)
}

// waiting 是等待条里的键。
func (e *heldEnv) waiting() []string {
	e.t.Helper()
	var keys []string
	require.NoError(e.t, e.ts.Subscribe(e.ctx, e.thr, func(s threads.Snapshot) {
		for _, m := range s.Agent.Waiting {
			keys = append(keys, m.Key)
		}
	}))
	return keys
}

// takeBack 取回等待条里仅有的一条；unsettled 为真时取回已提交、回流行没能记成已投递。
func (e *heldEnv) takeBack(unsettled bool) {
	e.t.Helper()
	keys := e.waiting()
	require.Len(e.t, keys, 1)
	if unsettled {
		_, err := e.st.DB.Exec(`CREATE TRIGGER unsettled BEFORE UPDATE ON github_outbox BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		require.NoError(e.t, err)
	}
	res, err := e.ts.ReturnWaiting(e.ctx, e.thr, keys)
	require.NoError(e.t, err)
	require.Len(e.t, res, 1)
	assert.EqualValues(e.t, "returned", res[0].Status)
	if unsettled {
		_, err := e.st.DB.Exec(`DROP TRIGGER unsettled`)
		require.NoError(e.t, err)
	}
}

// ran 等排在后面的一条送到，返回 agent 收到过几次 GitHub 事件。
func (e *heldEnv) ran() int {
	e.t.Helper()
	count := func(text string) (n int) {
		for _, c := range e.o.Commands(e.thr) {
			if strings.Contains(c, text) {
				n++
			}
		}
		return n
	}
	mark := ids.New("mark")
	frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": mark})
	require.NoError(e.t, e.ts.Command(e.ctx, e.thr, frame, nil))
	require.Eventually(e.t, func() bool { return count(mark) == 1 && e.idle() }, 20*time.Second, 10*time.Millisecond)
	return count("Oryn GitHub event on")
}

// 换环境途中来的 GitHub 评论，主人取回后重启控制面，数执行次数。后两格是盖不住的窗口，记录现状。
func TestHeldEventTakenBack(t *testing.T) {
	for name, tc := range map[string]struct {
		// unsettled：取回已提交、回流行还没销账就退出；restartFirst：取回之前控制面先重启过，内存里没有原来的发起方。
		unsettled, restartFirst bool
		want                    int
	}{
		"取回":         {want: 0},
		"取回后没销账就退出":  {unsettled: true, want: 1},
		"控制面先重启过再取回": {restartFirst: true, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := newHeldEnv(t)
			e.deliver("issue_comment", issueCommentEvent(heldPull, true, "alice", "Please rebase."))
			e.flushDue()
			if tc.restartFirst {
				e.restart()
			}
			e.takeBack(tc.unsettled)
			assert.Equal(t, tc.want, e.owed())
			_, err := e.ts.CancelSwap(e.ctx, e.orb)
			require.NoError(t, err)
			for range 2 { // 再启动一次，次数不变
				e.restart()
				e.flushDue()
				assert.Equal(t, tc.want, e.ran())
				// 销账在 agent 应答之后：应答没处理完就重启会再投一次（已知，与 0.3.4 相同），这里等到销账再重启
				require.Eventually(t, func() bool { return e.owed() == 0 }, 10*time.Second, 10*time.Millisecond)
			}
		})
	}
}

// 已知问题（ptd_01MANJ81ZKWX2T9SPQN4TAFWH9，0.3.4 就有）：暂持期间控制面重启过、没有取回的，换完执行 2 次：暂持的那份恢复了，
// 没销账的回流行又投一份。修好后改成 1。
func TestHeldEventRestartRunsTwice(t *testing.T) {
	e := newHeldEnv(t)
	e.deliver("issue_comment", issueCommentEvent(heldPull, true, "alice", "Please rebase."))
	e.flushDue()
	e.restart()
	e.flushDue()
	_, err := e.ts.CancelSwap(e.ctx, e.orb)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return e.owed() == 0 }, 20*time.Second, 10*time.Millisecond)
	assert.Equal(t, 2, e.ran())
}

// 取回时回流行没记成、控制面也没退出：下一轮又投一次。还没换完的重新出现在等待条里，不管它换完执行一次，再取回就不执行；
// 已经换完的不列出，直接执行一次。
func TestHeldEventComesBackWhenUnsettled(t *testing.T) {
	for name, tc := range map[string]struct{ moved, again bool }{"没换完，不管它": {}, "没换完，再取回": {again: true}, "已经换完": {moved: true}} {
		t.Run(name, func(t *testing.T) {
			e := newHeldEnv(t)
			e.deliver("issue_comment", issueCommentEvent(heldPull, true, "alice", "Please rebase."))
			e.flushDue()
			e.takeBack(true)
			require.Empty(t, e.waiting())
			require.Equal(t, 1, e.owed())
			finish := func() {
				_, err := e.ts.CancelSwap(e.ctx, e.orb)
				require.NoError(t, err)
			}
			want := 1
			if tc.moved {
				finish()
				e.flushDue()
				assert.Empty(t, e.waiting())
			} else {
				e.flushDue()
				require.Len(t, e.waiting(), 1)
				if tc.again {
					want = 0
					e.takeBack(false)
					assert.Zero(t, e.owed())
				}
				finish()
			}
			assert.Equal(t, want, e.ran())
			require.Eventually(t, func() bool { return e.owed() == 0 }, 10*time.Second, 10*time.Millisecond)
			e.restart()
			e.flushDue()
			assert.Equal(t, want, e.ran(), "重启后不变")
		})
	}
}
