package server

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// killOrb 像断电一样同时杀掉 orbd 与 agent（都来不及上报）。
func (r *resendRig) killOrb() threadView {
	r.t.Helper()
	th := r.waitThread(r.id, 10*time.Second, func(v threadView) bool { return v.OrbID != "" })
	b, err := os.ReadFile(r.pid)
	require.NoError(r.t, err)
	omp, err := strconv.Atoi(strings.TrimSpace(string(b)))
	require.NoError(r.t, err)
	orbd := orbdPID(th.OrbID)
	require.NotZero(r.t, orbd)
	require.NoError(r.t, syscall.Kill(orbd, syscall.SIGKILL))
	_ = syscall.Kill(omp, syscall.SIGKILL)
	return th
}

// 环境在回合中途被强杀（单独，或连控制面一起重启）：很快重新拉起、自动续跑，做过的那步不重做；期间主人发的消息执行恰好一次。
func TestE2EOrbKilledMidTurnRealOmp(t *testing.T) {
	for _, c := range []struct {
		name           string
		restart, owner bool
	}{{"只有环境", false, false}, {"连控制面一起", true, false}, {"其间主人又发了一条", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			r := newResendRig(t)
			r.create()
			r.idle(r.id)
			r.send("prompt", "kill-first-key", "RUN-first")
			r.ranAndHeld("first")
			th := r.killOrb()
			at := time.Now()
			if c.restart {
				r.restart()
			}
			if c.owner {
				require.Eventually(t, func() bool { return !r.srv.Orbs.Connected(th.OrbID) }, 10*time.Second, 5*time.Millisecond)
				time.Sleep(time.Second) // 写进断开瞬间那条流里的，照旧以「无法确认」退回输入框
				r.send("prompt", "kill-later-key", "RUN-later")
				close(r.llm.gate("later"))
			}
			close(r.llm.gate("first"))
			want := "auto-resume"
			if c.owner {
				want = "RUN-later"
			}
			require.Eventually(t, func() bool { return len(userTexts(t, r.stack, r.id, want)) > 0 }, 90*time.Second, 50*time.Millisecond)
			t.Logf("强杀后 %.1f 秒接着执行", time.Since(at).Seconds())
			assert.Less(t, time.Since(at), 60*time.Second)
			r.idle(r.id)
			assert.Len(t, userTexts(t, r.stack, r.id, want), 1)
			assert.Equal(t, 1, r.count("first"), "做过的那步不重做")
			if c.owner {
				assert.Equal(t, 1, r.count("later"))
			}
		})
	}
}
