package realtime

import (
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// AttentionEvery 是 attention.changed 的缺省节流间隔（M48）。
const AttentionEvery = time.Second

// attentionThrottle 是 attention.changed 的节流：距上次发送满一个间隔就立即发；否则在间隔满时补发一次（期间再多的
// 变化也只合并成这一次）。
type attentionThrottle struct {
	mu    sync.Mutex
	last  time.Time
	timer *time.Timer
}

// AttentionChanged 实现 coord.Service.OnAttentionChanged：跨 Bot 的「等你的」可能变了，广播无载荷的 attention.changed
// 给全部私有连接，节流 AttentionEvery（M48）。可在持线程锁时调用：只发送或起定时器。
func (h *Hub) AttentionChanged() {
	t := &h.attn
	t.mu.Lock()
	if t.timer != nil {
		t.mu.Unlock()
		return
	}
	now := time.Now()
	if wait := t.last.Add(h.AttentionEvery).Sub(now); wait > 0 {
		t.timer = time.AfterFunc(wait, h.attentionFire)
		t.mu.Unlock()
		return
	}
	t.last = now
	t.mu.Unlock()
	h.sendAttention()
}

// attentionFire 是节流间隔满时的补发。
func (h *Hub) attentionFire() {
	t := &h.attn
	t.mu.Lock()
	t.timer, t.last = nil, time.Now()
	t.mu.Unlock()
	h.sendAttention()
}

func (h *Hub) sendAttention() {
	h.toAll(apigen.WsServerAttentionChanged{Type: apigen.WsServerAttentionChangedTypeAttentionChanged})
}
