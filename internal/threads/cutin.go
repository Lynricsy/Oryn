package threads

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// 自动消息的插话不打断提问。Core 把经 RPC 来的插话一律当作主人的话：正在等主人回答的提问（ask）、以及插话被读到之前才
// 问出的提问都会被取消。所以协调者、别的线程、系统发来的插话只在不会碰到提问时才直接写成插话（Live.CutInSafe），其余先
// 按 follow-up 交给 Core 排着（照常落库、显示在排队区、不会丢），等一批没有提问的工具跑了一会儿之后再提升为插话；一直没
// 等到就在回合结束时按次序执行。Core 每批工具之后只读一条插话，所以一批也只给一条，多给的会留到下一条回复，照样打断提问。
// 主人自己的插话不受影响。

// cutIn 是一条先排在后面的自动插话；seen 为真表示它已经出现在 Core 的排队区里。
type cutIn struct {
	text string
	seen bool
}

// cutInText 取消息帧的正文，与 Core 排队区的 text 比对用。
func cutInText(frame []byte) string {
	var f struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(frame, &f)
	return strings.TrimSpace(f.Message)
}

// cutInReadyLocked 报告现在能不能写一条自动插话。流刚重连、还没同步时工具状态可能是旧的，不写。调用方持有 t.mu。
func (t *thread) cutInReadyLocked() bool {
	return !t.unsynced && t.cutInBatch != t.live.batch && t.live.CutInSafe(time.Now()) && len(t.coreQueue().Steering) == 0
}

// coreQueue 是 Core 最近推送的排队区。
func (t *thread) coreQueue() (q struct {
	Steering []coreQueued `json:"steering"`
	FollowUp []coreQueued `json:"followUp"`
}) {
	_ = json.Unmarshal(t.live.Queue, &q)
	return q
}

// noteCutInsLocked 按新的排队区更新 cutIns：出现过又不见了的已经执行或被撤回，不再管它。调用方持有 t.mu。
func (t *thread) noteCutInsLocked() {
	if len(t.cutIns) == 0 {
		return
	}
	queued := t.coreQueue().FollowUp
	t.cutIns = slices.DeleteFunc(t.cutIns, func(c cutIn) bool { return c.seen && !c.in(queued) })
	for i := range t.cutIns {
		t.cutIns[i].seen = t.cutIns[i].in(queued)
	}
}

func (c cutIn) in(queue []coreQueued) bool {
	return slices.ContainsFunc(queue, func(e coreQueued) bool { return strings.TrimSpace(e.Text) == c.text })
}

// cutInSoonLocked 等正在执行的工具跑够一会儿再试（cutInLocked）。调用方持有 t.mu。
func (s *Service) cutInSoonLocked(t *thread) {
	if len(t.cutIns) == 0 {
		return
	}
	s.go_(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(cutInSettle + 10*time.Millisecond):
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		s.cutInLocked(t)
	})
}

// cutInLocked 在不会打断提问时把最早的一条提升为插话。调用方持有 t.mu。
func (s *Service) cutInLocked(t *thread) {
	if len(t.cutIns) > 0 && t.agentReady() && t.cutInReadyLocked() {
		s.promoteCutInLocked(t)
	}
}

// promoteCutInLocked 把最早的一条先排在后面的自动插话提升为插话；还没出现在排队区里的留到下一次 queue_update。
// 调用方持有 t.mu。
func (s *Service) promoteCutInLocked(t *thread) {
	if len(t.cutIns) == 0 {
		return
	}
	for _, e := range t.coreQueue().FollowUp {
		if i := slices.IndexFunc(t.cutIns, func(c cutIn) bool { return c.text == strings.TrimSpace(e.Text) }); i >= 0 {
			t.cutIns = slices.Delete(t.cutIns, i, i+1)
			t.cutInBatch = t.live.batch
			s.promoteLocked(t, e.Text)
			return
		}
	}
}
