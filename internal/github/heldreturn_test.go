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

// 换环境途中来的 GitHub 评论，主人取回后重启控制面，真实线程服务上数执行次数。后两格是盖不住的窗口，记录现状。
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
			e := newListenEnv(t)
			dir := t.TempDir()
			bin, err := threadstest.FakeOmp()
			require.NoError(t, err)
			o, err := threadstest.NewOrbs(e.st, bin, filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=1")
			require.NoError(t, err)
			t.Cleanup(o.Close)
			ts := threads.New(threads.Config{DataDir: dir}, e.st, o)
			t.Cleanup(func() { ts.Close() })
			e.s.th = ts
			thr, err := ts.Create(e.ctx, threads.CreateParams{Prompt: "setup"})
			require.NoError(t, err)
			idle := func() bool {
				th, err := ts.Get(e.ctx, thr.ID)
				return err == nil && th.State == threads.StateIdle
			}
			require.Eventually(t, idle, 20*time.Second, 10*time.Millisecond)
			_, err = e.st.DB.Exec(`UPDATE threads SET project_id = ? WHERE id = ?`, e.prj, thr.ID)
			require.NoError(t, err)
			e.linkPull(thr.ID, 77)
			row, err := e.st.Q.GetThread(e.ctx, thr.ID)
			require.NoError(t, err)

			op, snap := ids.New("swp"), ids.Snapshot()
			require.NoError(t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: op, Kind: "snapshot", Stage: "quiesce", FromOrbID: row.OrbID,
				SnapshotID: &snap, TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: 1}))
			flush := func() { e.clock.Add(16 * time.Second); e.s.flush(e.ctx) }
			restart := func() {
				ts.Close()
				o.Rebind()
				require.NoError(t, o.Relink(*row.OrbID))
				ts = threads.New(threads.Config{DataDir: dir}, e.st, o)
				e.s.outboxMu.Lock()
				e.s.th, e.s.outboxSending = ts, nil // 在途的记账只在内存里
				e.s.outboxMu.Unlock()
				ts.ResumeSends()
			}
			owed := func() int {
				rows, err := e.st.Q.ListPendingGithubOutboxByKey(e.ctx, db.ListPendingGithubOutboxByKeyParams{ThreadID: thr.ID, RepoID: 42, Number: 77})
				require.NoError(t, err)
				return len(rows)
			}

			e.deliver("issue_comment", issueCommentEvent(77, true, "alice", "Please rebase."))
			flush()
			if tc.restartFirst {
				restart()
			}
			var keys []string
			require.NoError(t, ts.Subscribe(e.ctx, thr.ID, func(s threads.Snapshot) {
				for _, m := range s.Agent.Waiting {
					keys = append(keys, m.Key)
				}
			}))
			require.Len(t, keys, 1)
			if tc.unsettled {
				_, err := e.st.DB.Exec(`CREATE TRIGGER killed BEFORE UPDATE ON github_outbox BEGIN SELECT RAISE(ABORT, 'killed'); END`)
				require.NoError(t, err)
			}
			res, err := ts.ReturnWaiting(e.ctx, thr.ID, keys)
			require.NoError(t, err)
			require.Len(t, res, 1)
			assert.EqualValues(t, "returned", res[0].Status)
			assert.Equal(t, tc.want, owed(), "取回答复之前就已经销账")
			if tc.unsettled {
				_, err := e.st.DB.Exec(`DROP TRIGGER killed`)
				require.NoError(t, err)
			}
			_, err = e.st.Q.FinishSwapOp(e.ctx, db.FinishSwapOpParams{ID: op, FromStage: "quiesce", Stage: "cancelled", Now: 2})
			require.NoError(t, err)

			for range 2 { // 再启动一次，次数不变
				restart()
				flush()
				mark := ids.New("mark")
				frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": mark})
				require.NoError(t, ts.Command(e.ctx, thr.ID, frame, nil))
				count := func(text string) (n int) {
					for _, c := range o.Commands(thr.ID) {
						if strings.Contains(c, text) {
							n++
						}
					}
					return n
				}
				require.Eventually(t, func() bool { return count(mark) == 1 && idle() }, 20*time.Second, 10*time.Millisecond, "排在后面的一条已经送到")
				assert.Equal(t, tc.want, count("Oryn GitHub event on"))
				assert.Zero(t, owed())
			}
		})
	}
}
