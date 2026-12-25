package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/recap"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 协调侧自己记着要投什么的几类自动消息（threads.AutoRefs）。编号都标识这一次的内容，不标识可以反复使用的行：回报用登记代号、
// 收件用行 id、提问结果用提问 id、事项通知用那次写入的 action。
const (
	// 三种收件的前缀相同，flushBotInbox 一次查全。受限与主动的不在输入框上方留副本：外面来的内容不能让主人一粘贴就成了他的话，
	// 主人没要求的也不必摆出来；没有确认处理时标在来源的运行记录上（inboxUnconfirmed）。
	sourceInbox           = "inbox"
	sourceInboxRestricted = "inbox-restricted"
	sourceInboxProactive  = "inbox-proactive"
	sourceReport          = "report"
	sourceQuestion        = "question"
	sourceItem            = "item"
)

// unconfirmedNote 记在运行记录的 error 上。
const unconfirmedNote = "没有确认助手处理 / not confirmed as handled by the assistant"

func (s *Service) autoSources() map[string]threads.AutoSource {
	inbox := threads.AutoSource{
		Settle: func(ctx context.Context, q *db.Queries, ids []string) error {
			now := s.nowMs()
			for _, id := range ids {
				if err := q.MarkAssistantInboxDelivered(ctx, db.MarkAssistantInboxDeliveredParams{DeliveredAt: &now, ID: id}); err != nil {
					return err
				}
			}
			return nil
		},
		Owed: func(ctx context.Context, q *db.Queries, ids []string) (bool, error) {
			n, err := q.CountOwedAssistantInbox(ctx, ids)
			return n == int64(len(ids)), err
		},
	}
	uncopied := inbox
	uncopied.Unconfirmed = s.inboxUnconfirmed
	report := threads.AutoSource{
		Settle: func(ctx context.Context, q *db.Queries, ids []string) error { return s.settleReport(ctx, q, ids[0]) },
		Owed: func(ctx context.Context, q *db.Queries, ids []string) (bool, error) {
			_, err := q.GetThreadReportByGen(ctx, ids[0])
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil // 被下一次派发换掉了
			}
			return err == nil, err
		},
	}
	question := threads.AutoSource{
		Settle: func(ctx context.Context, q *db.Queries, ids []string) error {
			now := s.nowMs()
			return q.MarkOwnerQuestionDelivered(ctx, db.MarkOwnerQuestionDeliveredParams{ID: ids[0], DeliveredAt: &now})
		},
		Owed: func(ctx context.Context, q *db.Queries, ids []string) (bool, error) {
			return q.OwnerQuestionMessageOwed(ctx, ids[0])
		},
	}
	action := func(ids []string) int64 {
		n, _ := strconv.ParseInt(strings.TrimPrefix(ids[0], itemMailTagPrefix), 10, 64)
		return n
	}
	item := threads.AutoSource{
		Settle: func(ctx context.Context, q *db.Queries, ids []string) error {
			return q.MarkWorkItemMailSent(ctx, action(ids))
		},
		Owed: func(ctx context.Context, q *db.Queries, ids []string) (bool, error) {
			return q.WorkItemMailOwed(ctx, action(ids))
		},
	}
	return map[string]threads.AutoSource{
		sourceInbox: inbox, sourceInboxRestricted: uncopied, sourceInboxProactive: uncopied,
		sourceReport: report, sourceQuestion: question, sourceItem: item,
	}
}

// settleReport 在 q 的事务里消费代号为 gen 的登记，并开始它的回话窗口（同 consume）；登记已不在时什么也不做。
func (s *Service) settleReport(ctx context.Context, q *db.Queries, gen string) error {
	r, err := q.GetThreadReportByGen(ctx, gen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.DeleteThreadReportGen(ctx, db.DeleteThreadReportGenParams{ThreadID: r.ThreadID, Gen: gen}); err != nil {
		return err
	}
	return q.ReleaseThreadReplyGrant(ctx, db.ReleaseThreadReplyGrantParams{ThreadID: r.ThreadID, ReplyTo: r.ReportTo, ReleasedAt: s.nowMs()})
}

// inboxUnconfirmed 把没有确认处理的受限、主动收件标在来源的运行记录上；只有受限的要通知主人。
func (s *Service) inboxUnconfirmed(ctx context.Context, q *db.Queries, ids []string) (notify bool, err error) {
	note, now := unconfirmedNote, s.nowMs()
	for _, id := range ids {
		r, err := q.GetAssistantInbox(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		notify = notify || r.Restricted == 1
		switch r.Kind {
		case "research":
			err = q.NoteResearchRun(ctx, db.NoteResearchRunParams{Note: &note, ID: r.SourceID})
		case inboxRecap:
			_, err = q.FinishRecapRun(ctx, db.FinishRecapRunParams{Status: recap.StatusFailed, Reason: recap.ReasonTurnError, FinishedAt: &now, ID: r.SourceID})
		default:
			err = q.NoteScheduleRun(ctx, db.NoteScheduleRunParams{Note: &note, ScheduleID: r.SourceID, ThreadID: &r.ThreadID, Before: r.CreatedAt})
		}
		if err != nil {
			return false, err
		}
	}
	return notify, nil
}

// keepReport 把不会再投的终态回报留在回报对象的输入框上方并消费登记，仍计入丢弃数，让回报对象也知道少了一条。对象已归档时只留、不
// 通知；线程已不在对象的范围内时不留，回报本来就不给它。text 为空表示还没来得及拼出正文。调用方持 repMu。
func (s *Service) keepReport(ctx context.Context, r db.ThreadReport, text string) {
	ctx = context.WithoutCancel(ctx)
	to, err := s.st.Q.GetThread(ctx, r.ReportTo)
	if err != nil {
		s.consume(ctx, r.ThreadID, r.Gen)
		return
	}
	t, err := s.st.Q.GetThread(ctx, r.ThreadID)
	if err == nil {
		if covered, cerr := s.reportCovered(ctx, to, t); cerr == nil && !covered {
			s.consume(ctx, r.ThreadID, r.Gen)
			return
		}
	}
	if text == "" {
		text = reportText(r.ThreadID, r.Gen, t.State, reportBody{Outcome: threads.TurnUnknown, Error: "the report could not be put together" + withheldHint})
	}
	archived := to.ArchivedAt != nil
	if err := s.th.KeepAuto(ctx, r.ReportTo, text, archived, func(q *db.Queries) error { return s.settleReport(ctx, q, r.Gen) }); err != nil {
		slog.Error("coord: 没送到的回报没能留给主人", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
		return
	}
	s.consume(ctx, r.ThreadID, r.Gen)
	if !archived {
		s.reportDropped(ctx, r.ReportTo, 1)
	}
}
