package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 旁问（threads/asides.go）在真实的控制面、orbd 与钉住的 omp 上验证：不打断主任务；是要求才转给主任务；没答完时原话有明确去处；
// 每条都只执行一次。模型端是假的（见 holdLLM）。

// keyed 像网页那样带着键发一条，返回应答。
func (r *stopRig) keyed(frame map[string]any) string {
	r.t.Helper()
	ch := make(chan json.RawMessage, 1)
	b, _ := json.Marshal(frame)
	require.NoError(r.t, r.srv.Threads.CommandKeyed(context.Background(), r.id, ids.New("k"), b, func(b json.RawMessage) { ch <- b }))
	select {
	case b := <-ch:
		return string(b)
	case <-time.After(20 * time.Second):
		r.t.Fatal("没有应答")
		return ""
	}
}

// aside 发一条旁问，回答停在半途。
func (r *stopRig) aside(answer string) (text, name string) {
	r.t.Helper()
	text, name = r.hold()
	r.llm.mu.Lock()
	if r.llm.say == nil {
		r.llm.say = map[string]string{}
	}
	r.llm.say[name] = answer
	r.llm.mu.Unlock()
	assert.Contains(r.t, r.keyed(map[string]any{"type": "steer", "message": text, "orynAside": true}), `"success":true`)
	return text, name
}

// asideOf 等 question 那条旁问到了 handling。
func (r *stopRig) asideOf(question, handling string) (got apigen.ThreadAside) {
	r.t.Helper()
	ok := false
	for end := time.Now().Add(20 * time.Second); !ok && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		for _, a := range r.asides() {
			if a.Question == question {
				got, ok = a, string(a.Handling) == handling && a.Status != "running"
			}
		}
	}
	require.True(r.t, ok, "旁问没有到 %s：%+v", handling, got)
	return got
}

func (r *stopRig) asides() (out []apigen.ThreadAside) {
	r.t.Helper()
	require.NoError(r.t, r.srv.Threads.Subscribe(context.Background(), r.id, func(s threads.Snapshot) { out = s.Asides }))
	return out
}

func (r *stopRig) seen(name string) int {
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	return r.llm.seen[name]
}

func (r *stopRig) returned() (out []string) {
	r.t.Helper()
	d, err := r.srv.Threads.GetComposerDraft(context.Background(), r.id)
	require.NoError(r.t, err)
	for _, c := range d.Conflicts {
		out = append(out, c.Text)
	}
	return out
}

func TestE2EAsideRealOmp(t *testing.T) {
	r := newStopRig(t)

	t.Run("只是问一句：主任务不知道，之后能改成引导，只发一次", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("因为快")
		r.running(name)
		close(r.llm.gate(name))
		a := r.asideOf(text, "none")
		assert.Contains(t, a.Answer, "因为快")
		assert.Equal(t, 1, r.seen(main), "主任务没有被打断")
		assert.Contains(t, r.keyed(map[string]any{"type": "prompt", "message": "x", "streamingBehavior": "steer", "orynAsideSteer": a.ID}), `"success":true`)
		r.asideOf(text, "steered")
		time.Sleep(200 * time.Millisecond)
		close(r.llm.gate(main))
		require.Eventually(t, func() bool { return r.seen(name) == 2 }, 30*time.Second, 10*time.Millisecond, "主任务读到原话")
		r.idle()
		assert.Equal(t, 2, r.seen(name))
		err := r.srv.Threads.CommandKeyed(context.Background(), r.id, ids.New("k"),
			json.RawMessage(`{"type":"prompt","message":"x","streamingBehavior":"steer","orynAsideSteer":"`+a.ID+`"}`), func(json.RawMessage) {})
		assert.ErrorContains(t, err, "already")
	})

	t.Run("是要求：Core 整理后转给主任务，只有一次", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		r.llm.gate("inj1x")
		text, name := r.aside("<inject>HOLD-inj1x 改用 B</inject>好，已转告")
		r.running(name)
		close(r.llm.gate(name))
		time.Sleep(500 * time.Millisecond)
		close(r.llm.gate(main))
		r.running("inj1x")
		a := r.asideOf(text, "sent")
		assert.Equal(t, "HOLD-inj1x 改用 B", a.Request)
		assert.NotContains(t, a.Answer, "inject")
		close(r.llm.gate("inj1x"))
		r.idle()
		assert.Equal(t, 1, r.seen("inj1x"))
		assert.Equal(t, 1, r.seen(name))
	})

	t.Run("自闭合块只转交一次原话，卡片不露出标记", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("<inject/>已转告")
		r.running(name)
		close(r.llm.gate(name))
		a := r.asideOf(text, "sent")
		assert.Equal(t, text, a.Request)
		assert.NotContains(t, a.Answer, "inject")
		close(r.llm.gate(main))
		require.Eventually(t, func() bool { return r.seen(name) == 2 }, 30*time.Second, 10*time.Millisecond)
		r.idle()
		assert.Equal(t, 2, r.seen(name), "一次旁问、一次原话引导")
		assert.NotContains(t, r.returned(), text)
	})

	t.Run("没答完主任务就结束：原话交给主任务", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("晚了")
		r.running(name)
		close(r.llm.gate(main))
		r.asideOf(text, "original")
		require.Eventually(t, func() bool { return r.seen(name) == 2 }, 30*time.Second, 10*time.Millisecond)
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 2, r.seen(name))
		assert.NotContains(t, r.returned(), text)
	})

	t.Run("主人停止：放回输入框，不执行", func(t *testing.T) {
		r.running(r.owner())
		text, name := r.aside("停")
		r.running(name)
		require.NoError(t, r.srv.Threads.Abort(context.Background(), r.id))
		r.asideOf(text, "returned")
		r.idle()
		assert.Contains(t, r.returned(), text)
		assert.Equal(t, 1, r.seen(name))
	})

	t.Run("控制面重启：接着答完", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("重启后答的")
		r.running(name)
		r.restart()
		r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "working" })
		close(r.llm.gate(name))
		assert.Contains(t, r.asideOf(text, "none").Answer, "重启后答的")
		close(r.llm.gate(main))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
		assert.NotContains(t, r.returned(), text)
	})

	// 旁问还在答时记下库里的两行，等它有了去处、控制面停下后放回去，再启动：与结束的帧丢在断线里一样
	for name, ended := range map[string]bool{"答完，主任务还在跑": false, "没答完，原话交给了主任务": true} {
		t.Run("结束的帧丢了："+name, func(t *testing.T) {
			main := r.owner()
			r.running(main)
			text, name := r.aside("丢帧前答的")
			r.running(name)
			exec := func(qs ...string) {
				conn, err := sql.Open("sqlite", "file:"+filepath.Join(r.cfg.DataDir, store.FileName)+"?_pragma=busy_timeout(5000)")
				require.NoError(t, err)
				defer func() { _ = conn.Close() }()
				for _, q := range qs {
					_, err := conn.Exec(q)
					require.NoError(t, err, q)
				}
			}
			exec(`CREATE TABLE tmp_sends AS SELECT * FROM thread_sends WHERE key IN (SELECT send_key FROM thread_asides WHERE status = 'running')`,
				`CREATE TABLE tmp_asides AS SELECT * FROM thread_asides WHERE status = 'running'`)
			if ended {
				close(r.llm.gate(main))
				r.asideOf(text, "original")
				close(r.llm.gate(name))
				r.idle()
			} else {
				close(r.llm.gate(name))
				r.asideOf(text, "none")
			}
			seen := r.seen(name)
			r.restartWith(func() {
				exec(`INSERT OR REPLACE INTO thread_sends SELECT * FROM tmp_sends`, `INSERT OR REPLACE INTO thread_asides SELECT * FROM tmp_asides`,
					`DROP TABLE tmp_sends`, `DROP TABLE tmp_asides`)
			})
			if ended {
				r.asideOf(text, "original")
			} else {
				assert.Contains(t, r.asideOf(text, "none").Answer, "丢帧前答的")
				close(r.llm.gate(main))
				r.idle()
			}
			assert.Equal(t, seen, r.seen(name), "不再执行一遍")
			assert.NotContains(t, r.returned(), text)
		})
	}

	t.Run("agent 进程没了：放回输入框，不执行", func(t *testing.T) {
		r.running(r.owner())
		text, name := r.aside("没了")
		r.running(name)
		r.killAgent()
		r.asideOf(text, "returned")
		assert.Contains(t, r.returned(), text)
		r.running("resume1")
		close(r.llm.gate("resume1"))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
	})

	t.Run("改选排队：主任务结束后才执行，不留卡片", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		before := len(r.asides())
		text, name := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "follow_up", "message": text}), `"success":true`)
		time.Sleep(200 * time.Millisecond)
		assert.Zero(t, r.seen(name))
		close(r.llm.gate(main))
		r.running(name)
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
		assert.Len(t, r.asides(), before)
	})

	t.Run("普通旁路提问未结束：工作旁问独立答完，不再引导主任务", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		question, busy := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "btw", "question": question}), `"success":true`)
		r.running(busy)
		text, name := r.aside("单独答复")
		r.running(name)
		close(r.llm.gate(name))
		assert.Contains(t, r.asideOf(text, "none").Answer, "单独答复")
		close(r.llm.gate(busy))
		close(r.llm.gate(main))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
		assert.Equal(t, 1, r.seen(busy))
		assert.Equal(t, 1, r.seen(main))
		assert.NotContains(t, r.returned(), text)
	})

	// 主任务正好在这一刻结束：不论旁边答完还是转给主任务，都不退回、不丢
	t.Run("与主任务结束同时发出", func(t *testing.T) {
		for range 8 {
			main := r.owner()
			r.running(main)
			close(r.llm.gate(main))
			text, name := r.aside("行")
			close(r.llm.gate(name))
			r.running(name)
			r.idle()
			assert.NotContains(t, r.returned(), text)
		}
	})
}
