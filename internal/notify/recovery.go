package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const checkingGrace = 3 * time.Minute

// RecoveryChanged 由线程服务持锁调用，只入队。即使状态没有变化，也要重读登记。
func (s *Service) RecoveryChanged(threadID string) {
	s.mu.Lock()
	s.queue = append(s.queue, event{kind: evRecovery, threadID: threadID, gen: s.threadGen[threadID]})
	s.mu.Unlock()
	signal(s.wake)
}

// SessionSettled 在 Core 真正静止时唤醒还在等确认的通知，不借静止事件新建通知。
func (s *Service) SessionSettled(threadID string) {
	s.mu.Lock()
	if s.emitting == 0 {
		pt := s.timers[threadID][timerKey{kind: KindDone}]
		if pt == nil {
			pt = s.timers[threadID][timerKey{kind: KindError}]
		}
		if pt == nil || pt.recoveryID == "" || pt.stop != nil || pt.answered {
			s.mu.Unlock()
			return
		}
	}
	s.queue = append(s.queue, event{kind: evSettled, threadID: threadID, gen: s.threadGen[threadID]})
	s.mu.Unlock()
	signal(s.wake)
}

// 事件和 emit 串行，读库后重新挂起原通知的窗口里不会丢失唤醒。
func (s *Service) recheckRecoveryLocked(ev event) {
	id := ev.threadID
	if ev.gen != s.threadGen[id] || s.Watching(id) {
		return
	}
	for _, key := range [...]timerKey{{kind: KindDone}, {kind: KindError}} {
		if pt := s.timers[id][key]; pt != nil {
			// 原去抖还没到的照常等；到点被挂起的现在复查。
			if pt.recoveryID != "" && (ev.kind == evRecovery || pt.stop == nil && !pt.answered) {
				s.queue = append(s.queue, event{kind: evEmit, threadID: id, key: key, timer: pt})
			}
			return
		}
	}
	if ev.kind == evRecovery {
		s.armLocked(id, timerKey{kind: KindError}, s.cfg.DoneDelay, &pendingTimer{gen: ev.gen, recoveryOnly: true})
	}
}

// 仍用 ntf_<ULID>，让通知表的主键在重启和重复事件之间去重。分组依据不进入推送。
func recoveryNoticeID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "ntf_" + ulid.ULID(sum[:16]).String()
}

func checkingID(id string, since int64) string {
	return recoveryNoticeID(fmt.Sprintf("check:%s:%d", id, since))
}

// Reset-After-Seconds 是采样时刻加剩余秒数，跨分钟也可能只差几秒。
// 容差只用于通知；不改调度时刻。整组最大和最小值之差不得超过两分钟。
const resetSlack = int64(2 * time.Minute / time.Millisecond)
const stopNoticeWindow = int64(10 * time.Minute / time.Millisecond)

func noticeGroup(r *db.ThreadRecovery) db.ListRecoveryNoticeTasksParams {
	group := db.ListRecoveryNoticeTasksParams{
		Phase: r.Phase, Reason: r.Reason, Provider: r.Provider, Scope: deref(r.WindowScope), ResumeAt: r.ResumeAt,
		Start: r.Since, CurrentThread: r.ThreadID, Tolerance: resetSlack,
	}
	if r.WindowMs != nil {
		group.WindowMs = *r.WindowMs
	}
	return group
}

func groupID(r *db.ThreadRecovery) string {
	g := noticeGroup(r)
	if r.Phase == "stopped" {
		// 通知 ID 只认首次触发的登记，不能让相同的周额度把几天后的新一批挡住。
		return recoveryNoticeID(fmt.Sprintf("stop:%s:%s:%s", r.ThreadID, r.ID, r.Reason))
	}
	return recoveryNoticeID(fmt.Sprintf("%s:%s:%q:%d:%q:resume:%d", g.Phase, g.Reason, g.Provider, g.WindowMs, g.Scope, *g.ResumeAt))
}

// 没有登记是普通线程，不能把数据库故障也当成没有登记。
func currentRecovery(ctx context.Context, q *db.Queries, id string) (db.ThreadRecovery, error) {
	r, err := q.GetRecoveryCard(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.Reason == "owner_took_over" {
		return db.ThreadRecovery{}, nil
	}
	return r, err
}

// holdRecovery 留住已到期的原通知。更新登记不重置三分钟期限；主人看过、又开始工作则和普通通知一起取消。
func (s *Service) holdRecovery(id string, key timerKey, pt *pendingTimer, r *db.ThreadRecovery, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threadGen[id] != pt.gen || s.Watching(id) {
		return
	}
	next := *pt
	// 标题或顾问的等待已到期，迟到的事件不能再唤醒或重置额度定时器。
	next.waitingTitle, next.waitingAdvisor = false, false
	next.recoveryID = r.ID
	next.answered = r.Phase == "resuming" && r.Progress == "answered"
	s.armLocked(id, key, delay, &next)
}

// recoveryNotice 在普通去抖后复查最新登记。send 为真而 id 为空表示原通知照常发。
func (s *Service) recoveryNotice(ctx context.Context, th *apigen.Thread, key timerKey, pt *pendingTimer, r *db.ThreadRecovery) (id string, send bool) {
	if r.ID == "" {
		return "", !pt.recoveryOnly && (pt.recoveryID == "" || pt.answered)
	}
	if r.Phase == "stopped" && r.Reason == "model_error" {
		if pt.recoveryOnly && s.now()-r.Since >= checkingGrace.Milliseconds() {
			// 普通错误通常由原来的去抖事件发；已发过慢查的只更正，不凭复查补发。
			return checkingID(th.ID, r.Since), true
		}
		return "", !pt.recoveryOnly && (pt.recoveryID == "" || pt.recoveryID == r.ID)
	}
	if th.State != apigen.ThreadStateIdle && th.State != apigen.ThreadStateError {
		return "", false
	}
	if r.DueAt == nil {
		if r.Phase != "stopped" {
			return "", false
		}
		switch r.Reason {
		case "manual_stop", "archived", "login_ready", "login_dismissed", "owner_stopped", "disabled":
			return "", false
		}
		return groupID(r), true
	}
	switch r.Phase {
	case "checking":
		if r.ResumeAt != nil {
			// 已确认过的等待到点重查，不再提示一次「正在查」。
			return "", false
		}
		at := max(th.StateChangedAt, r.Since) + checkingGrace.Milliseconds() + 1
		if left := at - s.now(); left > 0 {
			s.holdRecovery(th.ID, key, pt, r, time.Duration(left)*time.Millisecond)
			return "", false
		}
		core, ok := s.th.(interface {
			TurnSettled(context.Context, string) (bool, error)
		})
		if !ok {
			return "", false
		}
		if settled, err := core.TurnSettled(ctx, th.ID); err != nil || !settled {
			s.holdRecovery(th.ID, key, pt, r, 0)
			return "", false
		}
		return checkingID(th.ID, r.Since), true
	case "waiting":
		// 手动操作、唤醒失败、凭据复查和已到点的排队都不是新一轮额度用完。
		if r.Reason == "quota" && r.ResumeAt != nil && *r.ResumeAt > s.now() {
			return groupID(r), true
		}
	case "resuming":
		if key.kind == KindDone && r.SentAt != nil && r.Progress == "answered" {
			s.holdRecovery(th.ID, key, pt, r, 0)
		}
	}
	return "", false
}

// 私有字段只用于重启后找到原组、或在确定为普通出错时还原原来的提示。
// 站内和外送均只读取公开的 RecoveryNotice，不能把原报错拼进额度通知。
type storedNotice struct {
	apigen.RecoveryNotice
	GroupID      string   `json:"groupID,omitempty"`
	WindowID     string   `json:"windowID,omitempty"`
	FirstReset   int64    `json:"firstReset,omitempty"`
	OriginalBody string   `json:"originalBody,omitempty"`
	StopIDs      []string `json:"stopIDs,omitempty"`
}

func windowID(g db.ListRecoveryNoticeTasksParams) string {
	return recoveryNoticeID(fmt.Sprintf("%s:%s:%q:%d:%q", g.Phase, g.Reason, g.Provider, g.WindowMs, g.Scope))
}

func priorGroup(ctx context.Context, q *db.Queries, id string, group db.ListRecoveryNoticeTasksParams) (db.Notification, error) {
	n, err := q.GetNotification(ctx, id)
	if !errors.Is(err, sql.ErrNoRows) {
		return n, err
	}
	p := db.GetRecoveryNoticeAliasParams{Earliest: group.Start, GroupID: id}
	if group.ResumeAt != nil {
		p.Earliest -= (24 * time.Hour).Milliseconds() + resetSlack
		p.WindowID = windowID(group)
		p.Low, p.High = *group.ResumeAt-resetSlack, *group.ResumeAt+resetSlack
	}
	return q.GetRecoveryNoticeAlias(ctx, p)
}

// 停下按首条通知的 created_at 计十分钟，加入新任务不续期。库里留下的已停卡
// 不是新事件：查回每批已报过的登记，避免重启重放、或上一批尾部又被选进下一批。
// since 是登记起点而非停下时刻；等了很久才停的当前线程也要单独核对。
func priorStop(ctx context.Context, q *db.Queries, r *db.ThreadRecovery, g db.ListRecoveryNoticeTasksParams, seen map[string]bool) (db.Notification, error) {
	rows, err := q.ListStoppedNoticeGroups(ctx, db.ListStoppedNoticeGroupsParams{
		WindowID: windowID(g), Earliest: min(r.Since, g.Start) - stopNoticeWindow,
	})
	if err != nil {
		return db.Notification{}, err
	}
	var match db.Notification
	for _, n := range rows {
		var prev storedNotice
		if err := json.Unmarshal([]byte(*n.Request), &prev); err != nil {
			return db.Notification{}, err
		}
		for _, id := range prev.StopIDs {
			seen[id] = true
		}
		if n.CreatedAt < g.Start || match.ID != "" {
			continue
		}
		if (prev.ResumeAt == nil) != (r.ResumeAt == nil) {
			continue
		}
		if r.ResumeAt != nil && (*prev.ResumeAt > *r.ResumeAt+resetSlack || prev.FirstReset < *r.ResumeAt-resetSlack) {
			continue
		}
		match = n
	}
	if seen[r.ID] {
		return db.Notification{}, errDuplicate
	}
	if match.ID == "" {
		return db.Notification{}, sql.ErrNoRows
	}
	return match, nil
}

func pendingCheck(ctx context.Context, q *db.Queries, id string) (bool, error) {
	n, err := q.GetNotification(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if n.Request == nil {
		return false, nil
	}
	var prev apigen.RecoveryNotice
	if err := json.Unmarshal([]byte(*n.Request), &prev); err != nil {
		return false, err
	}
	return prev.Phase == "checking", nil
}

// 组装首条或原地更新。与登记核对、首次排投递共用写事务，绝不改已读时间和投递行。
func (s *Service) prepareRecoveryNotice(ctx context.Context, q *db.Queries, p *db.InsertNotificationParams, r *db.ThreadRecovery) ([]db.Notification, error) {
	meta := storedNotice{RecoveryNotice: apigen.RecoveryNotice{
		Provider: r.Provider, Phase: r.Phase, Reason: r.Reason, ResumeAt: r.ResumeAt,
	}}
	var targets []string
	if r.Reason == "model_error" {
		old, err := q.GetNotification(ctx, p.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errDuplicate
		}
		if err != nil {
			return nil, err
		}
		if old.Request == nil {
			return nil, errDuplicate
		}
		var check storedNotice
		if err = json.Unmarshal([]byte(*old.Request), &check); err != nil {
			return nil, err
		}
		if check.Phase != "checking" {
			return nil, errDuplicate
		}
		n, err := q.UpdateRecoveryNotice(ctx, db.UpdateRecoveryNoticeParams{ID: p.ID, Title: p.Title, Body: check.OriginalBody})
		if err != nil {
			return nil, err
		}
		return []db.Notification{n}, nil
	}
	if r.Phase == "checking" {
		meta.OriginalBody = p.Body
		meta.Tasks = []apigen.RecoveryNoticeTask{{ThreadID: r.ThreadID, Title: p.Title}}
	} else {
		group := noticeGroup(r)
		if group.ResumeAt != nil {
			meta.WindowID = windowID(group)
			meta.FirstReset = *group.ResumeAt
		}
		var old db.Notification
		var err error
		var seen map[string]bool
		if r.Phase == "stopped" {
			meta.WindowID = windowID(group)
			group.Start = p.CreatedAt - stopNoticeWindow
			seen = make(map[string]bool)
			old, err = priorStop(ctx, q, r, group, seen)
		} else {
			old, err = priorGroup(ctx, q, p.ID, group)
		}
		if err == nil {
			meta = storedNotice{}
			if err := json.Unmarshal([]byte(*old.Request), &meta); err != nil {
				return nil, err
			}
			if slices.ContainsFunc(meta.Tasks, func(task apigen.RecoveryNoticeTask) bool { return task.ThreadID == r.ThreadID }) {
				return nil, errDuplicate
			}
			targets = append(targets, old.ID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}

		// 首次就收齐同一批，避免第一个回调到时只报一条。后来加入只追加，不删已结束的历史成员。
		var rows []db.ListRecoveryNoticeTasksRow
		if len(targets) == 0 {
			rows, err = q.ListRecoveryNoticeTasks(ctx, group)
			if err != nil {
				return nil, err
			}
		} else {
			rows = []db.ListRecoveryNoticeTasksRow{{ThreadID: r.ThreadID, Title: p.Title, Since: r.Since, ResumeAt: r.ResumeAt, RecoveryID: r.ID}}
		}
		before := len(meta.Tasks)
		for _, row := range rows {
			if seen[row.RecoveryID] || s.Watching(row.ThreadID) {
				continue
			}
			if row.ResumeAt != nil {
				first, last := min(meta.FirstReset, *row.ResumeAt), max(*meta.ResumeAt, *row.ResumeAt)
				if last-first > resetSlack {
					continue
				}
				meta.FirstReset, meta.ResumeAt = first, &last
			}
			if r.Phase == "stopped" {
				meta.StopIDs = append(meta.StopIDs, row.RecoveryID)
			}
			meta.Tasks = append(meta.Tasks, apigen.RecoveryNoticeTask{ThreadID: row.ThreadID, Title: row.Title})
			if p.CreatedAt-row.Since < checkingGrace.Milliseconds() {
				continue
			}
			// 同批先处理的未必是慢查那一条；已有的慢查通知都只更正，不新建。
			id := checkingID(row.ThreadID, row.Since)
			pending, err := pendingCheck(ctx, q, id)
			if err != nil {
				return nil, err
			}
			if pending {
				targets = append(targets, id)
			}
		}
		if len(meta.Tasks) == before {
			return nil, errRecoveryMoved
		}
	}
	meta.Count = len(meta.Tasks)
	locale, err := q.GetOwnerLanguage(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	meta.ProviderName = providerName(r.Provider, locale)
	p.Title, p.Body = recoveryText(&meta.RecoveryNotice, locale, p.CreatedAt)
	if meta.GroupID == "" && (len(targets) > 1 || len(targets) == 1 && targets[0] != p.ID) {
		meta.GroupID = p.ID
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	p.Request = new(string(b))
	var updates []db.Notification
	for _, id := range targets {
		n, err := q.UpdateRecoveryNotice(ctx, db.UpdateRecoveryNoticeParams{ID: id, Title: p.Title, Body: p.Body, Request: p.Request})
		if err != nil {
			return nil, err
		}
		updates = append(updates, n)
	}
	return updates, nil
}

// 只用固定的显示名，未知供应商不能直接拼标识，避免把账号等配置写进外送文案。
func providerName(id, locale string) string {
	switch id {
	case "anthropic", "claude":
		return "Claude"
	case "openai-codex", "codex":
		return "Codex"
	case "openai":
		return "OpenAI"
	case "google", "google-gemini-cli", "gemini":
		return "Gemini"
	case "github-copilot":
		return "GitHub Copilot"
	case "antigravity":
		return "Antigravity"
	case "openrouter":
		return "OpenRouter"
	case "stencil":
		return "Stencil"
	case "google-vertex", "vertex":
		return "Vertex AI"
	case "azure-openai":
		return "Azure OpenAI"
	case "amazon-bedrock", "bedrock":
		return "AWS Bedrock"
	case "mistral":
		return "Mistral"
	case "opencode-go":
		return "OpenCode Go"
	case "opencode-zen":
		return "OpenCode Zen"
	case "deepseek":
		return "DeepSeek"
	case "moonshot", "kimi":
		return "Kimi"
	case "zai", "zhipu":
		return "GLM"
	case "minimax":
		return "MiniMax"
	case "xai":
		return "Grok"
	}
	if locale == "en" {
		return "Model provider"
	}
	return "模型供应商"
}

// 外部渠道不知道主人当前时区。编辑已发消息时，接收者仍看到原发送时间。
func renderRecoveryMessage(m *Message, n db.Notification, sentAt int64) {
	if n.Kind != KindError || n.Request == nil {
		return
	}
	var notice apigen.RecoveryNotice
	if json.Unmarshal([]byte(*n.Request), &notice) != nil || len(notice.Tasks) == 0 {
		return
	}
	notice.ProviderName = providerName(notice.Provider, m.Locale)
	m.Title, m.Body = recoveryText(&notice, m.Locale, sentAt)
}

func recoveryTime(at, now int64, english bool) string {
	left := max(int64(0), at-now)
	// 「约」取最近的分钟，几秒钟的去抖和网络延迟不应把整小时写成多一分钟。
	minutes := max(int64(1), (left+30000)/60000)
	hours, mins := minutes/60, minutes%60
	if left > (24 * time.Hour).Milliseconds() {
		days := (minutes + 720) / 1440
		if english {
			if days == 1 {
				return "1 day"
			}
			return fmt.Sprintf("%d days", days)
		}
		return fmt.Sprintf("%d 天后", days)
	}
	var parts []string
	if hours != 0 {
		if english {
			parts = append(parts, fmt.Sprintf("%d hr", hours))
		} else {
			parts = append(parts, fmt.Sprintf("%d 小时", hours))
		}
	}
	if mins != 0 {
		if english {
			parts = append(parts, fmt.Sprintf("%d min", mins))
		} else {
			parts = append(parts, fmt.Sprintf("%d 分钟", mins))
		}
	}
	if english {
		return strings.Join(parts, " ")
	}
	return strings.Join(parts, " ") + "后"
}

func recoveryText(n *apigen.RecoveryNotice, locale string, now int64) (title, body string) {
	english := locale == "en"
	pick := func(zh, en string) string {
		if english {
			return en
		}
		return zh
	}
	names := make([]string, len(n.Tasks))
	for i, task := range n.Tasks {
		names[i] = displayTitle(Message{Title: task.Title, Locale: locale})
	}
	if n.Phase == "checking" {
		return names[0], pick("正在查额度，恢复时间还没定", "Checking quota. The reset time is not yet known.")
	}
	var at string
	if n.ResumeAt != nil {
		at = recoveryTime(*n.ResumeAt, now, english)
	}
	if n.Phase == "waiting" {
		if n.Count == 1 {
			return names[0], fmt.Sprintf(pick("额度用完了，约 %s接着做", "Quota exhausted. Resuming in about %s."), at)
		}
		title = fmt.Sprintf(pick("%s 额度用完了，%d 个任务约 %s接着做", "%s quota exhausted. %d tasks will resume in about %s."), n.ProviderName, n.Count, at)
	} else {
		var why string
		provider := n.ProviderName + " "
		switch n.Reason {
		case "workspace_saved":
			if n.Count == 1 {
				return names[0], pick("工作区收起来了，点继续就恢复", "Workspace saved. Choose Continue to restore it.")
			}
			return fmt.Sprintf(pick("%d 个任务的工作区收起来了", "Workspaces saved for %d tasks"), n.Count), strings.Join(names, pick("、", ", "))
		case "budget":
			provider = ""
			why = pick("到花费上限了", "Spending limit reached")
		case "wake_failed":
			provider = ""
			why = pick("环境没能叫醒", "Environment could not start")
		case "workspace_changed":
			provider = ""
			why = pick("工作区已变更", "Workspace changed")
		case "signed_out":
			why = pick("登录失效", "sign-in expired")
		case "unreadable", "quota_unknown", "no_reset":
			why = pick("额度恢复时间未确定", "quota reset time unknown")
		case "timeout":
			why = pick("等待额度超时", "quota wait timed out")
		case "attempt_limit":
			why = pick("连续三次额度不足", "quota exhausted on three attempts")
		case "unsafe_retry", "delivery_unknown":
			provider = ""
			why = pick("无法确认能否安全重试", "retry safety unknown")
		case "weekly", "too_late":
			why = pick("额度恢复时间超出自动等待范围", "quota reset beyond the automatic wait period")
			if at != "" {
				why = fmt.Sprintf(pick("额度约 %s恢复", "quota resets in about %s"), at)
			}
		case "balance":
			why = pick("余额不足", "insufficient balance")
		default:
			provider = ""
			why = pick("无法自动接着做", "Automatic resume unavailable")
		}
		if english && n.Count == 1 {
			title = provider + why + ": 1 task stopped"
		} else {
			title = fmt.Sprintf(pick("%s，%d 个任务停下了", "%s: %d tasks stopped"), provider+why, n.Count)
		}
	}
	return title, strings.Join(names, pick("、", ", "))
}
