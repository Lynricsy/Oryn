package ownermem

// history.go：主人记忆的改动清单与撤销（M49 方案 4）。每日整理的主题新建、归档、保留、恢复，主题刷新，事实失效与恢复，
// 按来源遗忘与排除都记一条；同一次整理共用 run_id。可撤销的只有本地可逆的：主题新建（撤销 = 归档）、主题归档与整理恢复
// （撤销 = 反向，恢复后活跃主题超过 12 个则拒绝）、事实失效与恢复（撤销 = 反向改 state）。按来源遗忘、排除删掉的是原文，
// 只记录不可撤。清单只存显示名（主题名、来源对话标题），不存事实正文：正文副本会让「遗忘」失效。

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 改动的一方（owner_memory_changes.actor，API 里叫 by）。
const (
	ByDaily = "daily" // 每日整理（没有主体的后台调用）
	ByOwner = "owner"
	ByBot   = "bot" // 全局助手或专职 Bot 经 oryn 工具调用
	ByUndo  = "undo"
)

const (
	// changeMaxAge 是改动清单的保留期（行数上限 1000 见 PruneOwnerMemoryChanges）。
	changeMaxAge = 90 * 24 * time.Hour
	// defaultChangeLimit、maxChangeLimit 是清单分页的默认与上限。
	defaultChangeLimit = 50
	maxChangeLimit     = 200
)

// Actor 是改动主人记忆的一方：API 层按请求主体放进 context（WithActor），没有时按调用点的缺省（后台为 daily，其余为 owner）。
type Actor struct {
	By string // ByOwner 或 ByBot
	// ThreadID 是 Bot 的对话（By 为 ByBot 时）。
	ThreadID string
}

type actorKey struct{}

type runKey struct{}

// WithActor 返回带改动方的 context。
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// actorOf 返回 context 里的改动方；没有时为 fallback。
func actorOf(ctx context.Context, fallback string) Actor {
	if a, ok := ctx.Value(actorKey{}).(Actor); ok && a.By != "" {
		return a
	}
	return Actor{By: fallback}
}

// withRun 让同一次整理（Curate 与随后的 RefreshDue）的改动共用 run id。
func withRun(ctx context.Context, run string) context.Context {
	return context.WithValue(ctx, runKey{}, run)
}

func runOf(ctx context.Context) string {
	run, _ := ctx.Value(runKey{}).(string)
	return run
}

// change 是待写入清单的一条改动。
type change struct {
	kind                      apigen.OwnerMemoryChangeKind
	topicID, factID, threadID string
	subject                   string
	before, after             map[string]any
	undoable                  bool
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optJSON(m map[string]any) *string {
	if len(m) == 0 {
		return nil
	}
	raw, _ := json.Marshal(m)
	s := string(raw)
	return &s
}

// record 把改动写进清单并修剪（90 天、1000 行）。清单只是审计：写入失败记日志，不让已完成的改动报错。
func (s *Service) record(ctx context.Context, a Actor, chs ...change) {
	if len(chs) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	now := s.cfg.Now()
	run := runOf(ctx)
	for _, c := range chs {
		thread := c.threadID
		if thread == "" && a.By == ByBot {
			thread = a.ThreadID
		}
		var undoable int64
		if c.undoable && a.By != ByUndo {
			undoable = 1
		}
		if err := s.cfg.Q.InsertOwnerMemoryChange(ctx, db.InsertOwnerMemoryChangeParams{
			ID: ids.New("omc"), At: now.UnixMilli(), RunID: optStr(run), Kind: string(c.kind), Actor: a.By,
			TopicID: optStr(c.topicID), FactID: optStr(c.factID), ThreadID: optStr(thread), Subject: optStr(c.subject),
			Before: optJSON(c.before), After: optJSON(c.after), Undoable: undoable,
		}); err != nil {
			slog.Warn("ownermem: 写改动清单失败", "kind", c.kind, "err", err)
			return
		}
	}
	if err := s.cfg.Q.PruneOwnerMemoryChanges(ctx, now.Add(-changeMaxAge).UnixMilli()); err != nil {
		slog.Warn("ownermem: 修剪改动清单失败", "err", err)
	}
}

func changeView(r db.OwnerMemoryChange) apigen.OwnerMemoryChange {
	out := apigen.OwnerMemoryChange{
		ID: r.ID, At: r.At, RunID: r.RunID, Kind: apigen.OwnerMemoryChangeKind(r.Kind), By: apigen.OwnerMemoryChangeBy(r.Actor),
		TopicID: r.TopicID, FactID: r.FactID, ThreadID: r.ThreadID, Subject: r.Subject, Undoable: r.Undoable != 0, UndoneAt: r.UndoneAt,
	}
	if r.Before != nil {
		_ = json.Unmarshal([]byte(*r.Before), &out.Before)
	}
	if r.After != nil {
		_ = json.Unmarshal([]byte(*r.After), &out.After)
	}
	return out
}

// Changes 列出改动清单（新的在前）；before 是上一页最后一条的 id。
func (s *Service) Changes(ctx context.Context, before string, limit int) (apigen.OwnerMemoryChangeList, error) {
	if limit <= 0 {
		limit = defaultChangeLimit
	}
	limit = min(limit, maxChangeLimit)
	rows, err := s.cfg.Q.ListOwnerMemoryChanges(ctx, db.ListOwnerMemoryChangesParams{Before: before, Lim: int64(limit + 1)})
	if err != nil {
		return apigen.OwnerMemoryChangeList{}, err
	}
	out := apigen.OwnerMemoryChangeList{Items: make([]apigen.OwnerMemoryChange, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows, out.HasMore = rows[:limit], true
	}
	for _, r := range rows {
		out.Items = append(out.Items, changeView(r))
	}
	return out, nil
}

var (
	errNotUndoable   = &Error{Status: http.StatusConflict, Code: "not_undoable", Message: "这条改动不能撤销：删掉的原文无法恢复，保留与刷新没有可撤的内容"}
	errAlreadyUndone = &Error{Status: http.StatusConflict, Code: "already_undone", Message: "这条改动已经撤销过"}
	errTopicLimit    = &Error{Status: http.StatusConflict, Code: "topic_limit", Message: "活跃主题已有 12 个，恢复前先归档一个"}
)

// Undo 撤销一条改动；撤销本身也记一条（by = undo，不可再撤）。
func (s *Service) Undo(ctx context.Context, id string) error {
	s.undoMu.Lock()
	defer s.undoMu.Unlock()
	c, err := s.cfg.Q.GetOwnerMemoryChange(ctx, id)
	if errors.Is(err, errNoRows) {
		return errNotFound("改动不存在")
	}
	if err != nil {
		return err
	}
	if c.Undoable == 0 {
		return errNotUndoable
	}
	if c.UndoneAt != nil {
		return errAlreadyUndone
	}
	undo := Actor{By: ByUndo}
	switch apigen.OwnerMemoryChangeKind(c.Kind) {
	case apigen.OwnerMemoryChangeTopicCreated, apigen.OwnerMemoryChangeTopicRestored:
		err = s.setTopicStatus(ctx, deref2(c.TopicID), topicStatusOff, undo)
	case apigen.OwnerMemoryChangeTopicArchived:
		err = s.setTopicStatus(ctx, deref2(c.TopicID), topicStatusOn, undo)
	case apigen.OwnerMemoryChangeFactInvalidated:
		err = s.setFactState(ctx, deref2(c.FactID), apigen.OwnerMemoryFactStateUpdate{State: apigen.Valid}, undo)
	case apigen.OwnerMemoryChangeFactRestored:
		err = s.setFactState(ctx, deref2(c.FactID), apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated}, undo)
	default:
		return errNotUndoable
	}
	if err != nil {
		return err
	}
	now := s.cfg.Now().UnixMilli()
	n, err := s.cfg.Q.MarkOwnerMemoryChangeUndone(ctx, db.MarkOwnerMemoryChangeUndoneParams{UndoneAt: &now, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return errAlreadyUndone
	}
	return nil
}

func deref2(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// setTopicStatus 把主题改成 status（撤销用）：已是该状态时什么也不做；恢复为活跃前检查不超过 12 个。
func (s *Service) setTopicStatus(ctx context.Context, id, status string, a Actor) error {
	t, err := s.cfg.Q.GetOwnerMemoryTopic(ctx, id)
	if errors.Is(err, errNoRows) {
		return errNotFound("主题已不存在")
	}
	if err != nil {
		return err
	}
	if t.Status == status {
		return nil
	}
	if t.Seed != 0 && status == topicStatusOff {
		return errInvalid("固定主题（主人画像）不能归档")
	}
	if status == topicStatusOn {
		n, err := s.cfg.Q.CountActiveOwnerMemoryTopics(ctx)
		if err != nil {
			return err
		}
		if n >= maxTopics {
			return errTopicLimit
		}
	}
	if _, err := s.cfg.Q.SetOwnerMemoryTopicStatus(ctx, db.SetOwnerMemoryTopicStatusParams{
		Status: status, UpdatedAt: s.cfg.Now().UnixMilli(), ModelID: id,
	}); err != nil {
		return err
	}
	kind := apigen.OwnerMemoryChangeTopicArchived
	if status == topicStatusOn {
		kind = apigen.OwnerMemoryChangeTopicRestored
	}
	s.record(ctx, a, change{kind: kind, topicID: id, subject: t.Name,
		before: map[string]any{"status": t.Status}, after: map[string]any{"status": status}})
	return nil
}
