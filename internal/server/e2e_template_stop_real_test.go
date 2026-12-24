package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 提示词模板展开后与主人输入的不同（真实 omp）：正常执行、跑到一半停止的不还给主人；还在转码图片时停止、期间又有别的消息的，要么
// 模型读到了，要么原文还在输入框上方；停止后立刻重启控制面也一样。没有钉住的 omp 时跳过（CI 没有）。
func TestE2ETemplateStopRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	wrap := filepath.Join(t.TempDir(), "omp-tpl")
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\nmkdir -p \"$HOME/.omp/agent/prompts\"\nprintf 'EXPANDED %s END' '$ARGUMENTS' > \"$HOME/.omp/agent/prompts/tpl.md\"\nexec '"+omp+"' \"$@\"\n"), 0o755))
	r := newSteerRig(t, "main", wrap)
	close(r.llm.gate("main"))
	red := swatchOf("red", 2400)
	idle := func() {
		t.Helper()
		r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
	}
	// 模型最近一次请求里含 text 的消息数
	reads := func(text string) (n int) {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		for _, m := range r.llm.last["main"] {
			n += strings.Count(m.text, text)
		}
		return n
	}
	kept := func(text string) (n int) {
		for _, c := range copies(t, r.stack, r.id) {
			if strings.Contains(c, text) {
				n++
			}
		}
		return n
	}
	send := func(key, text string, files ...string) <-chan json.RawMessage {
		b, _ := json.Marshal(map[string]any{"type": "prompt", "message": text, "streamingBehavior": "steer", "orynAttachments": files})
		ch := make(chan json.RawMessage, 1)
		require.NoError(t, r.srv.Threads.CommandKeyed(context.Background(), r.id, key, b, func(b json.RawMessage) { ch <- b }))
		return ch
	}
	stop := func() {
		if m := r.abortFrame(); m != nil {
			res := r.cmd(m)
			ended := res["code"] == threads.CodeTurnEnded || res["code"] == threads.CodeTurnChanged
			require.True(t, res["success"] == true || ended, "%v", res)
		}
	}
	idle()

	for i := range 5 {
		arg := fmt.Sprintf("PAUSE7%d", i)
		shot := r.upload(arg+".png", r.id, red).ID
		ack := send(fmt.Sprintf("tpl-run-%d", i), "/tpl "+arg, shot)
		require.Eventually(t, func() bool { return reads("EXPANDED "+arg) == 1 }, 60*time.Second, 5*time.Millisecond, "模板没有执行")
		<-ack
		if i%2 == 0 {
			stop()
		}
		close(r.llm.gate("main/" + arg))
		idle()
		assert.Zero(t, kept("/tpl "+arg), "执行过的不该再还给主人")
	}

	n := 0
	for _, tc := range []struct {
		name, prefix, seen string
		restart            bool
	}{
		{"模板", "/tpl ", "EXPANDED ", false},
		{"模板、停止后立刻重启控制面", "/tpl ", "EXPANDED ", true},
		{"普通正文、停止后立刻重启控制面", "plain ", "plain ", true},
	} {
		lost, back, read, both := 0, 0, 0, 0
		delays := []time.Duration{0, 3, 5, 7, 9, 11, 13, 20, 40, 100}
		for i, d := range delays {
			n++
			arg, other, probe := fmt.Sprintf("VOID%d-", n), fmt.Sprintf("OTHER%d-", n), fmt.Sprintf("PROBE%d-", n)
			shot := r.upload(arg+".png", r.id, red).ID
			ack := send(fmt.Sprintf("tpl-void-%d", n), tc.prefix+arg, shot)
			time.Sleep(d * time.Millisecond)
			if tc.restart {
				if m := r.abortFrame(); m != nil {
					b, _ := json.Marshal(m)
					err := r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) {})
					var e *threads.Error
					if !errors.As(err, &e) || e.Code != threads.CodeTurnEnded { // 恰好在这一瞬间答完了
						require.NoError(t, err)
					}
				}
				r.restart()
			} else {
				stop()
				<-ack
			}
			<-send(fmt.Sprintf("tpl-other-%d", n), other)
			idle()
			noOpen(t, r.stack, r.id)
			<-send(fmt.Sprintf("tpl-probe-%d", n), probe) // 之后的一轮带着全部历史：读没读到看它
			require.Eventually(t, func() bool { return reads(probe) == 1 }, 60*time.Second, 5*time.Millisecond)
			idle()
			got, k := reads(tc.seen+arg), kept(tc.prefix+arg)
			t.Logf("%s 第 %d 遍 停止 +%dms：模型读到 %d，还给主人 %d", tc.name, i, d, got, k)
			assert.LessOrEqual(t, got, 1, "不能执行两次")
			assert.LessOrEqual(t, k, 1)
			assert.Equal(t, 1, reads(other), "别的消息恰好送达一次")
			switch {
			case got == 0 && k == 0:
				lost++
			case got > 0 && k > 0:
				both++
			case k > 0:
				back++
			default:
				read++
			}
		}
		t.Logf("%s %d 遍：丢 %d，只还给主人 %d，只被读到 %d，两样都有（无法确认）%d", tc.name, len(delays), lost, back, read, both)
		assert.Zero(t, lost, "不能默默丢掉")
	}
}
