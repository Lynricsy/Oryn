package server

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 网页在 agent 工作时直接发的消息默认是旁问（`steer` 帧带 orynAside，由 r.aside 发出），要不要转给主任务由模型判断；`/btw` 从不转。
// 在真实的控制面、orbd 与钉住的 omp 上验证主人看得到的结果；卡片各种去处与重启见 e2e_aside_real_test.go。

func (r *stopRig) turn() string {
	r.t.Helper()
	turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
	require.NoError(r.t, err)
	require.NotNil(r.t, turn, "没有回合在跑")
	return turn.ID
}

func TestE2ESendWhileWorkingRealOmp(t *testing.T) {
	r := newStopRig(t)

	t.Run("提要求：主任务做到一半就收到，只有一次", func(t *testing.T) {
		main := r.owner()
		r.llm.mu.Lock()
		r.llm.calls = map[string][]map[string]any{main: {{"name": "bash", "arguments": `{"command":"echo half-way","i":"x"}`}}}
		r.llm.mu.Unlock()
		r.running(main)
		text, name := r.aside("<inject>HOLD-req1x 旧接口也留着</inject>好，已转告")
		r.running(name)
		assert.Equal(t, 1, r.seen(main), "没有打断主任务")
		close(r.llm.gate(name))
		time.Sleep(500 * time.Millisecond) // 等转过去的要求进主任务的队列
		close(r.llm.gate(main))
		r.running("req1x")
		assert.Contains(t, r.lastRequest(), "half-way", "接在主任务的工具结果后面")
		assert.Equal(t, 1, r.seen(main), "主任务没有先自己收尾")
		close(r.llm.gate("req1x"))
		r.asideOf(text, "sent")
		r.idle()
		assert.Equal(t, 1, r.seen("req1x"))
		assert.Equal(t, 1, r.seen(name))
	})

	t.Run("提问与 /btw：都不打断，也不进主任务的上下文", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		turn := r.turn()
		text, name := r.aside("因为快")
		r.running(name)
		close(r.llm.gate(name))
		assert.Contains(t, r.asideOf(text, "none").Answer, "因为快")
		btw, btwName := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "btw", "question": btw}), `"success":true`)
		r.running(btwName)
		close(r.llm.gate(btwName))
		time.Sleep(300 * time.Millisecond)
		assert.Equal(t, turn, r.turn())
		assert.Equal(t, 1, r.seen(main), "主任务还停在原来那次请求")
		close(r.llm.gate(main))
		r.idle()
		next := r.owner()
		r.running(next)
		last := r.lastRequest()
		assert.NotContains(t, last, text)
		assert.NotContains(t, last, btw)
		close(r.llm.gate(next))
		r.idle()
	})

	t.Run("没答完主任务就结束：原话交给主任务，只有一次", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("晚了")
		r.running(name)
		close(r.llm.gate(main))
		r.asideOf(text, "original")
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 2, r.seen(name), "旁问一次、主任务一次")
		assert.NotContains(t, r.returned(), text)
	})

	// 主人停下主任务前后发的：要么作为新的一轮执行一次，要么放回输入框，不能两样都有，也不能都没有
	settled := func(t *testing.T, main, text, name string, before int) {
		require.Eventually(t, func() bool {
			return slices.Contains(r.returned(), text) || r.seen(name) > before
		}, 30*time.Second, 20*time.Millisecond, "消息丢了")
		time.Sleep(300 * time.Millisecond)
		back := slices.Contains(r.returned(), text)
		ran := r.seen(name) - before
		t.Logf("放回输入框=%v，执行 %d 次", back, ran)
		if back {
			assert.Zero(t, ran)
		} else {
			assert.Equal(t, 1, ran)
		}
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 1, r.seen(main), "停掉的那条没有再执行")
	}
	t.Run("正在旁边回答时停止：放回输入框", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		text, name := r.aside("停")
		r.running(name)
		r.ownerStop()
		r.asideOf(text, "returned")
		settled(t, main, text, name, 1)
	})
	t.Run("停止刚答复就发", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		r.ownerStop()
		text, name := r.aside("好")
		settled(t, main, text, name, 0)
	})
	t.Run("停止还没答复就发", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		ctx := threads.WithConn(context.Background(), "conn")
		b, _ := json.Marshal(map[string]string{"type": "abort", "orynTurn": r.turn()})
		require.NoError(t, r.srv.Threads.Command(ctx, r.id, b, func(json.RawMessage) {}))
		text, name := r.aside("好")
		settled(t, main, text, name, 0)
	})
}
