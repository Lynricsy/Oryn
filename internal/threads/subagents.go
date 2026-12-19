package threads

import (
	"cmp"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 侧栏的子代理（Thread.subagents）：线程里尚未结束的子 agent（含后台派发的），按首次出现排序，带各自最新一步的意图。
// 来源是实时的 subagent_lifecycle / subagent_progress 帧，与 Core（rpc-subagents.ts）的登记规则一致：lifecycle
// started 加入（复活即再次 started），终态（completed / failed / aborted）移出；Core 只对在册的子 agent 推 progress，
// 所以 progress 帧也可以补上漏掉 started 的（丢帧重连之后）。agent 进程结束或丢帧时随 Live.Reset 清空。
// 只在内存中维护，变化时随 index.patch 推送。

// rosterSlot 是一个尚未结束的子 agent 在侧栏要显示的字段。
type rosterSlot struct {
	seq int // 首次出现的顺序
	rosterEntry
}

// rosterEntry 是可比较的显示字段：内容没变时不推送。
type rosterEntry struct {
	id, agent, description, status, intent, parent string
}

// noteSubagent 按一条子 agent 帧更新名册。lifecycle 为真表示 subagent_lifecycle 帧。
func (l *Live) noteSubagent(id string, lifecycle bool, p *subagentPayload) {
	if lifecycle {
		switch p.Status {
		case "started":
		case "completed", "failed", "aborted":
			delete(l.roster, id)
			return
		default:
			return
		}
	} else if terminalSubagentStatus(p.Progress.Status) {
		delete(l.roster, id)
		return
	}
	r := l.roster[id]
	if r == nil {
		r = &rosterSlot{seq: l.seq, rosterEntry: rosterEntry{id: id, status: "running"}}
		l.roster[id] = r
	}
	if v := cmp.Or(p.Agent, p.Progress.Agent); v != "" {
		r.agent = v
	}
	if v := cmp.Or(p.Description, p.Progress.Description); v != "" {
		r.description = v
	}
	if p.ParentSubagentID != "" {
		r.parent = p.ParentSubagentID
	}
	if lifecycle {
		// 复活：新的一次运行，上一次的意图不再是「最新一步」
		r.status, r.intent = "running", ""
		return
	}
	if p.Progress.Status == "pending" {
		r.status = "pending"
	} else {
		r.status = "running"
	}
	if v := cmp.Or(p.Progress.CurrentToolIntent, p.Progress.LastIntent); v != "" {
		r.intent = clipActivity(v)
	}
}

func terminalSubagentStatus(s string) bool {
	return s == "completed" || s == "failed" || s == "aborted"
}

// Roster 按首次出现顺序返回尚未结束的子 agent。
func (l *Live) Roster() []rosterEntry {
	if len(l.roster) == 0 {
		return nil
	}
	slots := make([]*rosterSlot, 0, len(l.roster))
	for _, r := range l.roster {
		slots = append(slots, r)
	}
	slices.SortFunc(slots, func(a, b *rosterSlot) int { return a.seq - b.seq })
	out := make([]rosterEntry, len(slots))
	for i, r := range slots {
		out[i] = r.rosterEntry
	}
	return out
}

// syncSubagentsLocked 把线程实时缓冲里的名册同步到摘要用的副本，返回是否有变化（有变化时调用方推送 index.patch）。
// 调用方持有 t.mu。
func (s *Service) syncSubagentsLocked(t *thread) bool {
	next := t.live.Roster()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(s.subagents[t.id], next) {
		return false
	}
	if next == nil {
		delete(s.subagents, t.id)
	} else {
		s.subagents[t.id] = next
	}
	return true
}

// subagentsAPI 返回线程摘要的 subagents（没有时 nil，API 中省略）。
func (s *Service) subagentsAPI(id string) []apigen.ThreadSubagent {
	s.mu.Lock()
	list := s.subagents[id]
	s.mu.Unlock()
	if len(list) == 0 {
		return nil
	}
	out := make([]apigen.ThreadSubagent, len(list))
	for i, e := range list {
		out[i] = apigen.ThreadSubagent{
			ID:               e.id,
			Agent:            e.agent,
			Status:           apigen.ThreadSubagentStatus(e.status),
			Description:      optStr(e.description),
			Intent:           optStr(e.intent),
			ParentSubagentID: optStr(e.parent),
		}
	}
	return out
}

func optStr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
