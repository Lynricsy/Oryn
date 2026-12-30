package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 进程启动次数独立于 agent.status：重连时收到上次的 exited 不等于又启动了一次。
func TestE2EArchivedFirst(t *testing.T) {
	for _, stage := range []string{"重试耗尽后显式唤醒", "重试耗尽后取消归档", "仍在重试", "耗尽后未归档重启再离线归档"} {
		t.Run(stage, func(t *testing.T) {
			s := newStack(t, m9Idle)
			dir := t.TempDir()
			wrap := filepath.Join(dir, "omp")
			require.NoError(t, os.WriteFile(wrap, fmt.Appendf(nil, `#!/bin/sh
case "$*" in *--mode*)
	echo x >> '%[1]s/starts'
	if [ ! -f '%[1]s/available' ]; then export FAKEOMP_MISSING_MODEL=unavailable; fi
esac
exec '%[2]s' "$@"
`, dir, filepath.Join(binDir, "fakeomp")), 0o755))
			t.Setenv("ORYN_AGENT_BIN", wrap)
			starts := func() int {
				b, _ := os.ReadFile(filepath.Join(dir, "starts"))
				return strings.Count(string(b), "\n")
			}
			ctx := t.Context()
			th, err := s.srv.Threads.Create(ctx, threads.CreateParams{Provider: "local", Prompt: "obsolete-job", Tag: "rep_archive", Model: &apigen.ModelRef{Provider: "fake", ID: "unavailable"}})
			require.NoError(t, err)
			id := th.ID
			path := "/api/v1/threads/" + id
			exhausted := stage != "仍在重试"
			v := s.waitThread(id, 40*time.Second, func(v threadView) bool {
				if exhausted {
					return v.State == "error" && v.Error != nil && strings.Contains(v.Error.Reason, "Model not found")
				}
				return starts() >= 2 // 发生过初始化失败，监督器仍在重试
			})
			require.Empty(t, s.userTexts(id))
			offline := stage == "耗尽后未归档重启再离线归档"
			var pid int
			if offline {
				pid = procOf(t, s, v.OrbID, filepath.Join(binDir, "orbd"))
				require.NoError(t, syscall.Kill(pid, syscall.SIGSTOP))
				defer func() {
					if pid != 0 {
						_ = syscall.Kill(pid, syscall.SIGCONT)
					}
				}()
				waitStopped(t, pid)
				s.restart()
				_, up := s.srv.Orbs.Ctl(v.OrbID)
				require.False(t, up)
			}
			s.rest("PATCH", path, map[string]bool{"archived": true}, nil, 200)
			waitLink := func() {
				require.Eventually(t, func() bool { _, ok := s.srv.Orbs.Ctl(v.OrbID); return ok }, 30*time.Second, 20*time.Millisecond)
				s.waitOrbState(v.OrbID, "ready", 30*time.Second)
			}
			reconnect := func() {
				s.restart()
				waitLink()
			}
			if offline {
				d, err := s.srv.Threads.GetComposerDraft(ctx, id)
				require.NoError(t, err)
				assert.Len(t, d.Conflicts, 1, "还没重连就该退回，不能靠重报 exited")
			} else {
				reconnect()
				if exhausted {
					assert.Equal(t, 4, starts())
				}
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "available"), nil, 0o600))
			if offline {
				require.NoError(t, syscall.Kill(pid, syscall.SIGCONT))
				pid = 0
				waitLink()
			} else {
				reconnect()
			}
			if exhausted {
				assert.Equal(t, 4, starts())
			}
			if stage == "重试耗尽后显式唤醒" {
				s.rest("POST", path+"/wake", nil, nil, 202)
			}
			if !offline && stage != "重试耗尽后取消归档" {
				require.Eventually(t, func() bool {
					var ready bool
					err := s.srv.Threads.Subscribe(ctx, id, func(snap threads.Snapshot) {
						ready = snap.Agent.Status == apigen.AgentStatusReady
					})
					return err == nil && ready
				}, 20*time.Second, 20*time.Millisecond, "恢复模型后要等到 agent 真正就绪")
			}
			assert.Empty(t, s.userTexts(id))
			// 用后到的消息作为屏障：只有它已执行，才能排除首条还在路上。
			s.rest("PATCH", path, map[string]bool{"archived": false}, nil, 200)
			reconnect()
			require.NoError(t, s.srv.Threads.CommandKeyed(ctx, id, "after-archive", []byte(`{"type":"prompt","message":"new-job"}`), nil))
			require.Eventually(t, func() bool { return strings.Contains(strings.Join(s.userTexts(id), ""), "new-job") }, 20*time.Second, 20*time.Millisecond)
			s.idle(id)
			assert.Equal(t, []string{"new-job"}, s.userTexts(id))
			d, err := s.srv.Threads.GetComposerDraft(ctx, id)
			require.NoError(t, err)
			require.Len(t, d.Conflicts, 1)
			assert.True(t, d.Conflicts[0].Auto())
			assert.Equal(t, "obsolete-job", d.Conflicts[0].Text)
		})
	}
}

// fakeomp 正在读取启动脚本，尚未发 ready。只换 link，不重启控制面或 agent。
func TestE2EArchivedFirstStartingRelink(t *testing.T) {
	s := newStack(t, m9Idle)
	fifo := filepath.Join(t.TempDir(), "start-script")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	t.Setenv("FAKEOMP_SCRIPT", fifo)
	ctx := t.Context()
	th, err := s.srv.Threads.Create(ctx, threads.CreateParams{Provider: "local", Prompt: "continue-job"})
	require.NoError(t, err)
	var gate *os.File
	require.Eventually(t, func() bool {
		var err error
		gate, err = os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return err == nil
	}, 20*time.Second, 10*time.Millisecond)
	defer gate.Close()
	require.Eventually(t, func() bool {
		var status apigen.AgentStatus
		err := s.srv.Threads.Subscribe(ctx, th.ID, func(snap threads.Snapshot) { status = snap.Agent.Status })
		return err == nil && status == apigen.AgentStatusStarting
	}, 5*time.Second, 10*time.Millisecond)
	orb := *th.OrbID
	gen := s.srv.Orbs.LinkGen(orb)
	require.NoError(t, s.srv.Threads.Archive(ctx, th.ID))
	s.srv.Orbs.Kick(orb, "test")
	require.Eventually(t, func() bool {
		_, up := s.srv.Orbs.Ctl(orb)
		return up && s.srv.Orbs.LinkGen(orb) > gen
	}, 20*time.Second, 20*time.Millisecond)
	require.NoError(t, gate.Close())
	require.Contains(t, s.settledReply(th.ID), "continue-job")
	assert.Equal(t, []string{"continue-job"}, s.userTexts(th.ID))
	d, err := s.srv.Threads.GetComposerDraft(ctx, th.ID)
	require.NoError(t, err)
	assert.Empty(t, d.Conflicts)
}
