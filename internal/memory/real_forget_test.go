package memory_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// forgetRun 用真实 omp 走「忘掉线程」：会话文件由 omp 写，控制面的那几步（受理、看到读到、同步条目）由这里照实做。
type forgetRun struct {
	*env
	t         *testing.T
	home, dir string
	gw        *httptest.Server
	broken    atomic.Bool   // 记忆服务不可用
	lines     int           // 已同步的行数
	shift     time.Duration // 环境时钟比控制面快多少
}

const forgetThread = "T-forget"

func newForgetRun(t *testing.T, e *env, shift time.Duration) *forgetRun {
	f := &forgetRun{env: e, t: t, home: t.TempDir(), dir: t.TempDir(), shift: shift}
	require.NoError(t, e.st.Q.CreateThread(context.Background(), db.CreateThreadParams{ID: forgetThread, Kind: "work", ProjectID: new("prj_a"), Title: "x",
		TitleSource: "auto", State: "idle", SessionDir: "x", ShortCode: new("x"), CreatedAt: 1, UpdatedAt: 1, StateChangedAt: 1}))
	p := "prj_a"
	f.gw = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.broken.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		memory.NewGateway(f.svc).ServeHTTP(w, r.WithContext(memory.WithCaller(r.Context(), memory.Caller{OrbID: "o", ThreadID: forgetThread, ProjectID: &p})))
	}))
	t.Cleanup(f.gw.Close)
	return f
}

func (f *forgetRun) file() string {
	var out string
	_ = filepath.WalkDir(filepath.Join(f.home, ".omp"), func(p string, d os.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".jsonl") && strings.Contains(p, "sessions") {
			out = p
		}
		return nil
	})
	require.NotEmpty(f.t, out, "找不到会话文件")
	return out
}

// sync 把会话文件里还没同步的行写进 entries；key 非空时，其中的主人消息按「读到了 key 这条」记下。
func (f *forgetRun) sync(key string) {
	raw, err := os.ReadFile(f.file())
	require.NoError(f.t, err)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 16<<20)
	for n := 0; sc.Scan(); n++ {
		if n < f.lines {
			continue
		}
		f.lines++
		line := bytes.Clone(sc.Bytes())
		var h struct {
			Type, ID, Timestamp string
			Message             struct {
				Role      string
				Timestamp int64
			}
		}
		if json.Unmarshal(line, &h) != nil || h.ID == "" {
			continue
		}
		if key != "" && h.Message.Role == "user" {
			require.NoError(f.t, f.st.Q.OpenMemoryCuts(context.Background(), db.OpenMemoryCutsParams{ThreadID: forgetThread, Key: key, MsgAt: h.Message.Timestamp}))
			_, err := f.st.DB.Exec(`UPDATE thread_sends SET state = 'done' WHERE thread_id = ? AND key = ?`, forgetThread, key)
			require.NoError(f.t, err)
		}
		at, _ := time.Parse(time.RFC3339, h.Timestamp)
		ts := at.UnixMilli()
		_, err := f.st.Q.UpsertEntry(context.Background(), db.UpsertEntryParams{ThreadID: forgetThread, File: "s.jsonl", EntryID: h.ID, Type: h.Type, Ts: &ts, Payload: line})
		require.NoError(f.t, err)
	}
}

// skew 把会话里现有条目的时间推后，等于环境的时钟当时偏快。
func (f *forgetRun) skew() {
	if f.shift == 0 {
		return
	}
	raw, err := os.ReadFile(f.file())
	require.NoError(f.t, err)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m map[string]any
		require.NoError(f.t, json.Unmarshal([]byte(l), &m))
		if at, err := time.Parse(time.RFC3339, fmt.Sprint(m["timestamp"])); err == nil && m["type"] == "message" {
			m["timestamp"] = at.Add(f.shift).UTC().Format("2006-01-02T15:04:05.000Z")
		}
		b, _ := json.Marshal(m)
		out = append(out, string(b))
	}
	require.NoError(f.t, os.WriteFile(f.file(), []byte(strings.Join(out, "\n")+"\n"), 0o600))
}

// say 跑一个回合；live 为真时控制面在线，一边跑一边同步条目，key 见 sync。
func (f *forgetRun) say(live bool, key, fact, prompt string, more ...string) {
	if key != "" { // 控制面先受理，omp 才读得到
		_, err := f.st.DB.Exec(`INSERT INTO thread_sends (thread_id, key, rev, state, created_at) VALUES (?, ?, 0, 'accepted', 1)`, forgetThread, key)
		require.NoError(f.t, err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for live && len(more) > 0 {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				f.sync(key)
			}
		}
	}()
	runOmpIn(f.t, f.home, f.dir, f.gw, "prj_a", fact, prompt, more...)
	close(stop)
	<-done
	if live {
		f.sync(key)
	}
}

// story：旧对话与旧事实写成功；断线时又说了几句，会话没同步、事实没发出；忘掉；再说新的。check 核对只留下新内容。
func (f *forgetRun) story(check func(stage string, want, never []string)) {
	f.say(true, "", "OLDFACT 旧事实。", "OLDSAID 旧对话。")
	check("忘掉之前", []string{"OLDFACT", "OLDSAID"}, nil)
	f.broken.Store(true)
	f.say(false, "", "LATEFACT 断线时的事实。", "LATESAID 断线时的话。", "-c")
	f.broken.Store(false)
	f.skew()
	_, err := f.svc.ForgetThread(context.Background(), forgetThread)
	require.NoError(f.t, err)
	old := []string{"OLDFACT", "OLDSAID", "LATEFACT", "LATESAID", "GAPFACT", "GAPSAID"}
	f.say(true, "", "GAPFACT 忘掉之后、新消息之前的事实。", "[Oryn auto-resume · automatic] GAPSAID", "-c")
	check("只有系统通知", nil, old)
	f.say(true, "NEW1", "NEW1FACT 新事实。", "NEW1SAID 新对话。", "-c")
	check("第 1 条新消息", []string{"NEW1SAID"}, old)
	// 断过线之后，Core 可能到下一轮才补发上一轮的事实
	f.say(true, "NEW2", "NEW2FACT 新事实。", "NEW2SAID 新对话。", "-c")
	check("第 2 条新消息", []string{"NEW1FACT", "NEW2SAID"}, old)
}

// 真实 omp 加假 Hindsight：只看网关转发了什么。
func TestRealForgetForwards(t *testing.T) {
	if os.Getenv("ORYN_REAL_OMP") == "" {
		t.Skip("需要真实 omp（ORYN_REAL_OMP）")
	}
	for _, shift := range []time.Duration{0, 10 * time.Minute, -10 * time.Minute} {
		t.Run(shift.String(), func(t *testing.T) {
			g := newGWEnv(t)
			g.project(t, "prj_a", "a")
			f := newForgetRun(t, g.env, shift)
			f.story(func(stage string, want, never []string) {
				var sent strings.Builder
				for _, c := range g.f.take() {
					if strings.HasSuffix(c.path, "/memories") {
						b, _ := json.Marshal(c.body["items"])
						sent.Write(b)
					}
				}
				if want == nil {
					assert.Empty(t, sent.String(), stage)
				}
				for _, w := range want {
					assert.True(t, strings.Contains(sent.String(), w), stage+" 缺 "+w)
				}
				for _, w := range never {
					assert.False(t, strings.Contains(sent.String(), w), stage+" 带出了 "+w)
				}
			})
		})
	}
}
