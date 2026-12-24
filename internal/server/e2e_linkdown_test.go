package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// lateLinkDown 断开 orb 的连接，并让这次断开等新连接的 agent 流就绪之后才被处理。
func lateLinkDown(t *testing.T, s *stack, orbID, threadID string) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.srv.Orbs.HookLinkDown(func(id string) {
		if id == orbID {
			once.Do(func() { close(held); <-release })
		}
	})
	t.Cleanup(func() { s.srv.Orbs.HookLinkDown(nil) })
	ws := s.dial()
	s.srv.Orbs.Kick(orbID, "test")
	<-held
	var ctl *link.Ctl
	require.Eventually(t, func() bool {
		var ok bool
		ctl, ok = s.srv.Orbs.Ctl(orbID)
		return ok
	}, 30*time.Second, 5*time.Millisecond, "没有重连")
	// 应答走新的 agent 流：orbd 在它之前已报过 ready
	got := make(chan struct{})
	require.NoError(t, s.srv.Threads.Command(context.Background(), threadID, json.RawMessage(`{"type":"get_state"}`), func(json.RawMessage) { close(got) }))
	select {
	case <-got:
	case <-time.After(30 * time.Second):
		t.Fatal("新连接上的 agent 流没有接上")
	}
	// 同一条 ctl 上的消息按序处理：这个调用有了应答，前面的 ready 已处理完
	_ = ctl.Call(context.Background(), "no.such.method", nil, nil)
	close(release)
	// 处理断开时会把 orb 推给页面
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "orb" })
}

// userTexts 是会话文件里依次出现的、带 mark 的用户消息。
func userTexts(t *testing.T, s *stack, threadID, mark string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Dir(s.cfg.DataDir), func(p string, _ os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".jsonl") || !strings.Contains(p, threadID) {
			return nil
		}
		b, _ := os.ReadFile(p)
		for line := range strings.Lines(string(b)) {
			var e struct {
				Message struct {
					Role    string
					Content json.RawMessage
				}
			}
			if json.Unmarshal([]byte(line), &e) != nil || e.Message.Role != "user" {
				continue
			}
			for _, w := range strings.FieldsFunc(string(e.Message.Content), func(r rune) bool { return strings.ContainsRune("\"{}[]:, \\\n", r) }) {
				if strings.HasPrefix(w, mark) {
					out = append(out, w)
				}
			}
		}
		return nil
	})
	return out
}

// 重连太快：旧连接的断开晚于新连接的 agent 就绪才处理。之后从页面连发的几条照常按序各执行一次。
func TestFullStackLateLinkDown(t *testing.T) {
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hello", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}, &created, 201)
	th := s.waitThread(created.Thread.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
	var want []string
	for round := range 3 { // 连续几次重连
		lateLinkDown(t, s, th.OrbID, th.ID)
		ws := s.dial()
		ws.send(map[string]any{"type": "sub", "threadId": th.ID})
		for i := range 4 {
			m := fmt.Sprintf("late-%d-%d", round, i)
			want = append(want, m)
			ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": m, "key": "key-" + th.ID + m, "frame": map[string]any{"type": "prompt", "message": m}})
		}
		require.Eventually(t, func() bool { return len(userTexts(t, s, th.ID, "late-")) >= len(want) }, 60*time.Second, 50*time.Millisecond, "消息没有送到 agent")
		s.waitThread(th.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
	}
	assert.Equal(t, want, userTexts(t, s, th.ID, "late-"))
}

// backlog 造出积压几条消息的四种情形，断言混在一起的页面消息、模板与派来的消息都按序各执行一次；restart 说明积压着时控制面
// 怎样重启。真实 Core 与 fakeomp 正忙时都会拒收没写明排在后面的 prompt。
func backlog(t *testing.T, s *stack, th threadView, template bool, restart string) {
	pause := func(mode apigen.PauseMode, state apigen.OrbState) {
		// 上一种情形的几条可能在 orb 还没报完唤醒时就执行完了
		s.waitOrb(th.OrbID, func(o apigen.Orb) bool { return o.State == apigen.OrbStateReady }, "ready")
		s.rest("POST", "/api/v1/orbs/"+th.OrbID+"/pause", apigen.OrbPauseRequest{Mode: mode}, nil, 202)
		s.waitOrb(th.OrbID, func(o apigen.Orb) bool { return o.State == state }, string(state))
	}
	var want []string
	refused := 0 // 明确退回的条数：给了失败应答，没有执行
	for _, c := range []struct {
		name string
		make func()
	}{
		{"late", func() { lateLinkDown(t, s, th.OrbID, th.ID) }},
		{"drop", func() { s.srv.Orbs.Kick(th.OrbID, "test") }},
		{"freeze", func() { pause(apigen.Freeze, apigen.OrbStateFrozen) }},
		{"stop", func() { pause(apigen.Stop, apigen.OrbStateStopped) }},
	} {
		c.make()
		replies := make(chan string, 8)
		for i := range 5 {
			m := fmt.Sprintf("back-%s%d", c.name, i+1)
			want = append(want, m)
			if i == 2 { // 协调者或别的 agent 派来的：不等应答，由控制面保证送达
				_, err := s.srv.Threads.Deliver(context.Background(), th.ID, threads.AutoMessage{Text: m, Steer: true, InOrder: true}, nil)
				require.NoError(t, err)
				continue
			}
			text := m
			if i == 1 && template {
				text = "/tmpl " + strings.TrimPrefix(m, "back-")
			}
			frame, err := json.Marshal(map[string]string{"type": "prompt", "message": text})
			require.NoError(t, err)
			require.NoError(t, s.srv.Threads.CommandKeyed(context.Background(), th.ID, "key-"+th.ID+m, frame, func(b json.RawMessage) { replies <- m + " " + string(b) }))
		}
		switch restart {
		case "正常关停":
			s.restart()
		case "突然被杀":
			s.kill()
		default:
			require.Eventually(t, func() bool { return len(replies) == 4 }, 60*time.Second, 50*time.Millisecond, "等不到应答")
		}
		// 连接刚断开、控制面还没收尾的几毫秒里发的会当场拒收（ptd_01MAMQM2AHBS2MGZV02JZSC1KV）：发送方收到了失败应答才算
		// 明确退回，单独报出来，其余几条仍要按序各执行一次。
		settle := func() bool {
			for len(replies) > 0 {
				if got := <-replies; !strings.Contains(got, `"success":true`) {
					m, _, _ := strings.Cut(got, " ")
					want = slices.DeleteFunc(want, func(w string) bool { return w == m })
					refused++
					t.Errorf("明确退回，没有执行：%s", got)
				}
			}
			return len(userTexts(t, s, th.ID, "back-")) >= len(want)
		}
		assert.Eventually(t, settle, 60*time.Second, 50*time.Millisecond, "%s：有消息没执行，也没有退回", c.name)
		s.waitThread(th.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
		assert.Equal(t, want, userTexts(t, s, th.ID, "back-"), c.name)
		assert.Empty(t, copies(t, s, th.ID), "%s：还给主人的", c.name)
		if t.Failed() {
			logSends(t, s, th.ID)
			t.Fatalf("明确退回 %d 条，还给主人的 %v", refused, copies(t, s, th.ID))
		}
	}
}

// kill 模拟控制面突然被杀：连接先全断，库停在那一刻（之后的收尾都不算数）。
func (s *stack) kill() {
	s.t.Helper()
	snap := filepath.Join(s.t.TempDir(), "killed.db")
	s.http.Listener.(*connListener).drop()
	_, err := s.srv.Store.DB.Exec(`VACUUM INTO ?`, snap)
	require.NoError(s.t, err)
	s.restartWith(func() {
		db := filepath.Join(s.cfg.DataDir, store.FileName)
		for _, f := range []string{db, db + "-wal", db + "-shm"} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				require.NoError(s.t, err)
			}
		}
		require.NoError(s.t, os.Rename(snap, db))
	})
}

// logSends 记下线程各条消息停在哪一步。
func logSends(t *testing.T, s *stack, threadID string) {
	rows, err := s.srv.Store.DB.Query(`SELECT key, state, origin, stopped, COALESCE(CAST(frame AS TEXT), '') FROM thread_sends WHERE thread_id = ? ORDER BY seq`, threadID)
	if err != nil {
		t.Logf("读取消息失败：%v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var key, state, origin, stopped, frame string
		if err := rows.Scan(&key, &state, &origin, &stopped, &frame); err == nil {
			t.Logf("消息 %s：%s 来自 %s 停过 %s %s", key, state, origin, stopped, frame)
		}
	}
}

func TestFullStackBacklog(t *testing.T) {
	for _, restart := range []string{"不重启", "正常关停", "突然被杀"} {
		t.Run(restart, func(t *testing.T) {
			s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hello", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}, &created, 201)
			backlog(t, s, s.waitThread(created.Thread.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" }), false, restart)
		})
	}
}

func TestE2EBacklogRealOmp(t *testing.T) {
	for _, restart := range []string{"不重启", "正常关停", "突然被杀"} {
		t.Run(restart, func(t *testing.T) {
			r := newResendRig(t)
			wrap := filepath.Join(t.TempDir(), "omp")
			require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\nmkdir -p \"$HOME/.omp/agent/prompts\"\nprintf 'back-%s' '$ARGUMENTS' > \"$HOME/.omp/agent/prompts/tmpl.md\"\nexec '"+os.Getenv("ORYN_AGENT_BIN")+"' \"$@\"\n"), 0o755))
			t.Setenv("ORYN_AGENT_BIN", wrap)
			r.create()
			r.idle(r.id)
			backlog(t, r.stack, r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" }), true, restart)
		})
	}
}
