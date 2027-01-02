package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

var errReportPending = errors.New("thread recovery pending")

// reportRecovery 查当前派发能不能结算。等待期内原来的 TurnEnded 只说明第一次尝试结束了，
// 接续没有新的派发标签；之后同重启一样，按原登记和活动分支上的投递证据找结果。
func (s *Service) reportRecovery(ctx context.Context, r db.ThreadReport) (stopped, wait bool) {
	if !s.th.RecoveryEnabled() {
		return false, false
	}
	rec, err := s.st.Reader().GetThreadRecovery(ctx, r.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false
	}
	if err == nil {
		// 重投回报时只认第一次投出前的停止，不把新一轮的等待、失败算给旧派发。
		if rec.DueAt == nil {
			stopped = rec.Phase == "stopped" && rec.Since >= r.RequestedAt && (rec.Attempt > 0 || rec.ResumeAt != nil) &&
				(r.ReportedAt == nil || rec.Since <= *r.ReportedAt)
			return stopped, false
		}
		if r.Phase != phaseWaiting && r.Phase != phaseLate {
			return false, false
		}
	}
	s.disarm(r.Gen)
	if err != nil {
		slog.Warn("coord: 读取派发线程的额度接续失败，稍后再查", "thread", r.ThreadID, "err", err)
	} else if r.Phase == phaseWaiting && rec.ResumeAt != nil && (rec.Phase == "waiting" || rec.Phase == "queued") {
		if err := s.recordReportWait(ctx, r, rec); err != nil {
			slog.Warn("coord: 记录派发线程等待额度失败", "thread", r.ThreadID, "err", err)
		}
	}
	return false, true
}

// 进展只写操作记录，不唤醒派发方，不带线程标题、错误原文或账号信息。范围外连状态也不记。
func (s *Service) recordReportWait(ctx context.Context, r db.ThreadReport, rec db.ThreadRecovery) error {
	q := s.st.Reader()
	to, err := q.GetThread(ctx, r.ReportTo)
	if err != nil || to.ArchivedAt != nil {
		return err
	}
	t, err := q.GetThread(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	if ok, err := s.reportCovered(ctx, to, t); err != nil || !ok {
		return err
	}
	at := time.UnixMilli(*rec.ResumeAt).UTC().Format("01-02 15:04 UTC")
	return s.st.Q.RecordThreadReportWait(ctx, db.RecordThreadReportWaitParams{
		ThreadID: r.ThreadID, Gen: r.Gen, RecoveryID: rec.ID, Revision: rec.Revision,
		Now: s.nowMs(), Summary: "仅记录进展：线程在等额度，约 " + at + " 接着做，不用重派。",
	})
}
