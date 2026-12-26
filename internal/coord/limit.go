package coord

import (
	"math"
	"sync"
	"time"
)

// rule 是一条滑动窗口限额：window 内至多 n 次。
type rule struct {
	n      int
	window time.Duration
}

// 协调者的限额（每个对话）：失控保护，不是权限。
var (
	// spaceAbortRules 覆盖 Space 协调者的 abort_thread（键 `<对话>|abort_thread`），只计真正下发的。
	spaceAbortRules   = []rule{{5, time.Hour}}
	createThreadRules = []rule{{10, 10 * time.Minute}}
	sendMessageRules  = []rule{{60, 10 * time.Minute}}
	reportRules       = []rule{{120, time.Hour}}
	// threadReplyRules 覆盖工作线程给协调对话回话（键 `<线程>|reply|<对话>`，见 replies.go）。
	threadReplyRules = []rule{{10, 10 * time.Minute}}
	// setScheduleRules 覆盖协调者的 set_schedule（四种 action）与 orb 内的 schedule.put / delete / enable（契约 C6.2）。
	setScheduleRules = []rule{{10, 10 * time.Minute}, {40, 24 * time.Hour}}
	// askOwnerRules 覆盖 Space 协调者的 ask_owner（键 `<对话>|ask`）：同时待答的上限之外，再防反复提问又撤回。
	askOwnerRules = []rule{{10, 10 * time.Minute}, {40, 24 * time.Hour}}
	// notifyOwnerRules 覆盖 Space 协调者的 notify_owner（键 `<对话>|notify`）：每条都会让主人的手机响一次。数值写在工具说明里。
	notifyOwnerRules = []rule{{3, 30 * time.Minute}, {12, 24 * time.Hour}}
	// searchRules 覆盖 Space 协调者的 search_history（键 `<对话>|search`）：也压低靠大量查询试探被遮内容的速度。
	searchRules = []rule{{30, 10 * time.Minute}, {300, 24 * time.Hour}}
	// mutateRules 覆盖全局助手 M19 新增的写类工具与确认卡请求（键 `<对话>|mutate`，合计计数）。
	mutateRules = []rule{{30, 10 * time.Minute}, {200, 24 * time.Hour}}
	// fileRules 覆盖线程文件与项目 Agent 配置工具（键 `<对话>|file`）。
	fileRules = []rule{{120, 10 * time.Minute}}
	// spaceWakeRules 限制 Space 协调者看线程产出时唤醒 orb 的次数（键 `space|<Space>|wake`），只计真正引起的唤醒。
	spaceWakeRules = []rule{{30, time.Hour}}
	// shareRules 覆盖对外分享类工具（键 `<对话>|share`）。
	shareRules = []rule{{10, 10 * time.Minute}}
	// followAddRules 覆盖 orb 内的 follow.add（键 `<线程>|follow_add`）。
	followAddRules = []rule{{5, 10 * time.Minute}, {20, 24 * time.Hour}}
	// todoAddRules 覆盖 orb 内的 todo.add（键 `<线程>|todo_add`）。
	todoAddRules = []rule{{10, 10 * time.Minute}, {40, 24 * time.Hour}}
	// todoFixRules 覆盖 orb 内的 todo.edit 与 todo.remove（键 `<线程>|todo_fix`，合计计数）。
	todoFixRules = []rule{{10, 10 * time.Minute}, {40, 24 * time.Hour}}
	// todoDoneRules 覆盖 orb 内的 todo.done（键 `<线程>|todo_done`）：清理一批过时待办时要连着勾，额度比增改宽，不设每天的总量。
	// 协调者的 complete_todo 另有 spaceTodoDoneRules。
	todoDoneRules = []rule{{30, 10 * time.Minute}}
	// repoAddRules 覆盖 orb 内的 repo.add（键 `<线程>|repo_add`，M53）。
	repoAddRules = []rule{{6, time.Hour}}
	// orbResizeRules 覆盖 orb 内的 orb.resize（键 `<线程>|orb_resize`）：每条都要主人处理。
	orbResizeRules = []rule{{3, time.Hour}}
	// itemWriteRules 覆盖 Bot 的 item_add / item_update（键 `<对话>|item`，M49）。
	itemWriteRules = []rule{{60, 10 * time.Minute}}
	// suggestRules 覆盖 Bot 的 suggest_action（键 `<对话>|suggest`）：失控保护，业务上限在 patrol.Propose。
	suggestRules = []rule{{6, 10 * time.Minute}}
)

// limiter 是内存中的滑动窗口计数（控制面重启后清零）。
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allow 在 key 的全部规则都未超限时记一次并返回 true。
func (l *limiter) allow(key string, now time.Time, rules []rule) bool {
	ok, _ := l.take(key, now, rules)
	return ok
}

// take 同 allow；超限时另返回最早能再记一次的时间。
func (l *limiter) take(key string, now time.Time, rules []rule) (bool, time.Time) {
	ok, _, retry := l.takeN(key, now, 1, rules)
	return ok, retry
}

// takeN 一次记 count 次（不超过各规则的上限）：放得下才记，放不下时一次也不记，返回还剩几次、最早何时放得下。
func (l *limiter) takeN(key string, now time.Time, count int, rules []rule) (ok bool, left int, retry time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var longest time.Duration
	for _, r := range rules {
		longest = max(longest, r.window)
	}
	hs := l.hits[key]
	keep := hs[:0]
	for _, h := range hs {
		if now.Sub(h) < longest {
			keep = append(keep, h)
		}
	}
	hs = keep
	left = math.MaxInt
	for _, r := range rules {
		n := 0
		for _, h := range hs {
			if now.Sub(h) < r.window {
				n++
			}
		}
		left = min(left, max(r.n-n, 0))
		if n+count > r.n {
			// hs 按时间递增：窗口内只剩 r.n-count 次时才放得下
			if at := hs[len(hs)-r.n+count-1].Add(r.window); at.After(retry) {
				retry = at
			}
		}
	}
	if !retry.IsZero() {
		l.hits[key] = hs
		return false, left, retry
	}
	for range count {
		hs = append(hs, now)
	}
	l.hits[key] = hs
	return true, left - count, time.Time{}
}
