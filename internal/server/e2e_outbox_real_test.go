package server

import (
	"context"
	"database/sql"
	"encoding/base64"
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

func (r *resendRig) kill() { killPID(r.t, r.pid) }

func killPID(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(n, syscall.SIGKILL))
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
			r.send([]string{"follow_up", "prompt"}[i%2], fmt.Sprintf("cold-key-%s-%d", name, j), "RUN-"+text)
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

// 带图的消息在 orb 唤醒途中排着，重启前或重启后其中一张被打了码：续投的那条不带它，文字、另一张图与附件照常恰好送达一次。
// 已经被 agent 收下、没读到就丢了的，还给主人的那份同样不带它。按模型实际收到的像素判定。
func TestE2EOutboxWithheldRealOmp(t *testing.T) {
	for _, when := range []string{"不打码", "重启前打码", "重启后打码", "agent 收下后打码、agent 也没了"} {
		t.Run(when, func(t *testing.T) {
			for i := range resendRounds() {
				r := newSteerRig(t, "main")
				bin := os.Getenv("ORYN_AGENT_BIN")
				lost := strings.HasPrefix(when, "agent")
				if !lost {
					close(r.llm.gate("main"))
					r.idle(r.id)
					r.rest("POST", "/api/v1/orbs/"+r.orb+"/pause", map[string]string{"mode": "stop"}, nil, 202)
					r.waitOrbState(r.orb, "stopped", 60*time.Second)
					require.NoError(t, os.WriteFile(bin+".hold", nil, 0o600))
				}
				var imgs []any
				for _, n := range []string{"red", "green"} {
					imgs = append(imgs, map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(n)), "orynRef": r.att[n]})
				}
				frame, err := json.Marshal(map[string]any{"type": "follow_up", "message": "看这两张", "images": imgs, "orynAttachments": []string{r.att["red"], r.att["green"]}})
				require.NoError(t, err)
				reply := make(chan json.RawMessage, 1)
				require.NoError(t, r.srv.Threads.CommandKeyed(context.Background(), r.id, "withheld-key", frame, func(b json.RawMessage) { reply <- b }))
				if lost {
					require.Contains(t, string(<-reply), `"success":true`)
				}
				mask := func() { r.withhold(r.id, []string{r.att["red"]}, []string{"m1"}) }
				if when == "重启前打码" || lost {
					mask()
				}
				if lost {
					r.restartWith(func() { killPID(t, bin+".pid") })
				} else {
					r.restart()
				}
				if when == "重启后打码" {
					mask()
				}
				if lost {
					require.EventuallyWithT(t, func(c *assert.CollectT) { assert.Len(c, copies(t, r.stack, r.id), 1) }, 60*time.Second, 20*time.Millisecond)
					noOpen(t, r.stack, r.id)
					d, err := r.srv.Threads.GetComposerDraft(context.Background(), r.id)
					require.NoError(t, err)
					require.Len(t, d.Conflicts, 1, "只有一份")
					assert.Contains(t, d.Conflicts[0].Text, "看这两张")
					assert.Contains(t, d.Conflicts[0].State, r.att["green"])
					assert.NotContains(t, d.Conflicts[0].State, r.att["red"])
					close(r.llm.gate("main")) // 被打断的首回合自动续跑，放行它
				} else {
					require.NoError(t, os.Remove(bin+".hold"))
					noOpen(t, r.stack, r.id)
				}
				r.idle(r.id)
				var seen []steerSeen
				r.llm.mu.Lock()
				for _, m := range r.llm.last["main"] {
					if strings.Contains(m.text, "看这两张") {
						seen = append(seen, m)
					}
				}
				r.llm.mu.Unlock()
				if lost {
					assert.Empty(t, seen, "第 %d 轮", i)
				} else if assert.Len(t, seen, 1, "第 %d 轮", i) {
					want := []string{"green"}
					if when == "不打码" {
						want = []string{"red", "green"}
						assert.Contains(t, seen[0].text, r.att["red"])
					} else {
						assert.NotContains(t, seen[0].text, r.att["red"])
					}
					assert.Equal(t, want, colours(seen), "第 %d 轮", i)
					assert.Contains(t, seen[0].text, r.att["green"])
					assert.Empty(t, copies(t, r.stack, r.id))
				}
				r.srv.Close()
			}
		})
	}
}
