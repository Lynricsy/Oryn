package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// prompt 由主人发一条消息，不等它开始执行。
func (r *stopRig) prompt(frame map[string]any) {
	r.t.Helper()
	frame["type"], frame["streamingBehavior"] = "prompt", "followUp"
	b, _ := json.Marshal(frame)
	require.NoError(r.t, r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) {}))
}

// ownerStop 由主人停下当前回合，等 Core 答复。旧 Core 核对不了，照网页那样确认「仍然停止」。
func (r *stopRig) ownerStop() {
	r.t.Helper()
	ctx := threads.WithConn(context.Background(), "conn")
	turn, err := r.srv.Threads.RunningTurn(ctx, r.id)
	require.NoError(r.t, err)
	require.NotNil(r.t, turn, "没有可以停的回合")
	frame := map[string]string{"type": "abort", "orynTurn": turn.ID}
	if !turn.Verifiable {
		frame["orynForce"], _, err = r.srv.Threads.StopTicket(ctx, r.id, "conn", turn.ID)
		require.NoError(r.t, err)
	}
	b, _ := json.Marshal(frame)
	reply := make(chan json.RawMessage, 1)
	require.NoError(r.t, r.srv.Threads.Command(ctx, r.id, b, func(b json.RawMessage) { reply <- b }))
	select {
	case b := <-reply:
		require.Contains(r.t, string(b), `"success":true`)
	case <-time.After(20 * time.Second):
		r.t.Fatal("停止没有答复")
	}
}

// 消息还在准备（转码图片、先压缩上下文）时停下：没有回合开始过，线程回到空闲，再发一条照常执行。
func TestE2EStopWhilePreparingRealOmp(t *testing.T) {
	after := func(r *stopRig) {
		r.waitThread(r.id, 15*time.Second, func(v threadView) bool { return v.State == "idle" })
		r.idle()
		name := r.owner()
		r.running(name)
		assert.Equal(r.t, "working", r.threadRow(r.id).State, "正在回答时不能显示空闲")
		close(r.llm.gate(name))
		r.idle()
	}
	t.Run("转码图片", func(t *testing.T) {
		r := newStopRig(t)
		img := image.NewRGBA(image.Rect(0, 0, 1700, 1700)) // 噪点图约 8 MB，Core 缩小它要几百毫秒
		for i := range img.Pix {
			img.Pix[i] = byte(rand.UintN(256)) | byte(i%4/3*255)
		}
		var b bytes.Buffer
		require.NoError(t, png.Encode(&b, img))
		text, name := r.hold()
		r.prompt(map[string]any{"message": text, "images": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b.Bytes())}}})
		require.Eventually(t, func() bool { // Core 已经收下它，正在准备
			v, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
			return err == nil && v != nil
		}, 10*time.Second, time.Millisecond)
		time.Sleep(50 * time.Millisecond)
		r.ownerStop()
		r.llm.mu.Lock()
		assert.Zero(t, r.llm.seen[name], "停在准备阶段才算数")
		r.llm.mu.Unlock()
		after(r)
	})
	t.Run("压缩上下文", func(t *testing.T) {
		r := newStopRigWindow(t, 60000)
		pad := strings.Repeat("SIDE-HOLD lorem ipsum dolor sit amet ", 1200)
		compacting := func() bool { r.llm.mu.Lock(); defer r.llm.mu.Unlock(); return r.llm.side > 0 }
		for range 8 { // 前几条直接答完；放不下时 Core 先压缩，摘要请求停在模型端
			r.prompt(map[string]any{"message": pad})
			require.Eventually(t, func() bool { return compacting() || r.threadRow(r.id).State == "idle" && r.coreSettled() }, 60*time.Second, 10*time.Millisecond)
			if compacting() {
				break
			}
		}
		require.True(t, compacting(), "没有触发压缩")
		require.Equal(t, "working", r.threadRow(r.id).State)
		r.ownerStop()
		r.waitThread(r.id, 15*time.Second, func(v threadView) bool { return v.State == "idle" })
		r.idle()
	})
}
