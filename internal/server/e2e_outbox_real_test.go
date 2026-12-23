package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 已受理的消息落库之后（threads/outbox.go），用钉住的真实 omp 核对各个时刻的重启。控制面在某一步之后崩溃，等于库停在那一步：
// 触发器记下每条消息每一步的那一行，关掉控制面之后把它放回去再启动。执行次数仍以往文件追加的行数为准。没有 omp 时跳过（CI 没有）。

const recordSteps = `
CREATE TABLE zz_steps AS SELECT * FROM thread_sends WHERE 0;
CREATE TRIGGER zz_step AFTER UPDATE ON thread_sends WHEN NEW.frame IS NOT NULL BEGIN
	INSERT INTO zz_steps SELECT * FROM thread_sends WHERE thread_id = NEW.thread_id AND key = NEW.key;
END;`

// crash 重启控制面，keys 这些消息停在 step（written：写出了、应答没记下；accepted：应答记下了、还不知道读到没有）。
func crash(t *testing.T, s *stack, step string, keys ...string) {
	t.Helper()
	s.restartWith(func() {
		conn, err := sql.Open("sqlite", filepath.Join(s.cfg.DataDir, store.FileName))
		require.NoError(t, err)
		defer conn.Close()
		for _, key := range keys {
			res, err := conn.Exec(`INSERT OR REPLACE INTO thread_sends SELECT * FROM zz_steps WHERE key = ? AND state = ? LIMIT 1`, key, step)
			require.NoError(t, err)
			n, err := res.RowsAffected()
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "%s 没有到过 %s", key, step)
		}
	})
}

func (r *resendRig) kill() {
	r.t.Helper()
	old, err := os.ReadFile(r.pid)
	require.NoError(r.t, err)
	n, err := strconv.Atoi(strings.TrimSpace(string(old)))
	require.NoError(r.t, err)
	require.NoError(r.t, syscall.Kill(n, syscall.SIGKILL))
}

func copies(t *testing.T, s *stack, threadID string) []string {
	t.Helper()
	d, err := s.srv.Threads.GetComposerDraft(context.Background(), threadID)
	require.NoError(t, err)
	out := []string{}
	for _, c := range d.Conflicts {
		out = append(out, c.Text)
	}
	return out
}

// noOpen 等所有消息都有结果：没有还留着正文的。
func noOpen(t *testing.T, s *stack, threadID string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		rows, err := s.srv.Store.Q.ListOpenThreadSends(context.Background(), threadID)
		assert.NoError(c, err)
		assert.Empty(c, rows)
	}, 60*time.Second, 20*time.Millisecond)
}

// 两条正文相同、键不同的消息：第一条在跑、第二条排在 Core 里，这时控制面崩溃。后台恢复与两个标签页的重发同时进行，每条恰好执行一次；
// agent 进程也没了的，跑过的那条算送达，排着的那条还给主人，都不再执行。
func TestE2EOutboxCrashRealOmp(t *testing.T) {
	r := newResendRig(t)
	_, err := r.srv.Store.DB.Exec(recordSteps)
	require.NoError(t, err)
	for i := range resendRounds() {
		step, killed := []string{"written", "accepted"}[i%2], i%4 >= 2
		r.create()
		r.idle(r.id)
		name := fmt.Sprintf("x%d", i)
		k1, k2 := "outbox-key-1-"+name, "outbox-key-2-"+name
		f1, ch1 := r.send("prompt", k1, "RUN-"+name)
		assert.True(t, r.reply(ch1).Success)
		r.ranAndHeld(name)
		f2, ch2 := r.send("follow_up", k2, "RUN-"+name)
		assert.True(t, r.reply(ch2).Success)

		if killed {
			// 重启期间 agent 进程没了：orbd 会拉起新的
			r.kill()
		}
		crash(t, r.stack, step, k1, k2)
		type tab struct {
			ch  chan json.RawMessage
			err error
		}
		resend := func(key string, frame json.RawMessage) tab {
			ch := make(chan json.RawMessage, 1)
			err := r.srv.Threads.CommandKeyed(context.Background(), r.id, key, frame, func(b json.RawMessage) { ch <- b })
			return tab{ch, err}
		}
		done := make(chan [2]tab, 2)
		for range 2 { // 两个标签页
			go func() { done <- [2]tab{resend(k1, f1), resend(k2, f2)} }()
		}
		one, two := <-done, <-done
		close(r.llm.gate(name))
		noOpen(t, r.stack, r.id)
		r.idle(r.id)
		label := fmt.Sprintf("第 %d 轮 停在 %s agent 也重启=%t", i, step, killed)
		if killed {
			assert.Equal(t, 1, r.count(name), label)
			assert.Equal(t, []string{"RUN-" + name}, copies(t, r.stack, r.id), label)
		} else {
			assert.Equal(t, 2, r.count(name), label)
			assert.Empty(t, copies(t, r.stack, r.id), label)
		}
		for _, pair := range [][2]tab{one, two} {
			require.NoError(t, pair[0].err, label)
		}
		// 都有了结论之后再重发：不再执行。agent 答过收下的重放原来的应答，没答过而又没了的说明已还给主人
		n := r.count(name)
		assert.True(t, r.reply(r.resend(k1, f1)).Success, label)
		got := r.reply(r.resend(k2, f2))
		if killed && step == "written" {
			assert.Equal(t, threads.CodeSendReturned, got.Code, label)
		} else {
			assert.True(t, got.Success, label)
		}
		r.idle(r.id)
		assert.Equal(t, n, r.count(name), label)
	}
}

// 冷启动途中发出，页面随即关掉，控制面重启两次：不用网页重发，三条照顺序各执行一次。
func TestE2EOutboxColdStartRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i := range resendRounds() {
		require.NoError(t, os.WriteFile(r.hld, nil, 0o600))
		r.create()
		name := fmt.Sprintf("c%d", i)
		for j, text := range []string{name + "a", name + "b", name + "b"} {
			close(r.llm.openGate(text))
			r.send("follow_up", fmt.Sprintf("cold-key-%s-%d", name, j), "RUN-"+text)
		}
		r.restart()
		r.restart()
		require.NoError(t, os.Remove(r.hld))
		noOpen(t, r.stack, r.id)
		r.idle(r.id)
		b, _ := os.ReadFile(r.llm.file)
		var got []string
		for _, l := range strings.Fields(string(b)) {
			if strings.HasPrefix(l, name) {
				got = append(got, l)
			}
		}
		assert.Equal(t, []string{name + "a", name + "b", name + "b"}, got, "第 %d 轮", i)
		assert.Empty(t, copies(t, r.stack, r.id))
	}
}

// 助手与 Space 对话跑在协调宿主里，agent 进程随控制面一起重启：模型读到过的那条算送达，还排在它队列里的还给主人，都不重复。
func TestE2EOutboxCoordinatorRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	for _, kind := range []string{"助手", "Space"} {
		t.Run(kind, func(t *testing.T) {
			for i := range resendRounds() {
				r := newCoordRig(t, omp, kind)
				key := fmt.Sprintf("coord-key-%d", i)
				frame := json.RawMessage(`{"type":"follow_up","message":"还排着"}`)
				reply := make(chan json.RawMessage, 1)
				require.NoError(t, r.srv.Threads.CommandKeyed(context.Background(), r.id, key, frame, func(b json.RawMessage) { reply <- b }))
				require.Contains(t, string(<-reply), `"success":true`)
				r.restart()
				require.EventuallyWithT(t, func(c *assert.CollectT) { assert.Equal(c, []string{"还排着"}, copies(t, r.stack, r.id)) }, 60*time.Second, 20*time.Millisecond)
				noOpen(t, r.stack, r.id)
				// 再重发也不会进入对话
				require.NoError(t, r.srv.Threads.CommandKeyed(context.Background(), r.id, key, frame, func(b json.RawMessage) { reply <- b }))
				assert.Contains(t, string(<-reply), `"success":true`, "重放 agent 收下时的应答")
				entries, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 500})
				require.NoError(t, err)
				seen := 0
				for _, e := range entries {
					if strings.Contains(string(e.Payload), "还排着") {
						seen++
					}
				}
				assert.Zero(t, seen, "会话里不该有它")
				assert.Equal(t, []string{"还排着"}, copies(t, r.stack, r.id), "只有一份")
				r.srv.Close()
			}
		})
	}
}
