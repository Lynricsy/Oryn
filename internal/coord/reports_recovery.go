package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

var errReportPending = errors.New("thread recovery pending")

// reportRecovery 查当前派发能不能结算。等待期内原来的 TurnEnded 只说明第一次尝试结束了，
// 接续没有新的派发标签；之后同重启一样，按原登记和活动分支上的投递证据找结果。
func (s *Service) reportRecovery(ctx context.Context, r db.ThreadReport) (stop *threads.TurnEvent, wait bool) {
	if !s.th.RecoveryEnabled() {
		return nil, false
	}
	rec, err := s.st.Reader().GetRecoveryCard(ctx, r.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false
	}
	if err == nil {
		if rec.DueAt == nil {
			stop, err = s.reportRecoveryStop(ctx, r, rec)
			if err == nil {
				return stop, false
			}
		} else if r.Phase != phaseWaiting && r.Phase != phaseLate {
			return nil, false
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
	return nil, true
}

// 主人操作留下的是展示卡，不再有到期时间，也可能没有尝试次数。核实额度时还没有进展记录，
// 只能按这份派发的写出记录核对卡上的失败条目，同一个收件方可能在同一毫秒换了派发。
func (s *Service) reportRecoveryStop(ctx context.Context, r db.ThreadReport, rec db.ThreadRecovery) (*threads.TurnEvent, error) {
	if rec.Phase != "stopped" || rec.Since < r.RequestedAt || r.ReportedAt != nil && rec.Since > *r.ReportedAt {
		return nil, nil
	}
	var why string
	switch rec.Reason {
	case "owner_stopped":
		why = "主人停止了等待额度"
	case "owner_took_over":
		why = "主人已接手，线程不再等待额度"
	case "disabled":
		why = "主人关闭了自动接续，线程不再等待额度"
	default:
		if rec.Attempt == 0 && rec.ResumeAt == nil {
			return nil, nil
		}
		return &threads.TurnEvent{ThreadID: r.ThreadID, Status: threads.TurnError, HasText: true, Error: "任务已停下，没能接着做"}, nil
	}
	var matched bool
	err := s.st.ReadDB.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM coord_actions WHERE id='cac_' || substr(?,5)
		AND actor_thread_id=? AND target_thread_id=? AND ts>=?
	)`, r.Gen, r.ThreadID, r.ReportTo, rec.Since).Scan(&matched)
	if err == nil && !matched {
		matched, err = s.th.RecoveryFailureMatches(ctx, &rec, r.Gen)
	}
	if err != nil || !matched {
		return nil, err
	}
	return &threads.TurnEvent{ThreadID: r.ThreadID, Status: threads.TurnAborted, Stop: threads.Stopper{Kind: threads.StoppedByOwner},
		HasText: true, Error: why + "。除非主人要求，否则不要重派。"}, nil
}

// 进展只写操作记录，不唤醒派发方，不带线程标题、错误原文或账号信息。范围外连状态也不记。
func (s *Service) recordReportWait(ctx context.Context, r db.ThreadReport, rec db.ThreadRecovery) error {
	q := s.st.Reader()
	// 同一线程上尚未写出的另一份派发不属于这次等待，不能给它留下停止凭据。
	n, err := q.CountWaitingTaggedSends(ctx, db.CountWaitingTaggedSendsParams{ThreadID: r.ThreadID, Tag: r.Gen})
	if err != nil || n != 0 {
		return err
	}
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
