package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 网页在 agent 工作时发的消息一律是引导（`steer` 帧，不带 orynAside），旁问只有 `/btw`；在真实的控制面、orbd 与钉住的 omp 上验证。

func (r *stopRig) turn() string {
	r.t.Helper()
	turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
	require.NoError(r.t, err)
	require.NotNil(r.t, turn, "没有回合在跑")
	return turn.ID
}

func TestE2ESteerWhileWorkingRealOmp(t *testing.T) {
	r := newStopRig(t)

	t.Run("直接发：主任务这一轮就收到，只有一次", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		turn := r.turn()
		text, name := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "steer", "message": text}), `"success":true`)
		assert.Empty(t, r.asides(), "没有变成旁问")
		close(r.llm.gate(main))
		r.running(name)
		assert.Equal(t, turn, r.turn(), "还是同一轮")
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
	})

	t.Run("/btw：不打断主任务，也不进它的上下文", func(t *testing.T) {
		main := r.owner()
		r.running(main)
		turn := r.turn()
		text, name := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "btw", "question": text}), `"success":true`)
		r.running(name)
		close(r.llm.gate(name))
		time.Sleep(300 * time.Millisecond)
		assert.Equal(t, turn, r.turn())
		assert.Equal(t, 1, r.seen(main), "主任务还停在原来那次请求")
		close(r.llm.gate(main))
		r.idle()
		assert.Equal(t, 1, r.seen(name))
		next := r.owner()
		r.running(next)
		assert.NotContains(t, r.lastRequest(), text)
		close(r.llm.gate(next))
		r.idle()
	})

	// 手机上「停止，再发送」：网页还以为在工作时发的是引导，已经显示空闲时发的是普通消息
	stopThenSend := func(t *testing.T, typ string, stop func()) {
		main := r.owner()
		r.running(main)
		turn := r.turn()
		text, name := r.hold()
		stop()
		assert.Contains(t, r.keyed(map[string]any{"type": typ, "message": text}), `"success":true`)
		r.running(name)
		assert.NotEqual(t, turn, r.turn(), "是新的一轮，不是停掉的那一轮")
		close(r.llm.gate(name))
		r.idle()
		assert.Equal(t, 1, r.seen(name), "没有发两遍")
		assert.Equal(t, 1, r.seen(main), "停掉的那条没有再执行")
		assert.NotContains(t, r.returned(), text)
	}
	t.Run("停下以后再发", func(t *testing.T) {
		stopThenSend(t, "prompt", func() { r.ownerStop(); r.idle() })
	})
	t.Run("停止刚答复就发，网页还显示工作中", func(t *testing.T) {
		stopThenSend(t, "steer", r.ownerStop)
	})
	t.Run("停止还没答复就发", func(t *testing.T) {
		stopThenSend(t, "steer", func() {
			ctx := threads.WithConn(context.Background(), "conn")
			b, _ := json.Marshal(map[string]string{"type": "abort", "orynTurn": r.turn()})
			require.NoError(t, r.srv.Threads.Command(ctx, r.id, b, func(json.RawMessage) {}))
		})
	})
}
