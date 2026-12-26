package recap

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 回顾的固定值。
const (
	// tickEvery 是 Run 循环检查到期的间隔；maintainEvery 是维护（丢失的运行、旧记录）的间隔。
	tickEvery     = time.Minute
	maintainEvery = time.Hour
	// firstWindow 是还没有送达过的 Bot 的时间窗；maxWindow 是时间窗的上限。
	firstWindow = 24 * time.Hour
	maxWindow   = 7 * 24 * time.Hour
	// LostAfter 之后仍是 queued 的运行记为 failed/lost；keepRuns 是运行记录的保留期。
	LostAfter = 25 * time.Hour
	keepRuns  = 30 * 24 * time.Hour
	// 到点的回顾因模型出错没写成时，隔 retryAfter 自动重试一次；过了 retryWithin（控制面停了很久）就不再补。
	retryAfter  = time.Hour
	retryWithin = 12 * time.Hour
	// unseenStop：连续这么多次送达都没被看过，就关掉回顾。
	unseenStop = 5
	// recentRuns 是 Get 返回的运行条数。
	recentRuns = 10
	// WorkdayMask 与 EveryDayMask 是常用的 days 位图（周一 = 1 … 周日 = 64）。
	WorkdayMask  = 31
	EveryDayMask = 127
)

// 运行的状态与原因（bot_recap_runs.status / reason）。
const (
	StatusQueued    = string(apigen.RecapQueued)
	StatusDelivered = string(apigen.RecapDelivered)
	StatusSkipped   = string(apigen.RecapSkipped)
	StatusSilent    = string(apigen.RecapSilent)
	StatusFailed    = string(apigen.RecapFailed)

	ReasonNoActivity     = "no_activity"
	ReasonPreviousQueued = "previous_queued"
	ReasonAutoPaused     = "auto_paused"
	ReasonExpired        = "expired"
	ReasonLost           = "lost"
	ReasonTurnError      = "turn_error"
	// ReasonAborted：那一段被停止了；ReasonInterrupted：agent 崩溃、重启打断或没有执行。都不由回顾重试。
	// ReasonRetry 标出自动重试的那次；它又没写成时记 ReasonRetryFailed，不再重试。
	ReasonAborted     = "aborted"
	ReasonInterrupted = "interrupted"
	ReasonRetry       = "retry"
	ReasonRetryFailed = "retry_failed"
)

// 错误码。
const (
	CodeNotFound        = "not_found"
	CodeArchived        = "bot_archived"
	CodeInvalid         = "invalid"
	CodeInvalidTimezone = "invalid_timezone"
)

// Error 是带错误码的失败（api 按码映射状态）。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, a ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Header 是回顾自动消息的头行信息（coord 拼成 `[Oryn daily recap <runId> · automatic] <start>–<end> (<tz>)`）。
type Header struct {
	RunID      string
	Start, End time.Time
	TZ         string
}

// Poster 把回顾交给 Bot 的主线（coord 实现）。
type Poster interface {
	// PostRecap 写一行受限的回顾收件（source_id = run id）并排投递；只入队，不改运行状态。
	PostRecap(ctx context.Context, botID string, h Header, facts json.RawMessage) error
	// PostRecapPaused 写一行不受限的收件，请主线用一句话告诉主人：连续几次没看，回顾已暂停。
	PostRecapPaused(ctx context.Context, botID, runID string, unseen int) error
}

// Config 是回顾服务的依赖。
type Config struct {
	Now     func() time.Time
	Poster  Poster
	Changed func() // 设置或运行变化（server 接 attention.changed）
}

// Service 是每日回顾。
type Service struct {
	cfg Config
	st  *store.Store
	mu  sync.Mutex // 一次只跑一个 Bot 的一次回顾（到点与手动触发互斥）
}

// New 建回顾服务。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

func (s *Service) changed() {
	if s.cfg.Changed != nil {
		s.cfg.Changed()
	}
}

// Run 每分钟跑一遍到点的 Bot，每小时维护一次，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	s.maintain(ctx)
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	maint := time.NewTicker(maintainEvery)
	defer maint.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-maint.C:
			s.maintain(ctx)
		}
	}
}

// tick 跑一遍到点的 Bot：每个跑一次（错过了也只补一次），再按现在算下次。
func (s *Service) tick(ctx context.Context) {
	nowMs := s.cfg.Now().UnixMilli()
	due, err := s.st.Q.ListDueRecapBots(ctx, &nowMs)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("recap: 读取到点的 Bot 失败", "err", err)
		}
		return
	}
	for _, b := range due {
		if _, err := s.run(ctx, settingsOf(b), string(apigen.RecapTriggerSchedule), ""); err != nil {
			slog.Warn("recap: 回顾失败", "bot", b.ID, "err", err)
		}
		// 按跑完后的设置算下次：这一次可能因连续没看而关掉了回顾
		st, err := s.load(ctx, b.ID)
		if err != nil {
			slog.Warn("recap: 读取设置失败", "bot", b.ID, "err", err)
			continue
		}
		if err := s.st.Q.SetBotRecapNext(ctx, db.SetBotRecapNextParams{RecapNextAt: s.nextFor(st, s.cfg.Now()), ID: b.ID}); err != nil {
			slog.Warn("recap: 写下次到点失败", "bot", b.ID, "err", err)
		}
	}
	retried := s.retry(ctx)
	if len(due) > 0 || retried {
		s.changed()
	}
}

// retry 给因模型出错没写成的到点回顾各补一次，返回有没有补。时间窗照常从上一次送达的终点算到现在，不漏也不重复。
func (s *Service) retry(ctx context.Context) bool {
	now := s.cfg.Now()
	since, before := now.Add(-retryWithin).UnixMilli(), now.Add(-retryAfter).UnixMilli()
	bots, err := s.st.Q.ListRecapRetryBots(ctx, db.ListRecapRetryBotsParams{Since: &since, Before: &before})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("recap: 读取要重试的回顾失败", "err", err)
		}
		return false
	}
	for _, b := range bots {
		if _, err := s.run(ctx, settingsOf(db.ListDueRecapBotsRow(b)), string(apigen.RecapTriggerSchedule), ReasonRetry); err != nil {
			slog.Warn("recap: 重试回顾失败", "bot", b.ID, "err", err)
		}
	}
	return len(bots) > 0
}

// maintain 把超过 LostAfter 仍是 queued 的运行记为 failed/lost，删掉保留期之前的运行记录。
func (s *Service) maintain(ctx context.Context) {
	now := s.cfg.Now()
	nowMs := now.UnixMilli()
	lost, err := s.st.Q.LoseStaleRecapRuns(ctx, db.LoseStaleRecapRunsParams{Now: &nowMs, Before: now.Add(-LostAfter).UnixMilli()})
	switch {
	case err != nil && ctx.Err() == nil:
		slog.Warn("recap: 处理丢失的运行失败", "err", err)
	case len(lost) > 0:
		for _, r := range lost {
			slog.Warn("recap: 回顾超过 25 小时没有结果，记为丢失", "run", r.ID, "bot", r.BotID)
		}
		s.changed()
	}
	if err := s.st.Q.TrimRecapRuns(ctx, now.Add(-keepRuns).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("recap: 清理旧运行记录失败", "err", err)
	}
}

// settings 是一个 Bot 的回顾设置。
type settings struct {
	botID    string
	archived bool
	enabled  bool
	minute   int
	days     int
	tz       string
	nextAt   *int64
}

func settingsOf(b db.ListDueRecapBotsRow) settings {
	return settings{botID: b.ID, archived: b.ArchivedAt != nil, enabled: b.RecapEnabled == 1, minute: int(b.RecapMinute),
		days: int(b.RecapDays), tz: b.RecapTz, nextAt: b.RecapNextAt}
}

func (s *Service) load(ctx context.Context, botID string) (settings, error) {
	b, err := s.st.Q.GetBotRecap(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return settings{}, errf(CodeNotFound, "bot %q not found", botID)
	}
	if err != nil {
		return settings{}, err
	}
	return settingsOf(db.ListDueRecapBotsRow(b)), nil
}

// location 返回设置的时区；不认识时退回 UTC（库里只存校验过的值）。
func (st settings) location() *time.Location {
	loc, err := time.LoadLocation(st.tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// nextFor 返回 now 之后第一个到点的时刻（UTC 毫秒）；关着或已归档时 nil。
func (s *Service) nextFor(st settings, now time.Time) *int64 {
	if !st.enabled || st.archived {
		return nil
	}
	t, ok := NextAt(now, st.minute, st.days, st.location())
	if !ok {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

// NextAt 返回 now 之后第一个落在 days 位图里、本地时刻为 minute 的时间。夏令时跳过的时刻按 time.Date 的规范化取它之后
// 的那个时刻；同一天只取一次。
func NextAt(now time.Time, minute, days int, loc *time.Location) (time.Time, bool) {
	if days&EveryDayMask == 0 {
		return time.Time{}, false
	}
	local := now.In(loc)
	for d := 0; d <= 7; d++ {
		day := local.AddDate(0, 0, d)
		bit := 1 << ((int(day.Weekday()) + 6) % 7)
		if days&bit == 0 {
			continue
		}
		t := time.Date(day.Year(), day.Month(), day.Day(), minute/60, minute%60, 0, 0, loc)
		if t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
}

// Get 返回 Bot 的回顾设置与最近的运行。
func (s *Service) Get(ctx context.Context, botID string) (apigen.BotRecap, error) {
	st, err := s.load(ctx, botID)
	if err != nil {
		return apigen.BotRecap{}, err
	}
	return s.view(ctx, st)
}

func (s *Service) view(ctx context.Context, st settings) (apigen.BotRecap, error) {
	runs, err := s.st.Q.ListRecapRuns(ctx, db.ListRecapRunsParams{BotID: st.botID, Lim: recentRuns})
	if err != nil {
		return apigen.BotRecap{}, err
	}
	out := apigen.BotRecap{Enabled: st.enabled, Minute: st.minute, Days: st.days, Timezone: st.tz, Runs: make([]apigen.BotRecapRun, 0, len(runs))}
	if st.enabled && !st.archived {
		out.NextAt = st.nextAt
	}
	for _, r := range runs {
		out.Runs = append(out.Runs, RunToAPI(r))
	}
	return out, nil
}

// Jobs 返回每个未归档 Bot 的每日回顾作业概况（M55 系统后台作业总览）。只读。
func (s *Service) Jobs(ctx context.Context) ([]apigen.SystemJob, error) {
	bots, err := s.st.Q.ListRecapBots(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.SystemJob, 0, len(bots))
	for _, b := range bots {
		j := apigen.SystemJob{ID: "recap:" + b.ID, Kind: apigen.SystemJobRecap, BotID: new(b.ID), Enabled: b.RecapEnabled != 0}
		if j.Enabled {
			j.NextRunAt = b.RecapNextAt
		}
		runs, err := s.st.Q.ListRecapRuns(ctx, db.ListRecapRunsParams{BotID: b.ID, Lim: 1})
		if err != nil {
			return nil, err
		}
		if len(runs) > 0 {
			r := runs[0]
			status := apigen.SystemJobLastOk
			switch r.Status {
			case StatusQueued:
				status = apigen.SystemJobLastRunning
			case StatusFailed:
				status = apigen.SystemJobLastFailed
			}
			detail := r.Status
			if r.Reason != "" {
				detail += ": " + r.Reason
			}
			j.LastRunAt, j.LastStatus, j.LastDetail = new(r.CreatedAt), &status, &detail
		}
		out = append(out, j)
	}
	return out, nil
}

// Put 写 Bot 的回顾设置，按新设置重算下次到点。
func (s *Service) Put(ctx context.Context, botID string, in apigen.BotRecapInput) (apigen.BotRecap, error) {
	st, err := s.load(ctx, botID)
	if err != nil {
		return apigen.BotRecap{}, err
	}
	if st.archived {
		return apigen.BotRecap{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	if in.Minute < 0 || in.Minute > 1439 {
		return apigen.BotRecap{}, errf(CodeInvalid, "minute must be between 0 and 1439")
	}
	if in.Days < 1 || in.Days > EveryDayMask {
		return apigen.BotRecap{}, errf(CodeInvalid, "days must be between 1 and %d", EveryDayMask)
	}
	if in.Timezone == "" || in.Timezone == "Local" {
		return apigen.BotRecap{}, errf(CodeInvalidTimezone, "timezone is required")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return apigen.BotRecap{}, errf(CodeInvalidTimezone, "unknown timezone %q", in.Timezone)
	}
	st.enabled, st.minute, st.days, st.tz = in.Enabled, in.Minute, in.Days, in.Timezone
	st.nextAt = s.nextFor(st, s.cfg.Now())
	var enabled int64
	if st.enabled {
		enabled = 1
	}
	if _, err := s.st.Q.SetBotRecap(ctx, db.SetBotRecapParams{
		RecapEnabled: enabled, RecapMinute: int64(st.minute), RecapDays: int64(st.days), RecapTz: st.tz, RecapNextAt: st.nextAt, ID: botID,
	}); err != nil {
		return apigen.BotRecap{}, err
	}
	s.changed()
	return s.view(ctx, st)
}

// RunNow 立即回顾一次（`POST bots/{id}/recap/run`）：不看开关，不改下次到点。
func (s *Service) RunNow(ctx context.Context, botID string) (apigen.BotRecapRun, error) {
	st, err := s.load(ctx, botID)
	if err != nil {
		return apigen.BotRecapRun{}, err
	}
	if st.archived {
		return apigen.BotRecapRun{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	r, err := s.run(ctx, st, string(apigen.RecapTriggerManual), "")
	if err != nil {
		return apigen.BotRecapRun{}, err
	}
	s.changed()
	return RunToAPI(r), nil
}

// run 跑一次回顾，返回这次的运行记录：上一次还在 queued → skipped/previous_queued；窗口里没有活动 → skipped/no_activity；
// 到点触发且连续 unseenStop 次送达都没被看过 → 关掉回顾、请主线告诉主人（skipped/auto_paused）；否则写 queued 再入队，
// 入队失败记 failed。note 是排队时写的原因（重试为 ReasonRetry）。时间窗从上一次送达的终点算起（没有则最近 24 小时，之前有没写成的从那一段算起），至多 7 天。
func (s *Service) run(ctx context.Context, st settings, trigger, note string) (db.BotRecapRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	loc := st.location()
	start := now.Add(-firstWindow)
	// 还没有送达过时，从第一次没写成的那段算起，重试与下一次才不漏
	if at, err := s.st.Q.FirstFailedRecapStart(ctx, st.botID); err != nil {
		return db.BotRecapRun{}, err
	} else if at > 0 && at < start.UnixMilli() {
		start = time.UnixMilli(at)
	}
	if end, err := s.st.Q.LastDeliveredRecapEnd(ctx, st.botID); err == nil {
		start = time.UnixMilli(end)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return db.BotRecapRun{}, err
	}
	if start.Before(now.Add(-maxWindow)) {
		start = now.Add(-maxWindow)
	}
	run := db.InsertRecapRunParams{
		ID: ids.New("brr"), BotID: st.botID, Trigger: trigger, WindowStart: start.UnixMilli(), WindowEnd: now.UnixMilli(),
		Refs: "[]", CreatedAt: now.UnixMilli(),
	}
	finish := func(status, reason string) (db.BotRecapRun, error) {
		ms := now.UnixMilli()
		run.Status, run.Reason, run.FinishedAt = status, reason, &ms
		if err := s.st.Q.InsertRecapRun(ctx, run); err != nil {
			return db.BotRecapRun{}, err
		}
		return s.st.Q.GetRecapRun(ctx, run.ID)
	}
	queued, err := s.st.Q.CountQueuedRecapRuns(ctx, st.botID)
	if err != nil {
		return db.BotRecapRun{}, err
	}
	if queued > 0 {
		return finish(StatusSkipped, ReasonPreviousQueued)
	}
	facts, err := Gather(ctx, s.st.Q, st.botID, start, now, loc)
	if err != nil {
		return db.BotRecapRun{}, err
	}
	if !facts.Active() {
		return finish(StatusSkipped, ReasonNoActivity)
	}
	if trigger == string(apigen.RecapTriggerSchedule) {
		if stop, err := s.unseen(ctx, st.botID); err != nil {
			return db.BotRecapRun{}, err
		} else if stop {
			return s.pause(ctx, st, finish)
		}
	}
	body, err := facts.Encode()
	if err != nil {
		return db.BotRecapRun{}, err
	}
	refs, err := json.Marshal(facts.Refs())
	if err != nil {
		return db.BotRecapRun{}, err
	}
	run.Status, run.Reason, run.FactsBytes, run.Refs = StatusQueued, note, int64(len(body)), string(refs)
	if err := s.st.Q.InsertRecapRun(ctx, run); err != nil {
		return db.BotRecapRun{}, err
	}
	if err := s.cfg.Poster.PostRecap(ctx, st.botID, Header{RunID: run.ID, Start: start, End: now, TZ: loc.String()}, body); err != nil {
		ms := s.cfg.Now().UnixMilli()
		if _, ferr := s.st.Q.FinishRecapRun(ctx, db.FinishRecapRunParams{Status: StatusFailed, Reason: errorCode(err), FinishedAt: &ms, ID: run.ID}); ferr != nil {
			slog.Warn("recap: 记录入队失败失败", "run", run.ID, "err", ferr)
		}
	}
	return s.st.Q.GetRecapRun(ctx, run.ID)
}

// unseen 报告最近 unseenStop 次送达是否都没被看过。
func (s *Service) unseen(ctx context.Context, botID string) (bool, error) {
	rows, err := s.st.Q.ListDeliveredRecapRuns(ctx, db.ListDeliveredRecapRunsParams{BotID: botID, Lim: unseenStop})
	if err != nil || len(rows) < unseenStop {
		return false, err
	}
	for _, r := range rows {
		if r.SeenAt != nil {
			return false, nil
		}
	}
	return true, nil
}

// pause 关掉 Bot 的回顾，记一次 skipped/auto_paused，并请主线告诉主人。
func (s *Service) pause(ctx context.Context, st settings, finish func(status, reason string) (db.BotRecapRun, error)) (db.BotRecapRun, error) {
	if _, err := s.st.Q.SetBotRecap(ctx, db.SetBotRecapParams{
		RecapEnabled: 0, RecapMinute: int64(st.minute), RecapDays: int64(st.days), RecapTz: st.tz, ID: st.botID,
	}); err != nil {
		return db.BotRecapRun{}, err
	}
	r, err := finish(StatusSkipped, ReasonAutoPaused)
	if err != nil {
		return r, err
	}
	slog.Info("recap: 连续几次送达都没被看过，已暂停", "bot", st.botID, "times", unseenStop)
	if err := s.cfg.Poster.PostRecapPaused(ctx, st.botID, r.ID, unseenStop); err != nil {
		slog.Warn("recap: 告知暂停失败", "bot", st.botID, "err", err)
	}
	return r, nil
}

// errorCode 取带码错误的码，其余记 post_failed。
func errorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return "post_failed"
}

// RunToAPI 把一行运行记录转成接口形状。
func RunToAPI(r db.BotRecapRun) apigen.BotRecapRun {
	out := apigen.BotRecapRun{
		ID: r.ID, BotID: r.BotID, Trigger: apigen.BotRecapRunTrigger(r.Trigger), WindowStart: r.WindowStart, WindowEnd: r.WindowEnd,
		Status: apigen.BotRecapRunStatus(r.Status), MainMessageID: r.MainMessageID, CreatedAt: r.CreatedAt, DeliveredAt: r.DeliveredAt,
		SeenAt: r.SeenAt,
	}
	if r.Reason != "" {
		out.Reason = &r.Reason
	}
	if r.Content != nil {
		var c apigen.RecapContent
		if json.Unmarshal([]byte(*r.Content), &c) == nil {
			out.Content = &c
		}
	}
	return out
}
