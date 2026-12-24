package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 带图消息排着、模型还没读，agent 被中断：omp 把它写进了会话，下一个进程续上会话才交给模型。图在这前后打了码，原图不能随历史送出去：
// 续跑后的第一次请求、之后的每一次、再重启、换模型、切换分支、压缩都一样；会话文件和入库的条目里也不再有它。正文与无关图恰好一份。
func TestE2EWithheldInSessionRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	const before, during, after = "中断前打码", "中断期间打码", "重启后续跑前打码"
	for _, kind := range []string{"助手", "Space", "普通线程"} {
		for _, when := range []string{before, during, after} {
			t.Run(kind+"/"+when, func(t *testing.T) {
				work := kind == "普通线程"
				var r *steerRig
				frame := map[string]any{"type": "steer", "message": "look.", "orynKey": "look-key-0001"} // 网页发的都带键
				if work {
					r = newSteerRig(t, "main")
					frame["orynAttachments"] = []string{r.att["red"], r.att["green"]}
				} else {
					r = newCoordRig(t, omp, kind)
					for _, n := range []string{"red", "green"} {
						r.att[n] = r.uploadLibraryAs(r.id, n+".png", swatch(n))
					}
					frame["orynFiles"] = []string{r.att["red"], r.att["green"]}
				}
				frame["images"] = []any{image64("red", r.att["red"]), image64("green", r.att["green"])}
				got := r.cmd(frame)
				require.Equal(t, true, got["success"], "%v", got)

				r.interrupt(work, func() {
					if when == before {
						r.redact()
					}
				}, func() {
					if when == during {
						r.redact()
					}
				})
				if when == after {
					r.redact()
				}
				close(r.llm.gate("main"))
				say := func(text string) {
					t.Helper()
					var m map[string]any
					require.Eventually(t, func() bool { // 正停下来改会话时先等一等
						m = r.cmd(map[string]any{"type": "follow_up", "message": text})
						return m["success"] == true
					}, 60*time.Second, 200*time.Millisecond, "%v", m)
					require.Eventually(t, func() bool { return len(r.all(text)) > 0 }, 60*time.Second, 5*time.Millisecond, "模型没有收到 %s", text)
					r.idle(r.id)
					assert.Zero(t, r.llm.saw("red"), "%s 的请求带上了没有遮住的图", text)
					look := r.lookedAt()
					require.Len(t, look, 1, "%s：正文恰好一份", text)
					assert.Equal(t, []string{"green"}, look[0].images, text)
					assert.Contains(t, look[0].text, "[Oryn: ")
				}
				if work { // 普通线程的 agent 退出前没把它写进会话：整条放回输入框，之后的请求里都没有它
					for _, text := range []string{"first.", "second."} {
						require.Eventually(t, func() bool { return r.cmd(map[string]any{"type": "follow_up", "message": text})["success"] == true }, 60*time.Second, 200*time.Millisecond)
						require.Eventually(t, func() bool { return len(r.all(text)) > 0 }, 60*time.Second, 5*time.Millisecond, "模型没有收到 %s", text)
						r.idle(r.id)
						assert.Empty(t, r.lookedAt())
						assert.Zero(t, r.llm.saw("red"))
					}
					var d apigen.ComposerDraft
					if !assert.Eventually(t, func() bool {
						r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
						return len(d.Conflicts) > 0
					}, 30*time.Second, 200*time.Millisecond, "正文没有放回输入框") {
						t.Fatal(r.records(t))
					}
					require.Len(t, d.Conflicts, 1)
					assert.True(t, strings.HasPrefix(d.Conflicts[0].Text, "look."), d.Conflicts[0].Text)
					return
				}
				say("first.")
				say("second.")
				r.restart()
				say("third.")
				for where, images := range r.recorded(t) {
					assert.Equal(t, 1, images, "%s 里那条消息只剩无关的图", where)
				}
				ok := func(frame map[string]any) map[string]any {
					t.Helper()
					m := r.cmd(frame)
					require.Equal(t, true, m["success"], "%v", m)
					data, _ := m["data"].(map[string]any)
					return data
				}
				ok(map[string]any{"type": "set_model", "provider": "fake", "modelId": "fake-b"})
				say("switched.")
				// 回到那条消息（重新生成、回到这里编辑）时 Core 带回的正文与图，再切回原来的分支
				entry, leaf := r.entry("look."), r.entry("")
				data := ok(map[string]any{"type": "switch_leaf", "entryId": entry})
				assert.Len(t, data["editorImages"], 1, "带回的只有无关的图")
				assert.NotContains(t, data["editorText"], r.att["red"])
				ok(map[string]any{"type": "prompt", "message": "branched."})
				require.Eventually(t, func() bool { return len(r.all("branched.")) > 0 }, 60*time.Second, 5*time.Millisecond)
				r.idle(r.id)
				ok(map[string]any{"type": "switch_leaf", "entryId": leaf})
				say("returned.")
				for i := range 3 { // 太短的会话没有可压缩的
					say(fmt.Sprintf("FILLER%d %s", i, strings.Repeat("words to summarize later ", 4000)))
				}
				ok(map[string]any{"type": "compact"})
				ok(map[string]any{"type": "prompt", "message": "compacted."})
				require.Eventually(t, func() bool { return len(r.all("compacted.")) > 0 }, 60*time.Second, 5*time.Millisecond)
				r.idle(r.id)
				r.llm.mu.Lock()
				defer r.llm.mu.Unlock()
				assert.False(t, slices.ContainsFunc(r.llm.last["main"], func(m steerSeen) bool { return strings.Contains(m.text, "FILLER0") }), "没有真的压缩")
				assert.Zero(t, r.llm.hues["red"], "压缩、切换分支时的请求带上了没有遮住的图")
			})
		}
	}
}

func (l *steerLLM) saw(hue string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hues[hue]
}

// entry 是正文含 text 的主人消息的条目 id；text 为空时是最后一条回答的。
func (r *steerRig) entry(text string) (id string) {
	r.t.Helper()
	rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 100000})
	require.NoError(r.t, err)
	for _, e := range rows {
		role := map[bool]string{true: `"role":"assistant"`, false: `"role":"user"`}[text == ""]
		if strings.Contains(string(e.Payload), role) && strings.Contains(string(e.Payload), text) {
			id = e.EntryID
		}
	}
	require.NotEmpty(r.t, id)
	return id
}

func image64(hue, ref string) map[string]any {
	return map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(hue)), "orynRef": ref}
}

// lookedAt 是最近一次请求里正文为 look. 的消息。
func (r *steerRig) lookedAt() (out []steerSeen) {
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	for _, m := range r.llm.last["main"] {
		if strings.Contains(m.text, "look.") {
			out = append(out, m)
		}
	}
	return out
}

// interrupt 让 agent 正常收尾、再起来。普通线程：给 omp 发终止信号，orbd 重新拉起它；助手与 Space：协调宿主卡住到控制面断定它断线，
// 醒来后自己退出、再被拉起。before 在它还没收尾时调用，during 在收尾之后、新的起来之前。
func (r *steerRig) interrupt(work bool, before, during func()) {
	r.t.Helper()
	if work {
		bin := os.Getenv("ORYN_AGENT_BIN")
		require.NoError(r.t, os.WriteFile(bin+".hold", nil, 0o600))
		b, err := os.ReadFile(bin + ".pid")
		require.NoError(r.t, err)
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		require.NoError(r.t, err)
		require.NoError(r.t, syscall.Kill(pid, syscall.SIGSTOP))
		before()
		require.NoError(r.t, syscall.Kill(pid, syscall.SIGTERM))
		require.NoError(r.t, syscall.Kill(pid, syscall.SIGCONT))
		require.Eventually(r.t, func() bool { return syscall.Kill(pid, 0) != nil }, 90*time.Second, 10*time.Millisecond, "omp 没有退出")
		during()
		require.NoError(r.t, os.Remove(bin+".hold"))
		return
	}
	out, _ := exec.Command("pgrep", "-P", strconv.Itoa(os.Getpid()), "-f", "coordinator-host").Output()
	pids := strings.Fields(string(out))
	require.NotEmpty(r.t, pids, "没有找到宿主进程")
	host, err := r.srv.Store.Q.GetCoordinatorOrb(context.Background())
	require.NoError(r.t, err)
	signal := func(sig syscall.Signal) {
		for _, p := range pids {
			pid, _ := strconv.Atoi(p)
			_ = syscall.Kill(pid, sig)
		}
	}
	signal(syscall.SIGSTOP)
	before()
	require.Eventually(r.t, func() bool { return !r.srv.Orbs.Connected(host.ID) }, 60*time.Second, 20*time.Millisecond, "控制面没有断定宿主断线")
	during()
	signal(syscall.SIGCONT)
	require.Eventually(r.t, func() bool { return r.srv.Orbs.Connected(host.ID) }, 60*time.Second, 20*time.Millisecond, "宿主没有回来")
}

// recorded 是会话文件与入库条目里，正文为 look. 的消息各带几张图。
func (r *steerRig) recorded(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	add := func(where string, line []byte) {
		var e struct {
			Message struct {
				Role    string
				Content []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &e) != nil || e.Message.Role != "user" || !strings.Contains(string(line), "look.") {
			return
		}
		n := 0
		for _, c := range e.Message.Content {
			if c.Type == "image" {
				n++
			}
		}
		out[where] = n
	}
	require.NoError(t, filepath.WalkDir(r.cfg.Coordinator.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || filepath.Ext(p) != ".jsonl" || !strings.Contains(p, r.id) {
			return nil
		}
		b, err := os.ReadFile(p)
		for i, l := range strings.Split(string(b), "\n") {
			add(fmt.Sprintf("%s:%d", filepath.Base(p), i+1), []byte(l))
		}
		return err
	}))
	require.NotEmpty(t, out, "会话文件里没有找到那条消息")
	files := len(out)
	require.Eventually(t, func() bool {
		rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 100000})
		require.NoError(t, err)
		for _, e := range rows {
			add("入库条目 "+e.EntryID, e.Payload)
		}
		return len(out) > files
	}, 20*time.Second, 50*time.Millisecond, "那条消息没有入库")
	return out
}

// records 列出这条线程的消息记录：哪一份正文停在哪一步。
func (r *steerRig) records(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		"SELECT 'send', key, state, proc, sha, frame IS NOT NULL FROM thread_sends WHERE thread_id = ?",
		"SELECT 'image', key, outcome, proc, queue_id, taken FROM sent_images WHERE thread_id = ?",
		"SELECT 'recalled', key, send_key, proc, queue_id, 0 FROM recalled_messages WHERE thread_id = ?",
		"SELECT 'entry', type, seq, substr(CAST(payload AS TEXT), 1, 200), file, 0 FROM entries WHERE thread_id = ?",
	} {
		rows, err := r.srv.Store.DB.Query(q, r.id)
		if err != nil {
			fmt.Fprintln(&b, err)
			continue
		}
		for rows.Next() {
			var v [6]any
			require.NoError(t, rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5]))
			fmt.Fprintln(&b, v[:]...)
		}
		_ = rows.Close()
	}
	return b.String()
}
