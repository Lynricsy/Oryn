package ownermem

// sources.go：来源列表、按来源遗忘与排除项（R6、R21）。

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const defaultSourceLimit = 30

// Sources 按最近更新倒序列出来源（含写入失败的）。
func (s *Service) Sources(ctx context.Context, p apigen.ListOwnerMemorySourcesParams) (apigen.OwnerMemorySourceList, error) {
	limit, offset := defaultSourceLimit, 0
	if p.Limit != nil {
		limit = min(max(*p.Limit, 1), maxFactLimit)
	}
	if p.Offset != nil && *p.Offset > 0 {
		offset = *p.Offset
	}
	rows, err := s.cfg.Q.ListOwnerMemorySources(ctx, db.ListOwnerMemorySourcesParams{Lim: int64(limit + 1), Off: int64(offset)})
	if err != nil {
		return apigen.OwnerMemorySourceList{}, err
	}
	out := apigen.OwnerMemorySourceList{Items: make([]apigen.OwnerMemorySource, 0, len(rows))}
	if len(rows) > limit {
		rows, out.HasMore = rows[:limit], true
	}
	for _, r := range rows {
		out.Items = append(out.Items, apigen.OwnerMemorySource{
			ThreadID: r.ThreadID, Kind: apigen.OwnerMemorySourceKind(r.Kind), Chunks: int(r.Chunks), Attempts: int(r.Attempts),
			RetainedAt: r.RetainedAt, NextAttemptAt: r.NextAttemptAt, LastError: r.LastError,
			Missing: r.ThreadKind == nil, ThreadKind: r.ThreadKind, ThreadTitle: r.ThreadTitle, ProjectID: r.ThreadProjectID,
		})
	}
	return out, nil
}

// ForgetSource 按来源遗忘：删除它写入的全部 document。之后有新内容时仍会再写入（除非设了排除），
// 所以记下当前线程版本、块数 0，而不是删掉来源记录（否则下一轮扫描会把旧内容原样写回）。删除与记下版本都在
// 来源的门内完成：等门的写入拿到门后看到版本已是当前的，就不会把旧内容写回。进度里另记遗忘水位（线程已分配的
// 最大 seq 之后）。工作线程连同副本一起排除；副本的序号不同，另按条目 id 继承遗忘范围。
func (s *Service) ForgetSource(ctx context.Context, threadID string) (apigen.MemoryForgetResult, error) {
	_, release := s.lockSource(threadID, true)
	defer release()
	src, err := s.cfg.Q.GetOwnerMemorySource(ctx, threadID)
	if errors.Is(err, errNoRows) {
		return apigen.MemoryForgetResult{}, errNotFound("这个对话或线程没有写入助手记忆")
	}
	if err != nil {
		return apigen.MemoryForgetResult{}, err
	}
	b, err := s.bank(ctx)
	if err != nil {
		return apigen.MemoryForgetResult{}, err
	}
	var out apigen.MemoryForgetResult
	t, err := s.cfg.Q.GetThread(ctx, threadID)
	if errors.Is(err, errNoRows) {
		out, err = s.deleteChunksLocked(ctx, b, threadID)
		if err == nil {
			err = s.cfg.Q.DeleteOwnerMemorySource(ctx, threadID)
		}
		return out, err
	}
	if err != nil {
		return out, err
	}
	p, err := readProgress(src.Progress)
	if err != nil {
		return out, err
	}
	ids, err := s.cfg.Q.ListOwnerMemoryForgetIDs(ctx, db.ListOwnerMemoryForgetIDsParams{ThreadID: threadID, LastSeq: t.LastSeq})
	if err != nil {
		return out, err
	}
	if p.ForgotIDs == nil {
		p.ForgotIDs = make(map[string]bool, len(ids))
	}
	for _, id := range ids {
		p.ForgotIDs[id] = true
	}
	p.Forgot, p.CleanFrom, p.Restore = t.LastSeq+1, 1, false
	// 先保存界限再删块，清理和重新登记之间也不能让旧话重新通过核对。
	if err := s.storeProgress(ctx, threadID, p.advance(0, "", nil, nil)); err != nil {
		return out, err
	}
	now := s.cfg.Now().UnixMilli()
	if src.Kind == string(apigen.OwnerMemorySourceThread) {
		if _, err := s.cfg.Memory.ExcludeThread(ctx, threadID); err != nil {
			return out, err
		}
		forks, err := s.cfg.Q.ListMemoryForks(ctx, db.ListMemoryForksParams{ThreadID: threadID, IncludeMarked: 1})
		if err != nil {
			return out, err
		}
		for _, id := range forks {
			if id == threadID {
				continue
			}
			_, unlock := s.lockSource(id, true)
			err := s.cfg.Q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{Source: threadID, Fork: id, Now: now})
			unlock()
			if err != nil {
				return out, err
			}
		}
	}
	out, err = s.deleteChunksLocked(ctx, b, threadID)
	if err != nil {
		return out, err
	}
	s.record(ctx, actorOf(ctx, ByOwner), s.forgetChange(ctx, threadID, out))
	if err := s.cfg.Q.MarkOwnerMemorySourceRetained(ctx, db.MarkOwnerMemorySourceRetainedParams{
		ThreadID: threadID, Kind: src.Kind, LastMessageAt: t.LastMessageAt, TranscriptRev: t.TranscriptRev, Now: &now,
	}); err != nil {
		return out, err
	}
	return out, nil
}

// Exclusions 列出排除项（带对话标题或项目名）。
func (s *Service) Exclusions(ctx context.Context) (apigen.OwnerMemoryExclusionList, error) {
	rows, err := s.cfg.Q.ListOwnerMemoryExclusions(ctx)
	if err != nil {
		return apigen.OwnerMemoryExclusionList{}, err
	}
	out := apigen.OwnerMemoryExclusionList{Items: make([]apigen.OwnerMemoryExclusion, 0, len(rows))}
	for _, r := range rows {
		id, forgotten := strings.CutPrefix(r.TargetID, memory.ForgottenMark)
		e := apigen.OwnerMemoryExclusion{Kind: apigen.OwnerMemoryExclusionKind(r.Kind), TargetID: id, Forgotten: forgotten, CreatedAt: r.CreatedAt}
		if name, err := s.targetName(ctx, r.Kind, id); err == nil {
			e.Name = &name
		}
		out.Items = append(out.Items, e)
	}
	return out, nil
}

// targetName 是排除对象的显示名；对象不存在时返回 errNoRows。
func (s *Service) targetName(ctx context.Context, kind, id string) (string, error) {
	if kind == string(apigen.OwnerMemoryExclusionProject) {
		p, err := s.cfg.Q.GetProject(ctx, id)
		return p.Name, err
	}
	t, err := s.cfg.Q.GetThread(ctx, id)
	return store.DisplayTitle(t.Title), err
}

// PutExclusion 设为不进助手记忆，已写入的随之遗忘（R6）。助手记忆没有运行时只记下排除项，
// 已写入的 document 在下次运行的扫描里遗忘。
func (s *Service) PutExclusion(ctx context.Context, kind apigen.OwnerMemoryExclusionKind, id string) (apigen.MemoryForgetResult, error) {
	var out apigen.MemoryForgetResult
	if !kind.Valid() {
		return out, errInvalid("kind 只能是 thread 或 project")
	}
	name, err := s.targetName(ctx, string(kind), id)
	if errors.Is(err, errNoRows) {
		return out, errNotFound("对象不存在")
	} else if err != nil {
		return out, err
	}
	if err := s.cfg.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{
		Kind: string(kind), TargetID: id, CreatedAt: s.cfg.Now().UnixMilli(),
	}); err != nil {
		return out, err
	}
	// 排除记一条不可撤的改动。取消排除后会重写旧对话，但此前按来源遗忘的部分除外。
	defer func() {
		c := change{kind: apigen.OwnerMemoryChangeSourceForgotten, subject: name, after: map[string]any{
			"exclusion": string(kind), "targetId": id, "deleted": out.Deleted, "pending": out.Pending,
		}}
		if kind == apigen.OwnerMemoryExclusionThread {
			c.threadID = id
		}
		s.record(ctx, actorOf(ctx, ByOwner), c)
	}()
	if !s.Enabled(ctx) {
		return out, nil
	}
	b, err := s.bank(ctx)
	if err != nil {
		return out, err
	}
	threads := []string{id}
	if kind == apigen.OwnerMemoryExclusionProject {
		if threads, err = s.cfg.Q.ListOwnerMemorySourcesOfProject(ctx, &id); err != nil {
			return out, err
		}
	}
	for _, t := range threads {
		r, err := s.forgetSource(ctx, b, t)
		out.Deleted += r.Deleted
		out.Pending += r.Pending
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// forgetChange 是按来源遗忘的改动记录：只记来源对话标题与删除数，不可撤（原文已删）。
func (s *Service) forgetChange(ctx context.Context, threadID string, out apigen.MemoryForgetResult) change {
	c := change{kind: apigen.OwnerMemoryChangeSourceForgotten, threadID: threadID,
		after: map[string]any{"deleted": out.Deleted, "pending": out.Pending}}
	if t, err := s.cfg.Q.GetThread(ctx, threadID); err == nil {
		c.subject = store.DisplayTitle(t.Title)
	}
	return c
}

// DeleteExclusion 取消排除；所有排除解除后重写未遗忘的内容。forgotten 写明取消哪一种（真为「忘掉」），只删那一种，已经没有也算成功，重复一遍不会
// 多删。没写明的是旧网页：它分不出两种，也没有确认框，所以有「忘掉」时一律请主人刷新，不替他猜；它只认已有的错误码，
// not_found 在它那里显示「刷新页面后再试」。
func (s *Service) DeleteExclusion(ctx context.Context, kind apigen.OwnerMemoryExclusionKind, id string, forgotten *bool) error {
	if strings.HasPrefix(id, memory.ForgottenMark) {
		return errNotFound("没有这个排除项")
	}
	if forgotten == nil && kind == apigen.OwnerMemoryExclusionThread {
		if gone, err := s.cfg.Q.IsThreadForgotten(ctx, id); err != nil {
			return err
		} else if gone {
			return &Error{Status: http.StatusConflict, Code: "not_found", Message: "这条线程已从记忆里忘掉：请刷新页面再取消，或用 forgotten 写明取消哪一种"}
		}
	}
	target := id
	if forgotten != nil && *forgotten {
		target = memory.ForgottenMark + id
		if kind == apigen.OwnerMemoryExclusionThread {
			// 恢复确认只针对这条线程。若还有普通排除，等它也解除了再应用。
			_, release := s.lockSource(id, false)
			defer release()
			if err := s.cfg.Q.ConfirmOwnerMemoryRestore(ctx, id); err != nil {
				return err
			}
		}
	}
	n, err := s.cfg.Q.DeleteOwnerMemoryExclusion(ctx, db.DeleteOwnerMemoryExclusionParams{Kind: string(kind), TargetID: target})
	if err == nil && n == 0 && forgotten == nil {
		return errNotFound("没有这个排除项")
	}
	return err
}
