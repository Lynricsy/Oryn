package threads

import (
	"encoding/json"
	"slices"
	"strings"
)

// 自动消息的插话不打断提问。Core 把经 RPC 来的插话一律当作主人的话：正在等主人回答的提问（ask）、以及插话被读到之前才
// 问出的提问都会被取消。所以协调者、别的线程、系统发来的插话只在不会碰到提问时才直接写成插话（Live.CutInSafe），其余先
// 按 follow-up 交给 Core 排着（照常落库、显示在排队区、不会丢），等下一批没有提问的工具调用开始执行、或提问答完之后再提升
// 为插话；一直没等到就在回合结束时按次序执行。主人自己的插话不受影响。

// cutInText 取消息帧的正文，与 Core 排队区的 text 比对用。
func cutInText(frame []byte) string {
	var f struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(frame, &f)
	return strings.TrimSpace(f.Message)
}

// cutInLocked 在不会打断提问时把先排着的自动消息依次提升为插话。还没出现在排队区里的留到下一次 queue_update。
// 调用方持有 t.mu。
func (s *Service) cutInLocked(t *thread) {
	if len(t.cutIns) == 0 || !t.live.CutInSafe() {
		return
	}
	var q struct {
		FollowUp []coreQueued `json:"followUp"`
	}
	if json.Unmarshal(t.live.Queue, &q) != nil {
		return
	}
	for _, e := range q.FollowUp {
		if i := slices.Index(t.cutIns, strings.TrimSpace(e.Text)); i >= 0 {
			t.cutIns = slices.Delete(t.cutIns, i, i+1)
			s.promoteLocked(t, e.Text)
		}
	}
}
