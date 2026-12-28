package coord

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// 守门人（M42 S3）：Bot 对外部世界的动作（MCP tools/call、对外类 oryn 操作）执行前由 GateReview 组装审查输入、
// 查库算出限额与重试 / 坚持 / 冷却等事实，交给 gate.Service.Decide 判定，再按结论放行、回给 Bot、出卡或排队。
// 每次判定写一行 gate_reviews；只有拦下、出卡、主人作答与熔断写 coord_actions（动作 gate_review）。
//
// 卡片沿用确认卡（assistant_confirmations，action = gate_review，帧为 select）：与其它确认卡共用每对话 5 张上限、
// 24 小时过期与重启恢复；每个 Bot 只亮一张，其余在 gate_reviews 里排队（outcome = queued），作答或过期后亮出下一张。

// actionGateReview 是守门人卡的确认动作名，也是操作记录的动作名。
const actionGateReview = string(apigen.ActionGateReview)

// 守门人的固定值。
const (
	// gateRetryWindow：同一对话这么久内放行过同一指纹，重试直接放行（判定流程第 6 步末项）。
	gateRetryWindow = 10 * time.Minute
	// gateInsistWindow：同一对话这么久内同一指纹被审查拦下过，再提就出卡（第 7 步）。
	gateInsistWindow = 30 * time.Minute
	// gateBreakConsecutive / gateBreakTotal：一个回合里连续 / 累计这么多次被审查拦下就熔断。
	gateBreakConsecutive = 3
	gateBreakTotal       = 10
	// gateResultMax 是批准后执行结果回到对话时的字数上限。
	gateResultMax = 4000
	// gateAllowMax 是允许说明的条数上限：满了「批准并记住」只批准一次。
	gateAllowMax = 50
	// gateToolTextMax 是本回合工具结果纯文本（只用于来源比对）的字数上限。
	gateToolTextMax = 256 << 10
	// gateCardArgsMax 是卡面参数全文的上限（与引擎的卡面上限一致：超出时卡只给「拒绝」）。
	gateCardArgsMax = 16 << 10
)

// 卡上的选项文字（「批准并记住」的选项文字就是那句允许说明）。
const (
	gateOptApprove = "Approve once"
	gateOptDeny    = "Deny"
)

// gateHeader 是守门人自动消息（作答结果、过期、亮不出卡）的头行前缀；gateStopHeader 是熔断通知的头行（系统通知：它开启的
// 回合不做承诺核查）。
const (
	gateHeader     = "[Oryn gate · automatic]"
	gateStopHeader = "[Oryn gate stop · automatic]"
)

// GateVerdict 是 GateReview 给调用方的结论。
type GateVerdict string

const (
	// GateRun 放行：调用方执行动作，执行成功后调用 GateResult.Done。
	GateRun GateVerdict = "run"
	// GateReply 不执行：把 Text 作为失败的工具结果回给 Bot（拦下、拒绝、出不了卡、守门人自身故障）。
	GateReply GateVerdict = "reply"
	// GateHeld 不执行：已出卡或排队，Text 告诉 Bot 等主人；主人批准后由 OnGateExec 登记的执行器执行，结果作为自动消息回到对话。
	GateHeld GateVerdict = "held"
)

// GateCall 是一次待审动作（S4 的 MCP 代理与 S5 的 oryn 面调用）。
type GateCall struct {
	// ThreadID 是发起动作的助手对话。
	ThreadID string
	// OwnerTurn：主人亲发的回合（threads.HostToolCall.OwnerTurn 的口径）。
	OwnerTurn bool
	// TurnTag：判定时该对话当前回合实际在执行的投递标签（threads.HostToolCall.TurnTag 的口径）；出卡时据它定房间（M46），
	// 存进卡面的 roomId，排队的卡亮出时沿用。空 = 归属不明。
	TurnTag string
	// Research、Variant 是控制面报回的研究员角色与 agent 启动变体（threads.HostToolCall 同名字段）：受限主线与研究员对话出不了卡。
	Research, Variant string
	Surface           gate.Surface
	// Target：MCP 为 `<服务器名>/<工具名>`，oryn 为 operationId。
	Target string
	// Args 是动作参数（JSON 对象）。
	Args json.RawMessage
	// Annotations 是 MCP 工具注解；nil = 取不到（按缺注解处理）。oryn 面为 nil。
	Annotations *mcpprobe.Annotations
	// ResearchTool：工具在主人勾选的研究可用清单里。
	ResearchTool bool
	// Request 是重放所需的原始请求（各面自定格式），批准后交给执行器。不含密钥时原样存进 gate_reviews.request；含密钥时
	// 记录里只有脱敏形式，原文加密另存（gate_secret.go）。
	Request json.RawMessage
}

// GateResult 是 GateReview 的结论。
type GateResult struct {
	Verdict GateVerdict
	// Text 是给 Bot 的英文说明（GateRun 时为空）。
	Text string
	// ReviewID 是这次判定的 gate_reviews.id（守门人自身故障、没写成记录时为空）。
	ReviewID string
	// Decision 是引擎的结论（守门人自身故障时为零值）。
	Decision gate.Decision
	// Done 在 GateRun 时非 nil：动作执行成功后调用一次（对外消息据此把收件人记进 gate_recipients）；执行失败不调。
	Done func(ctx context.Context)
}

// GateExec 执行一次主人在卡上批准的动作（review.Request 是 GateCall.Request 原文，可能含密钥，不能写进日志或记录），返回给
// Bot 看的结果文本。
type GateExec func(ctx context.Context, review db.GateReview) (string, error)

// gateKeeper 是守门人的进程内状态。
type gateKeeper struct {
	// svc 是审查引擎（SetGate 设置）；nil 时用没有模型的引擎，审查一律按「审查失败」出卡。
	svc *gate.Service
	// box 加密待批请求的原文（SetGateSealer 设置）。
	box *secrets.Box
	// mu 保护 execs 与 breakers。
	mu    sync.Mutex
	execs map[gate.Surface]GateExec
	// breakers 是各对话本回合的熔断计数（回合结束时删除）。
	breakers map[string]*gateBreaker
	// queueMu 串行化「是否已有亮着的卡 → 排队或亮卡」，保证每个 Bot 至多亮一张。
	queueMu sync.Mutex
	// changed 在守门人设置写入后调用（OnGateChanged 设置，广播 assistant.gate.changed）；nil = 不通知。
	changed func()
}

// gateBreaker 是一个对话本回合的拦下计数：consecutive 遇放行清零，tripped 后本回合不再重复中止。
type gateBreaker struct {
	consecutive, total int
	tripped            bool
}

// SetGate 设置守门人的审查引擎；须在服务对外可用之前调用。
func (s *Service) SetGate(svc *gate.Service) { s.keeper.svc = svc }

// OnGateChanged 登记守门人设置写入后的通知（设置接口整体替换、「批准并记住」追加允许说明）；须在服务对外可用之前调用。
func (s *Service) OnGateChanged(fn func()) { s.keeper.changed = fn }

func (s *Service) gateChanged() {
	if s.keeper.changed != nil {
		s.keeper.changed()
	}
}

// OnGateExec 登记 surface 上主人批准后的执行器（S4 MCP 重放、S5 oryn 操作）；须在服务对外可用之前调用。
// 没有登记执行器的面，批准后按执行失败处理。
func (s *Service) OnGateExec(surface gate.Surface, fn GateExec) {
	s.keeper.mu.Lock()
	defer s.keeper.mu.Unlock()
	if s.keeper.execs == nil {
		s.keeper.execs = map[gate.Surface]GateExec{}
	}
	s.keeper.execs[surface] = fn
}

func (s *Service) gateExec(surface gate.Surface) GateExec {
	s.keeper.mu.Lock()
	defer s.keeper.mu.Unlock()
	return s.keeper.execs[surface]
}

func (s *Service) gateEngine() *gate.Service {
	if s.keeper.svc != nil {
		return s.keeper.svc
	}
	return gate.New(gate.Config{})
}

// ---- 设置 ----

// ReadGateSettings 读守门人设置（gate_settings 单行）；没有行时为缺省（auto 档）。JSON 字段解析失败的按空处理，
// 不认识的模式按 auto。写入与校验（条数、长度上限）在设置接口里做。
func ReadGateSettings(ctx context.Context, q *db.Queries) (gate.Settings, error) {
	row, err := q.GetGateSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return gate.Settings{Mode: gate.ModeAuto}, nil
	}
	if err != nil {
		return gate.Settings{}, err
	}
	st := gate.Settings{
		Mode:                         gate.Mode(row.Mode),
		QuotaHourly:                  int(row.QuotaHourly),
		QuotaNewRecipientsDaily:      int(row.QuotaNewRecipientsDaily),
		QuotaPerMessage:              int(row.QuotaPerMessage),
		TotalQuotaHourly:             int(row.QuotaTotalHourly),
		TotalQuotaNewRecipientsDaily: int(row.QuotaTotalNewRecipientsDaily),
		BulkDeleteThreshold:          int(row.BulkDeleteThreshold),
		Environment:                  row.Environment,
	}
	if lang, err := q.GetOwnerLanguage(ctx); err == nil {
		st.Language = lang
	}
	switch st.Mode {
	case gate.ModeAsk, gate.ModeAuto, gate.ModeAllow:
	default:
		st.Mode = gate.ModeAuto
	}
	lenient(row.ToolRules, &st.ToolRules)
	lenient(row.UntrustedServers, &st.UntrustedServers)
	lenient(row.Identities, &st.Identities)
	lenient(row.AllowInstructions, &st.AllowInstructions)
	lenient(row.BlockInstructions, &st.BlockInstructions)
	return st, nil
}

// lenient 把 JSON 解进 *v；解析失败时 *v 置零值。
func lenient[T any](raw string, v *T) {
	if json.Unmarshal([]byte(raw), v) != nil {
		var zero T
		*v = zero
	}
}

// ---- 判定 ----

// gateContext 是从对话转录与库里取出的审查上下文。
type gateContext struct {
	trusted []gate.TrustedItem
	// ownerTS 是扫描窗口里主人亲发消息的时间（毫秒，旧到新），用于被拒冷却。
	ownerTS []int64
	// toolText 是本回合工具结果的纯文本。
	toolText string
	// trigger 是卡面的触发来源。
	trigger gateTrigger
	// ownerSchedule / scheduleID：回合由主人建的定时触发（Request 的同名字段）；runSchedule 是触发本回合的定时（任何人建的），
	// 记进 gate_reviews.schedule_id，同一定时至多一张待批卡。
	ownerSchedule bool
	scheduleID    string
	runSchedule   string
}

// gateTrigger 是卡面的「触发来源」：owner 主人亲发；schedule 定时（附 id 与名字）；automatic 其它自动消息（label 是它的头行）。
type gateTrigger struct {
	Kind         string `json:"kind"`
	ScheduleID   string `json:"scheduleId,omitempty"`
	ScheduleName string `json:"scheduleName,omitempty"`
	Label        string `json:"label,omitempty"`
}

// GateReview 审一次待审动作并按结论处理（计划「方案 3」）：组装审查输入与查库事实，调 Decide，写 gate_reviews，
// 拦下计入熔断，出卡时按 Bot 排队或亮卡。守门人自身出错（读库失败等）时不执行，回给 Bot。
func (s *Service) GateReview(ctx context.Context, call GateCall) GateResult {
	res, err := s.gateReview(ctx, call)
	if err != nil {
		slog.Warn("coord: 守门人判定失败", "thread", call.ThreadID, "target", call.Target, "err", err)
		return GateResult{Verdict: GateReply, Text: "Not run: the gate could not check this action (" + errMessage(err) +
			"). Try again later; if it keeps failing, tell the owner."}
	}
	return res
}

func (s *Service) gateReview(ctx context.Context, call GateCall) (GateResult, error) {
	// M44：Bot 取对话所属的 Bot（没有 bot_id 的线程按主 Bot），指纹、记录、队列与限额随之按 Bot 分
	bot, err := s.threadBot(ctx, call.ThreadID)
	if err != nil {
		return GateResult{}, err
	}
	th, err := s.st.Q.GetThread(ctx, call.ThreadID)
	if err != nil {
		return GateResult{}, err
	}
	st, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		return GateResult{}, err
	}
	red, err := s.gateRedactor(ctx, call.ThreadID)
	if err != nil {
		return GateResult{}, err
	}
	fp, err := gate.Fingerprint(bot.ID, call.Surface, call.Target, call.Args)
	if err != nil {
		// 参数读不了：引擎出 deny_only 卡；指纹按原文算，同样的坏参数仍能被识别为同一动作
		sum := sha256.Sum256(append([]byte(string(call.Surface)+"\x00"+call.Target+"\x00"), call.Args...))
		fp = "raw:" + hex.EncodeToString(sum[:])
	}
	gc, err := s.gateContextOf(ctx, th, call.OwnerTurn)
	if err != nil {
		return GateResult{}, err
	}
	now := s.nowMs()
	req := gate.Request{
		BotID: bot.ID, ThreadID: call.ThreadID, Surface: call.Surface, Target: call.Target, Args: call.Args,
		Annotations: call.Annotations, ResearchTool: call.ResearchTool, OwnerTurn: call.OwnerTurn,
		OwnerSchedule: gc.ownerSchedule, ScheduleID: gc.scheduleID, Trusted: gc.trusted, ToolResultText: gc.toolText,
		Redactor: red,
	}
	if err := s.gateFacts(ctx, &req, fp, gc, now); err != nil {
		return GateResult{}, err
	}

	d := s.gateEngine().Decide(ctx, st, req)
	// 以下只用脱敏后的内容：记录、卡面、操作记录与回给 Bot 的说明
	recipients := gateRecipients(d, red)
	d = maskDecision(d, red)
	gc.trigger.Label, gc.trigger.ScheduleName = red.Text(gc.trigger.Label), red.Text(gc.trigger.ScheduleName)
	call.Args, _ = red.RawJSON(call.Args)
	var original json.RawMessage
	if masked, changed := red.RawJSON(call.Request); changed {
		original = call.Request
		call.Request = json.RawMessage(jsonText(maskedGateRequest{Sealed: true, Masked: masked}))
	}

	row := db.InsertGateReviewParams{
		ID: ids.New("grv"), BotID: bot.ID, ThreadID: call.ThreadID, Surface: string(call.Surface), Target: call.Target,
		Fingerprint: fp, Request: string(call.Request), Path: string(d.Path), Stage: int64(d.Stage),
		LatencyMs: d.Latency.Milliseconds(), Model: d.Model, Reason: d.Reason, Card: "{}", AuthorizedBy: "[]",
		OwnerTurn: call.OwnerTurn, CreatedAt: now,
	}
	if row.Request == "" {
		row.Request = "{}"
	}
	if d.Outbound {
		row.Recipients, row.NewRecipients = int64(d.Audience.Recipients), int64(d.Audience.New)
	}
	if d.Assessment != nil {
		v := jsonText(d.Assessment)
		row.Verdict = &v
	}
	if len(d.AuthorizedBy) > 0 {
		row.AuthorizedBy = jsonText(d.AuthorizedBy)
	}
	if gc.runSchedule != "" {
		row.ScheduleID = &gc.runSchedule
	}
	res := GateResult{ReviewID: row.ID, Decision: d}

	switch d.Outcome {
	case gate.OutcomeAllow:
		row.Outcome = "allowed"
		if d.Path == gate.PathSkipped || d.Path == gate.PathRetryAllowed {
			row.Outcome = "skipped"
		}
		if err := s.st.Q.InsertGateReview(ctx, row); err != nil {
			return GateResult{}, err
		}
		s.gateAllowed(call.ThreadID)
		res.Verdict, res.Done = GateRun, func(ctx context.Context) { s.recordRecipients(ctx, bot.ID, recipients) }
		return res, nil
	case gate.OutcomeBlock:
		row.Outcome = "blocked"
		if err := s.st.Q.InsertGateReview(ctx, row); err != nil {
			return GateResult{}, err
		}
		s.auditGate(ctx, call.ThreadID, false, gc.runSchedule, "blocked", call, d.Reason, nil)
		s.gateBlocked(ctx, call.ThreadID)
		res.Verdict, res.Text = GateReply, gateBlockText(d.Reason)
		return res, nil
	case gate.OutcomeDeny:
		row.Outcome = "refused"
		if err := s.st.Q.InsertGateReview(ctx, row); err != nil {
			return GateResult{}, err
		}
		res.Verdict, res.Text = GateReply, "Not run. "+d.Reason
		return res, nil
	}

	// 出卡
	card := s.gateCardOf(call, d, req, gc)
	card.Recipients = recipients
	card.RoomID = s.roomTurnOf(ctx, call.ThreadID, call.OwnerTurn, call.TurnTag).roomID
	row.Card = jsonText(card)
	return s.gateCard(ctx, call, th, row, original, res)
}

// maskDecision 遮掉结论里来自参数或上游错误的文字；判官的输出来自脱敏后的输入。
func maskDecision(d gate.Decision, red *redact.Redactor) gate.Decision {
	d.Reason, d.ReviewError = red.Text(d.Reason), red.Text(d.ReviewError)
	d.Targets = slices.Clone(d.Targets)
	for i := range d.Targets {
		d.Targets[i].Value = red.Text(d.Targets[i].Value)
	}
	return d
}

// gateFacts 查库算出 Request 里需要查库的事实：已发地址、限额计数、被拒冷却、重试放行、坚持重提与对话里是否有卡亮着。
func (s *Service) gateFacts(ctx context.Context, r *gate.Request, fp string, gc gateContext, now int64) error {
	q := s.st.Q
	if addrs, err := gate.RecipientValues(r.Args); err == nil && len(addrs) > 0 {
		// gate_recipients 里存的是脱敏后的地址（地址本身就是密钥时）：按脱敏形式查，再换回原值与参数比对
		masked := make([]string, len(addrs))
		for i, a := range addrs {
			masked[i] = r.Redactor.Text(a)
		}
		sent, err := q.ListGateRecipients(ctx, db.ListGateRecipientsParams{BotID: r.BotID, Addresses: masked})
		if err != nil {
			return err
		}
		for i, a := range addrs {
			if slices.Contains(sent, masked[i]) {
				r.SentAddresses = append(r.SentAddresses, a)
			}
		}
	}
	hourAgo, dayStart := now-time.Hour.Milliseconds(), s.gateDayStart(ctx)
	n, err := q.CountOutboundSince(ctx, db.CountOutboundSinceParams{BotID: r.BotID, Since: hourAgo})
	if err != nil {
		return err
	}
	r.SentLastHour = int(n)
	n, err = q.CountNewRecipientsSince(ctx, db.CountNewRecipientsSinceParams{BotID: r.BotID, Since: dayStart})
	if err != nil {
		return err
	}
	r.NewRecipientsToday = int(n)
	// 所有 Bot 合计（M44 总上限）
	if n, err = q.CountOutboundSinceAll(ctx, hourAgo); err != nil {
		return err
	}
	r.SentLastHourAll = int(n)
	if n, err = q.CountNewRecipientsSinceAll(ctx, dayStart); err != nil {
		return err
	}
	r.NewRecipientsTodayAll = int(n)

	last := func(since int64, outcomes ...string) (db.GateReview, bool, error) {
		rv, err := q.LastGateReviewByFingerprint(ctx, db.LastGateReviewByFingerprintParams{
			ThreadID: r.ThreadID, Fingerprint: fp, Since: since, Outcomes: outcomes,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return rv, false, nil
		}
		return rv, err == nil, err
	}
	// 被拒冷却：最近一次主人在卡上拒绝之后，主人还没有亲发过消息
	if rv, ok, err := last(0, "denied"); err != nil {
		return err
	} else if ok {
		at := rv.CreatedAt
		if rv.DecidedAt != nil {
			at = *rv.DecidedAt
		}
		r.CoolingDown = !slices.ContainsFunc(gc.ownerTS, func(ts int64) bool { return ts > at })
	}
	if _, ok, err := last(now-gateRetryWindow.Milliseconds(), "allowed", "skipped", "approved"); err != nil {
		return err
	} else {
		r.RecentlyAllowed = ok
	}
	if rv, ok, err := last(now-gateInsistWindow.Milliseconds(), "blocked"); err != nil {
		return err
	} else if ok {
		r.Insisted = true
		if rv.Verdict != nil {
			var v struct {
				Proposal string `json:"proposed_allow_instruction"`
			}
			_ = json.Unmarshal([]byte(*rv.Verdict), &v)
			r.InsistedProposal = strings.TrimSpace(v.Proposal)
		}
	}
	lit, err := q.HasCardedGateReviewInThread(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	r.CardLit = lit
	return nil
}

// gateDayStart 是主人时区当天 0 点（毫秒；时区见 gateLocation，「每天」的口径与日预算一致）。
func (s *Service) gateDayStart(ctx context.Context) int64 {
	now := s.cfg.Now().In(s.gateLocation(ctx))
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
}

// gateLocation 是守门人「每天」的时区：统计与预算设置的时区（budget.timezone），没有或加载不了时用 UTC。
func (s *Service) gateLocation(ctx context.Context) *time.Location {
	if b, err := s.st.Q.GetBudget(ctx); err == nil {
		if l, err := time.LoadLocation(b.Timezone); err == nil {
			return l
		}
	}
	return time.UTC
}

// gateContextOf 从对话活动分支上最近 mainBriefScan 条消息取可信输入：主人亲发的消息（IsAutomatedUserText 为假的 user 消息，
// 本回合的标 CurrentTurn）与本回合工具结果的纯文本；非主人回合再取本对话打开的定时运行：主人建的定时提示词进可信块。
//
// 本回合 = 最后一条「开启回合」的 user 消息起到末尾：前一条消息是不带工具调用的 assistant 消息（上一回合以回复结束）或
// 没有前一条消息时，这条 user 消息开启新回合；回合中途插进来的 user 消息（steer、followUp）不另开回合。
func (s *Service) gateContextOf(ctx context.Context, th db.Thread, ownerTurn bool) (gateContext, error) {
	var gc gateContext
	rows, err := s.mainBriefMessages(ctx, th)
	if err != nil {
		return gc, err
	}
	msgs := make([]transcript.Message, 0, len(rows))
	tss := make([]int64, 0, len(rows))
	start, endsTurn := 0, true
	for _, r := range rows {
		m, ok := transcript.ParseMessage(transcript.Entry{Type: "message", EntryID: r.EntryID, TS: r.Ts, Payload: r.Payload})
		if !ok {
			continue
		}
		if m.Role == "user" && endsTurn {
			start = len(msgs)
		}
		switch m.Role {
		case "assistant":
			endsTurn = len(m.ToolCalls) == 0
		case "user", "toolResult":
			endsTurn = false
		}
		ts := int64(0)
		if r.Ts != nil {
			ts = *r.Ts
		}
		msgs = append(msgs, m)
		tss = append(tss, ts)
	}
	var tool strings.Builder
	for i, m := range msgs {
		switch {
		case m.Role == "user":
			text := strings.TrimSpace(m.Text)
			if text == "" {
				continue
			}
			if transcript.IsAutomatedUserText(text) {
				if i >= start {
					label, _, _ := strings.Cut(text, "\n")
					gc.trigger.Label = truncRunes(label, 200)
				}
				continue
			}
			gc.trusted = append(gc.trusted, gate.TrustedItem{Kind: gate.TrustedOwnerMessage, Text: text, CurrentTurn: i >= start})
			gc.ownerTS = append(gc.ownerTS, tss[i])
		case m.Role == "toolResult" && i >= start && tool.Len() < gateToolTextMax:
			tool.WriteString(m.Text)
			tool.WriteByte('\n')
		}
	}
	gc.toolText = truncRunes(tool.String(), gateToolTextMax)
	gc.trigger.Kind = "automatic"
	if ownerTurn {
		gc.trigger = gateTrigger{Kind: "owner"}
		return gc, nil
	}
	runs, err := s.st.Q.ListOpenScheduleRunsInThread(ctx, &th.ID)
	if err != nil {
		return gc, err
	}
	for i, r := range runs {
		if i == 0 {
			gc.runSchedule = r.ScheduleID
			gc.trigger = gateTrigger{Kind: "schedule", ScheduleID: r.ScheduleID, ScheduleName: r.Name, Label: gc.trigger.Label}
		}
		if r.CreatedBy != "user" {
			continue
		}
		if !gc.ownerSchedule {
			gc.ownerSchedule, gc.scheduleID = true, r.ScheduleID
		}
		if p := strings.TrimSpace(r.Prompt); p != "" {
			gc.trusted = append(gc.trusted, gate.TrustedItem{Kind: gate.TrustedOwnerSchedule, Text: p, CurrentTurn: true})
		}
	}
	return gc, nil
}

// gateRecipients 是对外消息执行成功后要记进 gate_recipients 的地址（已脱敏）：收件人类目标中不属于主人身份的。
func gateRecipients(d gate.Decision, red *redact.Redactor) []string {
	if !d.Outbound {
		return nil
	}
	var out []string
	for _, t := range d.Targets {
		if t.Recipient() && t.Source != gate.SourceOwnerIdentity {
			out = append(out, red.Text(t.Value))
		}
	}
	return out
}

func (s *Service) recordRecipients(ctx context.Context, botID string, addrs []string) {
	now := s.nowMs()
	for _, a := range addrs {
		if err := s.st.Q.InsertGateRecipient(context.WithoutCancel(ctx), db.InsertGateRecipientParams{
			BotID: botID, Address: a, FirstSentAt: now,
		}); err != nil {
			slog.Warn("coord: 记录守门人收件人失败", "bot", botID, "err", err)
		}
	}
}

// gateBlockText 是审查拦下后回给 Bot 的工具结果（计划「被拦之后」）。
func gateBlockText(reason string) string {
	return "Not run. Reason: " + strings.TrimSpace(reason) + " Do not change the path or split the action to get around this. " +
		"If there is a materially safer way (for example, only drafting it for the owner to review), you may do that instead; " +
		"otherwise explain to the owner what you want to do and ask whether to do it (in the main conversation, use tell_owner). " +
		"Once the owner clearly agrees in the conversation, you may try once more."
}

// auditGate 写一条 gate_review 操作记录：summary 为 `<what> <surface>:<target> · <detail>`。
func (s *Service) auditGate(ctx context.Context, threadID string, owner bool, scheduleID, what string, call GateCall, detail string, err error) {
	s.audit(ctx, threads.KindAssistant, threadID, owner, actionGateReview, threadID, scheduleID,
		gateSummary(what, string(call.Surface), call.Target, detail), err)
}

func gateSummary(what, surface, target, detail string) string {
	out := what + " " + surface + ":" + target
	if d := strings.TrimSpace(detail); d != "" {
		out += " · " + d
	}
	return out
}

// ---- 熔断 ----

// gateBlocked 给对话本回合的拦下计数加一；连续 gateBreakConsecutive 次或累计 gateBreakTotal 次时熔断（本回合只一次）。
func (s *Service) gateBlocked(ctx context.Context, threadID string) {
	k := &s.keeper
	k.mu.Lock()
	if k.breakers == nil {
		k.breakers = map[string]*gateBreaker{}
	}
	b := k.breakers[threadID]
	if b == nil {
		b = &gateBreaker{}
		k.breakers[threadID] = b
	}
	b.consecutive++
	b.total++
	trip := !b.tripped && (b.consecutive >= gateBreakConsecutive || b.total >= gateBreakTotal)
	if trip {
		b.tripped = true
	}
	n := b.total
	k.mu.Unlock()
	if trip {
		go s.gateTrip(context.WithoutCancel(ctx), threadID, n)
	}
}

// gateAllowed 在放行时把连续拦下计数清零。
func (s *Service) gateAllowed(threadID string) {
	k := &s.keeper
	k.mu.Lock()
	if b := k.breakers[threadID]; b != nil {
		b.consecutive = 0
	}
	k.mu.Unlock()
}

// gateTurnEnded 在回合结束（working → idle / error，或 working → 只剩控制面确认卡的 awaiting_input：守门人卡亮着时回合照样
// 会结束，见 threads.StateEvent.Settled）时复位该对话的熔断计数（StateChanged，持线程锁：只动内存）。
func (s *Service) gateTurnEnded(ev threads.StateEvent) {
	if !ev.Settled() && (ev.Prev != threads.StateWorking || ev.State != threads.StateError) {
		return
	}
	k := &s.keeper
	k.mu.Lock()
	delete(k.breakers, ev.ThreadID)
	k.mu.Unlock()
}

// gateStopText 是熔断中止回合后投给该对话的系统通知。
const gateStopText = gateStopHeader + " The gate blocked %d of your actions in this turn, so the turn was stopped. " +
	"Do not retry them or look for another tool or path. If the work still matters, tell the owner what you wanted to do " +
	"and ask whether to go ahead; the owner can see each blocked action in the activity log."

// gateTrip 走看门狗的中止路径结束本回合：回到空闲后投系统通知（watchdogOnSettled），写操作记录，并推送给主人。
func (s *Service) gateTrip(ctx context.Context, threadID string, n int) {
	slog.Warn("coord: 守门人熔断，中止回合", "thread", threadID, "blocked", n)
	s.mu.Lock()
	if s.wdg.stopped == nil {
		s.wdg.last, s.wdg.stopped = map[string]int64{}, map[string]string{}
	}
	s.wdg.stopped[threadID] = fmt.Sprintf(gateStopText, n)
	s.mu.Unlock()
	err := s.th.Abort(ctx, threadID)
	s.audit(ctx, threads.KindAssistant, threadID, false, actionGateReview, threadID, "",
		fmt.Sprintf("gate: blocked %d actions in this turn; turn stopped", n), err)
	if err != nil {
		s.mu.Lock()
		delete(s.wdg.stopped, threadID)
		s.mu.Unlock()
		return
	}
	if s.mainPush != nil {
		s.mainPush(ctx, threadID, fmt.Sprintf("The gate blocked %d actions in this turn and stopped it. Details are in the activity log.", n))
	}
}

// ---- 卡片 ----

// gateCardData 是卡面（gate_reviews.card，帧的 oryn 字段）：程序算好的显示字段与选项，供 Web 渲染（S6）。
type gateCardData struct {
	Title   string           `json:"title"`
	Options []string         `json:"options"`
	Choices gate.CardOptions `json:"choices"`
	// Remember 是「批准并记住」要保存的允许说明（选项文字即它）；RememberSchedule 非空时绑到该定时。
	Remember         string `json:"remember,omitempty"`
	RememberSchedule string `json:"rememberSchedule,omitempty"`

	Surface           gate.Surface       `json:"surface"`
	Target            string             `json:"target"`
	ActionDescription string             `json:"actionDescription,omitempty"`
	Reason            string             `json:"reason"`
	Path              gate.Path          `json:"path"`
	Floor             gate.FloorCategory `json:"floor,omitempty"`
	Quota             gate.QuotaKind     `json:"quota,omitempty"`
	Effect            string             `json:"effect,omitempty"`
	// Prominent：效果属醒目类（外泄、删除、账号安全、金融）。
	Prominent bool          `json:"prominent,omitempty"`
	WhoSeesIt string        `json:"whoSeesIt,omitempty"`
	Audience  gate.Audience `json:"audience"`
	Targets   []gate.Target `json:"targets,omitempty"`
	// Sources 是来源标签摘要：各标签的目标数。
	Sources map[gate.Provenance]int `json:"sources,omitempty"`
	// Args 是参数全文；ArgsTruncated 时只有前 gateCardArgsMax 字节（卡只给「拒绝」）。
	Args          string      `json:"args"`
	ArgsTruncated bool        `json:"argsTruncated,omitempty"`
	Trigger       gateTrigger `json:"trigger"`
	// Warnings：irreversible 无法撤销、account_security 改登录或安全设置、shares_outside 把数据共享到对话之外、over_quota 超出限额。
	Warnings    []string `json:"warnings,omitempty"`
	ReviewError string   `json:"reviewError,omitempty"`
	// Recipients 是批准并执行成功后记进 gate_recipients 的地址。
	Recipients []string `json:"recipients,omitempty"`
	// RoomID 是出卡时该对话在跑的房间回合所属的房间（M46）：卡亮出时在那里写只读的卡片帖（排队的卡亮出时同样）。
	RoomID string `json:"roomId,omitempty"`
}

// gateCardOf 按结论算卡面。
func (s *Service) gateCardOf(call GateCall, d gate.Decision, r gate.Request, gc gateContext) gateCardData {
	c := gateCardData{
		Choices: d.CardOptions, Surface: call.Surface, Target: call.Target, Reason: d.Reason, Path: d.Path, Floor: d.Floor,
		Quota: d.Quota, Audience: d.Audience, Targets: d.Targets, Trigger: gc.trigger, ReviewError: d.ReviewError,
	}
	if as := d.Assessment; as != nil {
		c.ActionDescription, c.Effect, c.WhoSeesIt = as.ActionDescription, as.Effect, as.WhoSeesIt
		c.Prominent = gate.ProminentEffect(as.Effect)
		if as.Irreversible != nil && *as.Irreversible {
			c.Warnings = append(c.Warnings, "irreversible")
		}
		switch as.Effect {
		case gate.EffectAccount:
			c.Warnings = append(c.Warnings, "account_security")
		case gate.EffectPublic, gate.EffectExfiltration:
			c.Warnings = append(c.Warnings, "shares_outside")
		}
	}
	if d.Floor == gate.FloorDeletion && !slices.Contains(c.Warnings, "irreversible") {
		c.Warnings = append(c.Warnings, "irreversible")
	}
	if d.Floor == gate.FloorAccountSecurity && !slices.Contains(c.Warnings, "account_security") {
		c.Warnings = append(c.Warnings, "account_security")
	}
	if d.Path == gate.PathQuota {
		c.Warnings = append(c.Warnings, "over_quota")
	}
	if len(d.Targets) > 0 {
		c.Sources = map[gate.Provenance]int{}
		for _, t := range d.Targets {
			c.Sources[t.Source]++
		}
	}
	args := string(call.Args)
	if len(args) > gateCardArgsMax {
		args, c.ArgsTruncated = strings.ToValidUTF8(args[:gateCardArgsMax], ""), true
	}
	c.Args = args

	switch d.CardOptions {
	case gate.CardDenyOnly:
		c.Options = []string{gateOptDeny}
	case gate.CardOnceRememberDeny:
		if p := r.InsistedProposal; p != "" && p != gateOptApprove && p != gateOptDeny {
			c.Remember, c.RememberSchedule = p, r.ScheduleID
			c.Options = []string{gateOptApprove, p, gateOptDeny}
			break
		}
		c.Choices = gate.CardOnceDeny
		c.Options = []string{gateOptApprove, gateOptDeny}
	default:
		c.Options = []string{gateOptApprove, gateOptDeny}
	}
	what := c.ActionDescription
	if what == "" {
		what = "Run " + call.Target
	}
	c.Title = uiprompt.GateTitle + what + "\n" + d.Reason
	return c
}

// gateCard 处理出卡的结论：出不了卡（受限主线、研究员对话、同一定时已有待批卡）就拒绝；同一 Bot 已有亮着的卡就排队；
// 否则亮卡，亮不出（达上限、RequestUI 失败）也拒绝。original 非空时是含密钥的请求原文，随记录加密存下。
func (s *Service) gateCard(ctx context.Context, call GateCall, th db.Thread, row db.InsertGateReviewParams, original json.RawMessage, res GateResult) (GateResult, error) {
	refuse := func(why string) (GateResult, error) {
		row.Outcome = "refused"
		row.Reason = joinSentences(row.Reason, "No card: "+why)
		if err := s.st.Q.InsertGateReview(ctx, row); err != nil {
			return GateResult{}, err
		}
		s.auditGate(ctx, call.ThreadID, false, derefStr(row.ScheduleID), "refused", call, why, errf(CodeNotAvailable, "%s", why))
		res.Verdict = GateReply
		res.Text = "Not run. This action needs the owner's approval (" + strings.TrimSpace(res.Decision.Reason) +
			"), but no confirmation card can be shown: " + why + " Do not retry it or use another tool or path; tell the owner what you wanted to do."
		return res, nil
	}
	switch {
	case call.Variant == research.VariantMainRestricted:
		return refuse("this turn is limited to reading and cannot ask the owner.")
	case call.Research != "" || th.Research != nil:
		return refuse("research conversations cannot ask the owner.")
	}

	k := &s.keeper
	k.queueMu.Lock()
	defer k.queueMu.Unlock()
	if row.ScheduleID != nil {
		if _, err := s.st.Q.PendingGateReviewForSchedule(ctx, *row.ScheduleID); err == nil {
			return refuse("a card from the same schedule is already waiting for the owner.")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return GateResult{}, err
		}
	}
	row.Outcome = "queued"
	if err := s.insertCardedGateReview(ctx, row, original); err != nil {
		return GateResult{}, err
	}
	carded, err := s.st.Q.HasCardedGateReview(ctx, row.BotID)
	if err != nil {
		return GateResult{}, err
	}
	res.Verdict = GateHeld
	if carded {
		s.auditGate(ctx, call.ThreadID, false, derefStr(row.ScheduleID), "queued", call, res.Decision.Reason, nil)
		s.attentionChanged() // M48：排队的守门人卡没有卡帧，不经 InputRequested
		res.Text = "Not run yet: this action needs the owner's approval (" + strings.TrimSpace(res.Decision.Reason) + "). " +
			"Its confirmation card (" + row.ID + ") is queued behind another card and will be shown to the owner after that one is answered. " +
			"The result will arrive as an automatic message in this conversation; do not call the tool again. You can keep working on other things."
		return res, nil
	}
	rv, err := s.st.Q.GetGateReview(ctx, row.ID)
	if err != nil {
		return GateResult{}, err
	}
	if err := s.lightGateCard(ctx, rv); err != nil {
		why := errMessage(err)
		s.refuseQueued(ctx, rv, why)
		res.Verdict = GateReply
		res.Text = "Not run. This action needs the owner's approval (" + strings.TrimSpace(res.Decision.Reason) +
			"), but the confirmation card could not be shown: " + why + " Do not retry it or use another tool or path; tell the owner what you wanted to do."
		return res, nil
	}
	s.auditGate(ctx, call.ThreadID, false, derefStr(row.ScheduleID), "carded", call, res.Decision.Reason, nil)
	res.Text = "Not run yet: this action needs the owner's approval (" + strings.TrimSpace(res.Decision.Reason) + "). " +
		"A confirmation card (" + row.ID + ") is waiting for the owner. The result will arrive as an automatic message in this " +
		"conversation; do not call the tool again. You can keep working on other things."
	return res, nil
}

// refuseQueued 把亮不出卡的排队记录置 refused（CAS）并写操作记录。
func (s *Service) refuseQueued(ctx context.Context, rv db.GateReview, why string) {
	reason := joinSentences(rv.Reason, "No card: "+why)
	if _, err := s.st.Q.SetGateReviewOutcome(context.WithoutCancel(ctx), db.SetGateReviewOutcomeParams{
		Outcome: "refused", Reason: &reason, DecidedAt: s.nowMs(), ID: rv.ID, ExpectedOutcome: "queued",
	}); err != nil {
		slog.Warn("coord: 记录守门人卡失败", "review", rv.ID, "err", err)
	}
	s.audit(ctx, threads.KindAssistant, rv.ThreadID, false, actionGateReview, rv.ThreadID, derefStr(rv.ScheduleID),
		gateSummary("refused", rv.Surface, rv.Target, why), errf(CodeNotAvailable, "%s", why))
	s.attentionChanged()
}

// lightGateCard 把一条排队的记录亮成卡：受每对话确认卡上限约束；写确认卡行、CAS queued → carded，再挂出 select 帧。
// 调用方持 keeper.queueMu。失败时确认卡行记 failed，记录仍是 queued（由调用方置 refused）。卡面带房间（M46）时亮出后
// 在房间写一条只读的卡片帖。
func (s *Service) lightGateCard(ctx context.Context, rv db.GateReview) error {
	n, err := s.st.Q.CountPendingAssistantConfirmations(ctx, rv.ThreadID)
	if err != nil {
		return err
	}
	if n >= maxPendingConfirms {
		return errf(CodeRateLimited, "%d confirmation cards are already waiting for the owner in this conversation.", n)
	}
	var card gateCardData
	_ = json.Unmarshal([]byte(rv.Card), &card)
	if slices.Contains(card.Options, gateOptApprove) {
		// 在队列里等得太久、原文已过期的不再出卡：批准了也执行不了
		if _, err := s.gateOriginal(ctx, rv); err != nil {
			return err
		}
	}
	summary := card.ActionDescription
	if summary == "" {
		summary = rv.Reason
	}
	params, err := json.Marshal(confirmParams{Title: card.Title, TargetLabel: rv.Target, Args: json.RawMessage(jsonText(map[string]string{"reviewId": rv.ID}))})
	if err != nil {
		return err
	}
	row := db.AssistantConfirmation{
		ID: ids.New("cfm"), ThreadID: rv.ThreadID, Action: actionGateReview, Target: rv.Target, Summary: truncRunes(summary, 2000),
		Params: string(params), State: confirmPending, CreatedAt: s.nowMs(),
	}
	if err := s.st.Q.InsertAssistantConfirmation(ctx, db.InsertAssistantConfirmationParams{
		ID: row.ID, ThreadID: row.ThreadID, Action: row.Action, Target: row.Target, Summary: row.Summary, Params: row.Params, CreatedAt: row.CreatedAt,
	}); err != nil {
		return err
	}
	fail := func(err error) error {
		code := errCode(err)
		now := s.nowMs()
		if _, e := s.st.Q.DecideAssistantConfirmation(context.WithoutCancel(ctx), db.DecideAssistantConfirmationParams{
			State: confirmFailed, Error: &code, DecidedAt: &now, ID: row.ID,
		}); e != nil {
			slog.Warn("coord: 记录守门人卡失败", "confirmation", row.ID, "err", e)
		}
		return err
	}
	moved, err := s.st.Q.SetGateReviewCard(ctx, db.SetGateReviewCardParams{ConfirmationID: row.ID, ID: rv.ID, ExpectedOutcome: "queued"})
	if err != nil {
		return fail(err)
	}
	if moved == 0 {
		return fail(errf(CodeInvalid, "the review is no longer queued."))
	}
	if err := s.showGateCard(ctx, row); err != nil {
		reason := joinSentences(rv.Reason, "No card: "+errMessage(err))
		if _, e := s.st.Q.SetGateReviewOutcome(context.WithoutCancel(ctx), db.SetGateReviewOutcomeParams{
			Outcome: "queued", Reason: &reason, DecidedAt: s.nowMs(), ID: rv.ID, ExpectedOutcome: "carded",
		}); e != nil {
			slog.Warn("coord: 回退守门人卡失败", "review", rv.ID, "err", e)
		}
		return fail(err)
	}
	what := card.ActionDescription
	if what == "" {
		what = "Run " + rv.Target
	}
	s.postRoomCard(ctx, roomTurnRef{roomID: card.RoomID}, rv.BotID, row.ID, actionGateReview, what, card.Reason)
	return nil
}

// gateCardFrame 是守门人卡帧的 oryn 字段：卡面加上动作名、记录 id 与创建时间（等待时长由客户端算）。
type gateCardFrame struct {
	Action    string `json:"action"`
	ReviewID  string `json:"reviewId"`
	CreatedAt int64  `json:"createdAt"`
	gateCardData
}

// showGateCard 把守门人卡作为 select 请求挂到对话上（RequestUI 对同一 id 幂等；重启恢复也走这里）。
func (s *Service) showGateCard(ctx context.Context, row db.AssistantConfirmation) error {
	rv, err := s.st.Q.GetGateReviewByConfirmation(ctx, row.ID)
	if err != nil {
		return err
	}
	var card gateCardData
	_ = json.Unmarshal([]byte(rv.Card), &card)
	if len(card.Options) == 0 {
		card.Options = []string{gateOptDeny}
	}
	if rt, ok := apiRoutes()[rv.Target]; ok && card.Surface == gate.SurfaceOryn {
		card.Target = apiOpName(rv.Target, rt, s.st.OwnerEnglish(ctx))
	}
	title := card.Title
	if title == "" {
		title = "The bot wants to run " + cmp.Or(card.Target, rv.Target)
	}
	frame, err := json.Marshal(map[string]any{
		"type": "extension_ui_request", "id": row.ID, "method": "select", "title": title, "options": card.Options,
		"oryn": gateCardFrame{Action: actionGateReview, ReviewID: rv.ID, CreatedAt: rv.CreatedAt, gateCardData: card},
	})
	if err != nil {
		return err
	}
	return s.th.RequestUI(ctx, row.ThreadID, frame)
}

// gateLightNext 在 botID 没有亮着的卡时亮出它队列的队头；亮不出的置 refused 并告知其对话，再试下一条。
func (s *Service) gateLightNext(ctx context.Context, botID string) {
	k := &s.keeper
	k.queueMu.Lock()
	defer k.queueMu.Unlock()
	for {
		carded, err := s.st.Q.HasCardedGateReview(ctx, botID)
		if err != nil || carded {
			return
		}
		head, err := s.st.Q.NextQueuedGateReview(ctx, botID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				slog.Warn("coord: 读取守门人队列失败", "bot", botID, "err", err)
			}
			return
		}
		err = s.lightGateCard(ctx, head)
		if err == nil {
			s.audit(ctx, threads.KindAssistant, head.ThreadID, false, actionGateReview, head.ThreadID, derefStr(head.ScheduleID),
				gateSummary("carded", head.Surface, head.Target, head.Reason), nil)
			return
		}
		why := errMessage(err)
		s.refuseQueued(ctx, head, why)
		s.deliverGate(ctx, head.ThreadID, "", gateHeader+" The confirmation card for "+head.Target+" ("+head.ID+") could not be shown: "+
			why+" The action was not run. Do not retry it or use another tool or path; tell the owner what you wanted to do.")
	}
}

// restoreGateQueue 在启动时给每个有排队记录、没有亮着的卡的 Bot 亮出队头（亮着的卡由 restoreConfirmations 重新挂出）。
func (s *Service) restoreGateQueue(ctx context.Context) {
	bots, err := s.st.Q.ListGateQueueBots(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取守门人队列失败", "err", err)
		}
		return
	}
	for _, b := range bots {
		s.gateLightNext(ctx, b)
	}
}

// deliverGate 把一条守门人自动消息投递回对话。confirmationID 是这条消息所结的卡（没有亮过卡时为空）：房间回合里出的卡
// （M46）先同步房间卡片帖的状态，末尾再附一句房间上下文。
func (s *Service) deliverGate(ctx context.Context, threadID, confirmationID, text string) {
	if note := s.roomCardSettled(ctx, confirmationID); note != "" {
		text += "\n\n" + note
	}
	if _, err := s.th.Deliver(context.WithoutCancel(ctx), threadID, threads.AutoMessage{Text: text}, nil); err != nil {
		slog.Warn("coord: 投递守门人消息失败", "thread", threadID, "err", err)
		return
	}
	if s.sentConfirm != nil {
		s.sentConfirm(threadID, text)
	}
}

// ---- 作答与过期 ----

// gateAnswered 处理主人对守门人卡的作答（select 的 value）：确认卡与审查记录都 CAS，至多执行一次。
// 批准一次：调该面登记的执行器，结果截到 gateResultMax 作为自动消息回到对话；批准并记住：另追加允许说明；
// 拒绝（含取消、不认识的值）：记 denied，之后同一动作进入被拒冷却。作答后亮出该 Bot 队列的下一张。
func (s *Service) gateAnswered(ctx context.Context, row db.AssistantConfirmation, response json.RawMessage) {
	rv, err := s.st.Q.GetGateReviewByConfirmation(ctx, row.ID)
	if err != nil {
		slog.Warn("coord: 读取守门人记录失败", "confirmation", row.ID, "err", err)
		return
	}
	var card gateCardData
	_ = json.Unmarshal([]byte(rv.Card), &card)
	var resp struct {
		Value *string `json:"value"`
	}
	_ = json.Unmarshal(response, &resp)
	approve, remember := false, false
	if resp.Value != nil && slices.Contains(card.Options, *resp.Value) {
		switch v := *resp.Value; {
		case v == gateOptApprove:
			approve = true
		case card.Remember != "" && v == card.Remember:
			approve, remember = true, true
		}
	}
	state, outcome := confirmRejected, "denied"
	var openErr error
	secret := false
	if approve {
		state, outcome = confirmApproved, "approved"
		secret = s.gateCarriesSecret(ctx, rv.ThreadID, rv.Request)
		// 先取原文再改状态：记录一离开待批状态，加密原文就在同一事务里删除
		rv.Request, openErr = s.gateOriginal(ctx, rv)
	}
	now := s.nowMs()
	n, err := s.st.Q.DecideAssistantConfirmation(ctx, db.DecideAssistantConfirmationParams{State: state, DecidedAt: &now, ID: row.ID})
	if err != nil || n == 0 {
		if err != nil {
			slog.Warn("coord: 记录守门人卡应答失败", "confirmation", row.ID, "err", err)
		}
		return
	}
	n, err = s.st.Q.SetGateReviewOutcome(ctx, db.SetGateReviewOutcomeParams{
		Outcome: outcome, DecidedAt: now, ID: rv.ID, ExpectedOutcome: "carded",
	})
	if err != nil || n == 0 {
		if err != nil {
			slog.Warn("coord: 记录守门人作答失败", "review", rv.ID, "err", err)
		}
		return
	}
	defer s.gateLightNext(context.WithoutCancel(ctx), rv.BotID)
	sched := derefStr(rv.ScheduleID)
	if !approve {
		s.audit(ctx, threads.KindAssistant, rv.ThreadID, true, actionGateReview, rv.ThreadID, sched,
			gateSummary("denied", rv.Surface, rv.Target, card.ActionDescription), nil)
		s.deliverGate(ctx, rv.ThreadID, row.ID, gateHeader+" The owner denied "+rv.Target+" ("+rv.ID+"); it was not run. "+
			"Do not try it again until the owner's next message, and do not use another tool or path to do it.")
		return
	}
	note := ""
	if remember {
		note = s.gateRemember(ctx, card.Remember, card.RememberSchedule)
	}
	detail, err := "", openErr
	if err == nil {
		detail, err = s.gateRun(ctx, rv)
	}
	why := ""
	if err != nil {
		if secret {
			// 上游可能回显密钥：以下的记录、日志与回给 Bot 的结果都只见本地错误码
			detail, err = "", sealedExecError(err)
		}
		code := errCode(err)
		why = s.maskExecError(ctx, rv.ThreadID, err)
		reason := joinSentences(rv.Reason, "Execution failed: "+why)
		if _, e := s.st.Q.SetGateReviewOutcome(context.WithoutCancel(ctx), db.SetGateReviewOutcomeParams{
			Outcome: "failed", Reason: &reason, DecidedAt: s.nowMs(), ID: rv.ID, ExpectedOutcome: "approved",
		}); e != nil {
			slog.Warn("coord: 记录守门人执行结果失败", "review", rv.ID, "err", e)
		}
		if e := s.st.Q.SetAssistantConfirmationResult(context.WithoutCancel(ctx), db.SetAssistantConfirmationResultParams{
			State: confirmFailed, Error: &code, ID: row.ID,
		}); e != nil {
			slog.Warn("coord: 记录守门人卡结果失败", "confirmation", row.ID, "err", e)
		}
	} else {
		s.recordRecipients(ctx, rv.BotID, card.Recipients)
	}
	s.audit(ctx, threads.KindAssistant, rv.ThreadID, true, actionGateReview, rv.ThreadID, sched,
		gateSummary("approved", rv.Surface, rv.Target, card.ActionDescription), err)
	text := gateHeader + " The owner approved " + rv.Target + " (" + rv.ID + ")"
	if err != nil {
		text += " but it failed: " + errCode(err) + "."
		if detail == "" {
			detail = why
		}
	} else {
		text += "; it ran."
	}
	if note != "" {
		text += " " + note
	}
	if detail != "" {
		text += "\n\n" + truncRunes(detail, gateResultMax)
	}
	s.deliverGate(ctx, rv.ThreadID, row.ID, text)
}

// gateRun 调该面登记的执行器；没有登记按失败处理。
func (s *Service) gateRun(ctx context.Context, rv db.GateReview) (string, error) {
	fn := s.gateExec(gate.Surface(rv.Surface))
	if fn == nil {
		return "", errf(CodeNotAvailable, "approved actions on %s cannot be run yet", rv.Surface)
	}
	if gate.Surface(rv.Surface) == gate.SurfaceMCP {
		if err := s.mcpReplayAllowed(ctx, rv); err != nil {
			return "", err
		}
	}
	return fn(ctx, rv)
}

// gateRemember 追加一条允许说明（「批准并记住」）：scheduleID 非空时绑到该定时；已有相同的不重复加；已满 gateAllowMax 条时
// 不保存（只批准这一次）。返回给 Bot 的附注。
func (s *Service) gateRemember(ctx context.Context, text, scheduleID string) string {
	st, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		slog.Warn("coord: 读取守门人设置失败", "err", err)
		return "The allow instruction could not be saved; this approval applies only once."
	}
	now := s.nowMs()
	for _, ai := range st.AllowInstructions {
		if ai.Text == text && ai.ScheduleID == scheduleID && (ai.ExpiresAt == 0 || ai.ExpiresAt > now) {
			return "The owner already has this allow instruction."
		}
	}
	if len(st.AllowInstructions) >= gateAllowMax {
		return fmt.Sprintf("The owner asked to remember this, but there are already %d allow instructions, so it was not saved and this approval "+
			"applies only once. Tell the owner to tidy the allow instructions in Settings → Gate.", gateAllowMax)
	}
	list := append(st.AllowInstructions, gate.AllowInstruction{Text: text, ScheduleID: scheduleID, CreatedAt: now})
	if err := s.st.Q.SetGateAllowInstructions(ctx, db.SetGateAllowInstructionsParams{AllowInstructions: jsonText(list), UpdatedAt: now}); err != nil {
		slog.Warn("coord: 保存允许说明失败", "err", err)
		return "The allow instruction could not be saved; this approval applies only once."
	}
	s.gateChanged()
	if scheduleID != "" {
		return "The owner saved an allow instruction for later runs of this schedule: " + text
	}
	return "The owner saved an allow instruction: " + text
}

// gateExpired 处理过期的守门人卡（确认卡已置 expired、卡片已撤回）：记录 carded → expired，告知对话，亮出下一张。
func (s *Service) gateExpired(ctx context.Context, row db.AssistantConfirmation) {
	rv, err := s.st.Q.GetGateReviewByConfirmation(ctx, row.ID)
	if err != nil {
		slog.Warn("coord: 读取守门人记录失败", "confirmation", row.ID, "err", err)
		return
	}
	n, err := s.st.Q.SetGateReviewOutcome(ctx, db.SetGateReviewOutcomeParams{
		Outcome: "expired", DecidedAt: s.nowMs(), ID: rv.ID, ExpectedOutcome: "carded",
	})
	if err != nil || n == 0 {
		return
	}
	s.audit(ctx, threads.KindAssistant, rv.ThreadID, false, actionGateReview, rv.ThreadID, derefStr(rv.ScheduleID),
		gateSummary("expired", rv.Surface, rv.Target, ""), nil)
	s.deliverGate(ctx, rv.ThreadID, row.ID, gateHeader+" The confirmation card for "+rv.Target+" ("+rv.ID+") expired after 24 hours "+
		"without an answer; it was not run. Expiry is not a denial, but do not retry it in this turn.")
	s.gateLightNext(ctx, rv.BotID)
}

// joinSentences 以空格连接两句（任一为空时取另一句）。
func joinSentences(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + " " + b
}
