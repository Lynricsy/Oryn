package coord

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Space 协调者的可访问范围：本 Space 的线程，加上 Space 所属项目的线程（没有绑定项目时只有前者）。所有以线程为目标的
// 入口（read_thread、thread://、send_message、archive_thread、set_schedule、get_stats 的 thread、list_threads /
// list_schedules 的 scope=all、@ 提及候选）都经 spaceCovers 判断；全局助手不受它约束。

// spaceCovers 报告属于 spaceID / projectID 的线程（或定时）是否在 sp 的协调者的范围内。
func spaceCovers(sp *db.Space, spaceID, projectID *string) bool {
	if spaceID != nil && *spaceID == sp.ID {
		return true
	}
	return sp.ProjectID != nil && projectID != nil && *projectID == *sp.ProjectID
}

// errOutsideSpace 是按 id 找不到或越界时的错误：两种情况同一个错误码与文案，免得借它探测范围外有没有这个 id。只含调用方
// 给出的 id，不带目标的标题、归属或内容。
func errOutsideSpace(sp *db.Space, id string) error {
	if sp.ProjectID == nil {
		return errf(CodeForbidden, "%s does not exist or is outside this Space: you can only access this Space's threads and schedules (it has no project)", id)
	}
	return errf(CodeForbidden, "%s does not exist or is outside this Space: you can only access threads and schedules of this Space and of its project", id)
}

// spaceOf 取协调对话 caller 所属的 Space；没有或已删除 → forbidden（fail-closed）。
func (s *Service) spaceOf(ctx context.Context, caller db.Thread) (*db.Space, error) {
	id := derefStr(caller.SpaceID)
	if caller.Kind != threads.KindSpace || id == "" {
		return nil, errf(CodeForbidden, "space coordinator has no space")
	}
	sp, err := s.st.Q.GetSpace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(CodeForbidden, "space %s no longer exists", id)
	}
	if err != nil {
		return nil, err
	}
	return &sp, nil
}

// listSpaceThreads 列出 sp 的协调者范围内、符合 f 的工作线程（顺序同 threads.List）。
func (s *Service) listSpaceThreads(ctx context.Context, sp *db.Space, f threads.ListFilter) ([]apigen.Thread, error) {
	if sp.ProjectID == nil {
		f.Space = sp.ID
		return s.th.List(ctx, f)
	}
	list, err := s.th.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(t apigen.Thread) bool { return !spaceCovers(sp, t.SpaceID, t.ProjectID) }), nil
}

// spaceCoversSchedule 报告定时是否在 c 所属 Space 的范围内：线程内定时看目标线程（本对话总在范围内），
// new_thread 定时看它的 Space 与项目。
func (s *Service) spaceCoversSchedule(ctx context.Context, c toolCtx, sc apigen.Schedule) (bool, error) {
	if sc.ThreadID == nil {
		return spaceCovers(c.space, sc.SpaceID, sc.ProjectID), nil
	}
	if *sc.ThreadID == c.ThreadID {
		return true, nil
	}
	t, err := s.st.Q.GetThread(ctx, *sc.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return spaceCovers(c.space, t.SpaceID, t.ProjectID), nil
}

// checkSpaceSchedule 校验 Space 协调者按 id 指定的定时在范围内。
func (s *Service) checkSpaceSchedule(ctx context.Context, c toolCtx, id string) error {
	sc, err := s.sched.Get(ctx, id)
	if errCode(err) == schedule.CodeScheduleNotFound {
		return errOutsideSpace(c.space, id)
	}
	if err != nil {
		return err
	}
	ok, err := s.spaceCoversSchedule(ctx, c, sc)
	if err != nil {
		return err
	}
	if !ok {
		return errOutsideSpace(c.space, id)
	}
	return nil
}

// getSpaceTarget 取 sp 的协调者按 id 指定的线程：不存在、不在范围内或是别的协调对话都是同一个 errOutsideSpace。
func (s *Service) getSpaceTarget(ctx context.Context, sp *db.Space, id string) (db.Thread, error) {
	t, err := s.getTarget(ctx, id)
	if errCode(err) == CodeNotFound {
		return db.Thread{}, errOutsideSpace(sp, id)
	}
	if err != nil {
		return db.Thread{}, err
	}
	if t.ID != sp.ThreadID && (t.Kind != threads.KindWork || !spaceCovers(sp, t.SpaceID, t.ProjectID)) {
		return db.Thread{}, errOutsideSpace(sp, id)
	}
	return t, nil
}

// ownScheduleOutside 找 Space 协调者自己设的、目标线程已在范围外的定时（set_schedule 按 scheduleId 或 threadId 指定）；
// 不是这种情况返回 ""，由通常的校验处理。这样的定时它仍能暂停或删除，但看不到内容。
func (s *Service) ownScheduleOutside(ctx context.Context, c toolCtx, scheduleID, threadID string) (apigen.Schedule, bool, error) {
	var sc apigen.Schedule
	var err error
	switch {
	case scheduleID != "":
		sc, err = s.sched.Get(ctx, scheduleID)
	case threadID != "":
		sc, err = s.sched.GetByThread(ctx, threadID)
	default:
		return sc, false, nil
	}
	if errCode(err) == schedule.CodeScheduleNotFound {
		return sc, false, nil
	}
	if err != nil {
		return sc, false, err
	}
	owner, err := s.sched.CoordinatorSpaceOf(ctx, sc.ID)
	if err != nil || owner != c.space.ID {
		return sc, false, err
	}
	covered, err := s.spaceCoversSchedule(ctx, c, sc)
	return sc, err == nil && !covered, err
}

// stopScheduleOutside 暂停或删除 ownScheduleOutside 找到的定时。结果只有 id，不含名称与提示词。
func (s *Service) stopScheduleOutside(ctx context.Context, sc apigen.Schedule, action string) (any, error) {
	var err error
	switch {
	case action == "delete":
		err = s.sched.Delete(ctx, sc.ID)
	case sc.Enabled:
		_, err = s.sched.SetEnabled(ctx, sc.ID, false)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "scheduleId": sc.ID, "note": "its thread is outside this Space, so nothing else about the schedule is shown"}, nil
}

// checkSpaceStatsThread 校验 Space 协调者 get_stats 的 thread 筛选。统计恒只计本 Space，所以同项目但不在本 Space 的线程
// 也拒绝：放行只会得到一份误导人的全零结果。
func (s *Service) checkSpaceStatsThread(ctx context.Context, c toolCtx, id string) error {
	if id == c.ThreadID {
		return nil
	}
	t, err := s.getSpaceTarget(ctx, c.space, id)
	if err != nil {
		return err
	}
	if derefStr(t.SpaceID) != c.space.ID {
		return errf(CodeInvalid, "%s is in this Space's project but not in this Space; get_stats only counts this Space's threads", id)
	}
	return nil
}
