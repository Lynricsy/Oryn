package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 守门人的设置接口（M42 S6）：整体读写 gate_settings、设置页的工具表（判定预览）、审查记录与近 7 天统计。
// 只有主人经 REST 使用；对助手的 oryn 工具全部 opDeny。

// 设置的上限（计划「主人可配置」）。
const (
	// gateListMax / gateItemRunes：身份、不信任注解的服务器、允许与禁止说明各 ≤50 条，每条 ≤500 个字符。
	// 500 个字符最坏 2000 字节，不超过引擎给单条说明的截断上限（2 KiB），进审查输入不会被截。
	gateListMax   = gateAllowMax
	gateItemRunes = 500
	// gateRulesMax / gateTargetRunes：工具级覆盖 ≤200 条，键 ≤300 个字符。
	gateRulesMax    = 200
	gateTargetRunes = 300
	// gateEnvironmentRunes：环境描述 ≤2000 个字符；最坏 8000 字节，不超过引擎的截断上限（8 KiB）。
	gateEnvironmentRunes = 2000
	// gateScheduleIDMax 是允许说明绑定的定时 id 的长度上限。
	gateScheduleIDMax = 200
	// 三项限额、两项总上限与批量删除阈值的上界。
	gateQuotaHourlyMax     = 10000
	gateQuotaNewDailyMax   = 10000
	gateQuotaPerMessageMax = 1000
	gateQuotaTotalMax      = 10000
	gateBulkThresholdMax   = 1000
	// gateReviewArgsMax 是审查记录里参数摘要的上限。
	gateReviewArgsMax = 4 << 10
	// gateReviewsDefault / gateReviewsMax 是审查记录的缺省与最大页长。
	gateReviewsDefault = 50
	gateReviewsMax     = 200
	// gateStatsDays 是统计窗口的天数（含今天）。
	gateStatsDays = 7
)

// ---- 设置 ----

// GateSettings 读守门人设置（GET assistant/gate）：限额与阈值为生效值，带缺省值与守门人模型的解析结果。
func (s *Service) GateSettings(ctx context.Context) (apigen.AssistantGate, error) {
	st, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		return apigen.AssistantGate{}, err
	}
	return apigen.AssistantGate{
		Settings: gateSettingsAPI(st),
		Defaults: apigen.AssistantGateDefaults{
			QuotaHourly: gate.DefaultQuotaHourly, QuotaNewRecipientsDaily: gate.DefaultQuotaNewRecipientsDaily,
			QuotaPerMessage: gate.DefaultQuotaPerMessage, BulkDeleteThreshold: gate.DefaultBulkDeleteThreshold,
			TotalQuotaHourly: gate.DefaultTotalQuotaHourly, TotalQuotaNewRecipientsDaily: gate.DefaultTotalQuotaNewRecipientsDaily,
		},
		Models: s.gateModels(),
	}, nil
}

// PutGateSettings 整体替换守门人设置（PUT assistant/gate）：先校验（不合法 → invalid_request，消息以字段路径开头），
// 写入后通知其它客户端刷新，返回写入后的设置。两项总上限（M44）省略时沿用库里的值。
func (s *Service) PutGateSettings(ctx context.Context, in apigen.AssistantGateSettings) (apigen.AssistantGate, error) {
	return s.EditGateSettings(ctx, func(set *apigen.AssistantGateSettings) error {
		*set = in
		return nil
	})
}

// EditGateSettings 在一个事务里读出现值、交给 edit 修改、校验后写回（校验与通知同 PutGateSettings）；别处同时改的其它字段不受影响。
func (s *Service) EditGateSettings(ctx context.Context, edit func(*apigen.AssistantGateSettings) error) (apigen.AssistantGate, error) {
	now := s.nowMs()
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := ReadGateSettings(ctx, q)
		if err != nil {
			return err
		}
		in := gateSettingsAPI(cur)
		if err := edit(&in); err != nil {
			return err
		}
		st, err := gateSettingsFromAPI(in, now)
		if err != nil {
			return err
		}
		return q.PutGateSettings(ctx, db.PutGateSettingsParams{
			Mode: string(st.Mode), ToolRules: jsonText(st.ToolRules), UntrustedServers: jsonText(st.UntrustedServers),
			QuotaHourly: int64(st.QuotaHourly), QuotaNewRecipientsDaily: int64(st.QuotaNewRecipientsDaily),
			QuotaPerMessage: int64(st.QuotaPerMessage), BulkDeleteThreshold: int64(st.BulkDeleteThreshold),
			Identities: jsonText(st.Identities), Environment: st.Environment,
			AllowInstructions: jsonText(st.AllowInstructions), BlockInstructions: jsonText(st.BlockInstructions),
			QuotaTotalHourly: positiveOrNil(st.TotalQuotaHourly), QuotaTotalNewRecipientsDaily: positiveOrNil(st.TotalQuotaNewRecipientsDaily),
			UpdatedAt: now,
		})
	}); err != nil {
		return apigen.AssistantGate{}, err
	}
	s.gateChanged()
	return s.GateSettings(ctx)
}

// gateModels 按全局 config.yml 解析守门人模型的回落链（与 server 构造引擎时的 Models 同一口径）。
func (s *Service) gateModels() apigen.AssistantGateModels {
	out := apigen.AssistantGateModels{Chain: []apigen.AssistantGateModel{}}
	refs, err := s.resolveGateModels()
	if err != nil {
		msg := err.Error()
		out.Error = &msg
		return out
	}
	for _, m := range refs {
		out.Chain = append(out.Chain, apigen.AssistantGateModel{Provider: m.Provider, ID: m.ID})
	}
	return out
}

func (s *Service) resolveGateModels() ([]gate.ModelRef, error) {
	if s.home == nil {
		return nil, fmt.Errorf("%w: the global agent config is not available", gate.ErrModelUnresolved)
	}
	b, _, err := s.home.Get(agentcfg.ConfigFile)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", gate.ErrModelUnresolved, err)
	}
	return gate.ResolveModels(b, gate.GuardRole)
}

// gateSettingsAPI 把设置转成接口形状：列表不为 null，限额与阈值取生效值。
func gateSettingsAPI(st gate.Settings) apigen.AssistantGateSettings {
	out := apigen.AssistantGateSettings{
		Mode:                         apigen.AssistantGateMode(st.Mode),
		ToolRules:                    make([]apigen.AssistantGateToolRule, 0, len(st.ToolRules)),
		UntrustedServers:             orEmpty(st.UntrustedServers),
		QuotaHourly:                  positiveOr(st.QuotaHourly, gate.DefaultQuotaHourly),
		QuotaNewRecipientsDaily:      positiveOr(st.QuotaNewRecipientsDaily, gate.DefaultQuotaNewRecipientsDaily),
		QuotaPerMessage:              positiveOr(st.QuotaPerMessage, gate.DefaultQuotaPerMessage),
		TotalQuotaHourly:             new(positiveOr(st.TotalQuotaHourly, gate.DefaultTotalQuotaHourly)),
		TotalQuotaNewRecipientsDaily: new(positiveOr(st.TotalQuotaNewRecipientsDaily, gate.DefaultTotalQuotaNewRecipientsDaily)),
		BulkDeleteThreshold:          positiveOr(st.BulkDeleteThreshold, gate.DefaultBulkDeleteThreshold),
		Identities:                   orEmpty(st.Identities),
		Environment:                  st.Environment,
		AllowInstructions:            make([]apigen.AssistantGateAllowInstruction, 0, len(st.AllowInstructions)),
		BlockInstructions:            orEmpty(st.BlockInstructions),
	}
	for _, r := range st.ToolRules {
		out.ToolRules = append(out.ToolRules, apigen.AssistantGateToolRule{
			Surface: apigen.AssistantGateSurface(r.Surface), Target: r.Target, Decision: apigen.AssistantGateToolDecision(r.Decision),
		})
	}
	for _, ai := range st.AllowInstructions {
		item := apigen.AssistantGateAllowInstruction{Text: ai.Text, CreatedAt: ai.CreatedAt}
		if ai.ScheduleID != "" {
			item.ScheduleID = &ai.ScheduleID
		}
		if ai.ExpiresAt != 0 {
			item.ExpiresAt = &ai.ExpiresAt
		}
		out.AllowInstructions = append(out.AllowInstructions, item)
	}
	return out
}

func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func positiveOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// positiveOrNil 把未给出（≤0）的总上限写成 NULL，让查询沿用库里的值。
func positiveOrNil(v int) *int64 {
	if v <= 0 {
		return nil
	}
	return new(int64(v))
}

// gateSettingsFromAPI 校验并规范化写入的设置：字符串去首尾空白，重复的合并；不合法时返回 invalid_request，
// 消息以字段路径开头。允许说明的 createdAt ≤0 记为 now。两项总上限省略时留 0（写库时沿用现值）。
func gateSettingsFromAPI(in apigen.AssistantGateSettings, now int64) (gate.Settings, error) {
	invalid := func(field, format string, args ...any) error {
		return errf(CodeInvalid, "%s: %s", field, fmt.Sprintf(format, args...))
	}
	st := gate.Settings{Mode: gate.Mode(in.Mode), Environment: strings.TrimSpace(in.Environment)}
	if !in.Mode.Valid() {
		return st, invalid("mode", "must be one of ask, auto, allow")
	}

	if len(in.ToolRules) > gateRulesMax {
		return st, invalid("toolRules", "at most %d rules", gateRulesMax)
	}
	st.ToolRules = make([]gate.ToolRule, 0, len(in.ToolRules))
	for i, r := range in.ToolRules {
		field := fmt.Sprintf("toolRules[%d]", i)
		target := strings.TrimSpace(r.Target)
		switch {
		case !r.Surface.Valid():
			return st, invalid(field+".surface", "must be one of mcp, oryn")
		case !r.Decision.Valid():
			return st, invalid(field+".decision", "must be one of allow, ask, deny, floor")
		case target == "":
			return st, invalid(field+".target", "must not be empty")
		case utf8.RuneCountInString(target) > gateTargetRunes:
			return st, invalid(field+".target", "at most %d characters", gateTargetRunes)
		}
		switch gate.Surface(r.Surface) {
		case gate.SurfaceMCP:
			if server, tool, ok := strings.Cut(target, "/"); !ok || server == "" || tool == "" {
				return st, invalid(field+".target", "must be <server>/<tool>")
			}
		case gate.SurfaceOryn:
			if !apiPolicy[target].Review {
				return st, invalid(field+".target", "%q is not an oryn operation the gate reviews", target)
			}
		}
		rule := gate.ToolRule{Surface: gate.Surface(r.Surface), Target: target, Decision: gate.ToolDecision(r.Decision)}
		if slices.ContainsFunc(st.ToolRules, func(o gate.ToolRule) bool { return o.Surface == rule.Surface && o.Target == rule.Target }) {
			return st, invalid(field+".target", "duplicate rule for %s %q", rule.Surface, rule.Target)
		}
		st.ToolRules = append(st.ToolRules, rule)
	}

	var err error
	if st.UntrustedServers, err = gateStrings("untrustedServers", in.UntrustedServers); err != nil {
		return st, err
	}
	if st.Identities, err = gateStrings("identities", in.Identities); err != nil {
		return st, err
	}
	if st.BlockInstructions, err = gateStrings("blockInstructions", in.BlockInstructions); err != nil {
		return st, err
	}

	for _, q := range []struct {
		field  string
		v, max int
		dst    *int
	}{
		{"quotaHourly", in.QuotaHourly, gateQuotaHourlyMax, &st.QuotaHourly},
		{"quotaNewRecipientsDaily", in.QuotaNewRecipientsDaily, gateQuotaNewDailyMax, &st.QuotaNewRecipientsDaily},
		{"quotaPerMessage", in.QuotaPerMessage, gateQuotaPerMessageMax, &st.QuotaPerMessage},
		{"bulkDeleteThreshold", in.BulkDeleteThreshold, gateBulkThresholdMax, &st.BulkDeleteThreshold},
	} {
		if q.v < 1 || q.v > q.max {
			return st, invalid(q.field, "must be an integer from 1 to %d", q.max)
		}
		*q.dst = q.v
	}
	for _, q := range []struct {
		field string
		v     *int
		dst   *int
	}{
		{"totalQuotaHourly", in.TotalQuotaHourly, &st.TotalQuotaHourly},
		{"totalQuotaNewRecipientsDaily", in.TotalQuotaNewRecipientsDaily, &st.TotalQuotaNewRecipientsDaily},
	} {
		if q.v == nil {
			continue
		}
		if *q.v < 1 || *q.v > gateQuotaTotalMax {
			return st, invalid(q.field, "must be an integer from 1 to %d", gateQuotaTotalMax)
		}
		*q.dst = *q.v
	}

	if utf8.RuneCountInString(st.Environment) > gateEnvironmentRunes {
		return st, invalid("environment", "at most %d characters", gateEnvironmentRunes)
	}

	if len(in.AllowInstructions) > gateListMax {
		return st, invalid("allowInstructions", "at most %d items", gateListMax)
	}
	st.AllowInstructions = make([]gate.AllowInstruction, 0, len(in.AllowInstructions))
	for i, ai := range in.AllowInstructions {
		field := fmt.Sprintf("allowInstructions[%d]", i)
		item := gate.AllowInstruction{Text: strings.TrimSpace(ai.Text), CreatedAt: ai.CreatedAt}
		if ai.ScheduleID != nil {
			item.ScheduleID = strings.TrimSpace(*ai.ScheduleID)
		}
		if ai.ExpiresAt != nil {
			item.ExpiresAt = *ai.ExpiresAt
		}
		switch {
		case item.Text == "":
			return st, invalid(field+".text", "must not be empty")
		case utf8.RuneCountInString(item.Text) > gateItemRunes:
			return st, invalid(field+".text", "at most %d characters", gateItemRunes)
		case len(item.ScheduleID) > gateScheduleIDMax:
			return st, invalid(field+".scheduleId", "at most %d characters", gateScheduleIDMax)
		case item.ExpiresAt < 0:
			return st, invalid(field+".expiresAt", "must not be negative")
		}
		if item.CreatedAt <= 0 {
			item.CreatedAt = now
		}
		if slices.ContainsFunc(st.AllowInstructions, func(o gate.AllowInstruction) bool {
			return o.Text == item.Text && o.ScheduleID == item.ScheduleID
		}) {
			continue
		}
		st.AllowInstructions = append(st.AllowInstructions, item)
	}
	return st, nil
}

// gateStrings 校验一个字符串列表：≤gateListMax 条，每条去首尾空白后 1–gateItemRunes 个字符，重复的合并。
func gateStrings(field string, in []string) ([]string, error) {
	if len(in) > gateListMax {
		return nil, errf(CodeInvalid, "%s: at most %d items", field, gateListMax)
	}
	out := make([]string, 0, len(in))
	for i, v := range in {
		v = strings.TrimSpace(v)
		switch {
		case v == "":
			return nil, errf(CodeInvalid, "%s[%d]: must not be empty", field, i)
		case utf8.RuneCountInString(v) > gateItemRunes:
			return nil, errf(CodeInvalid, "%s[%d]: at most %d characters", field, i, gateItemRunes)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// ---- 工具表 ----

// GateTools 列出全局 mcp.json 里每个服务器的工具与判定预览（GET assistant/gate/tools）：开着且可用的服务器经与出站代理
// 共用的工具缓存并行列出；关掉的不探测；不可用时 reason 给出原因码（同助手设置的 MCP 列表），探测失败时 error 给出原文。
// mcp.json 解析失败时返回空表。
func (s *Service) GateTools(ctx context.Context) (apigen.AssistantGateToolList, error) {
	out := apigen.AssistantGateToolList{Servers: []apigen.AssistantGateServer{}}
	servers, err := s.globalMCP()
	if errors.Is(err, errMCPUnparsable) {
		slog.Warn("coord: 全局 mcp.json 无法解析", "err", err)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	st, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		return out, err
	}
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return out, err
	}
	research, err := s.gateResearchTools(ctx)
	if err != nil {
		return out, err
	}
	out.Servers = make([]apigen.AssistantGateServer, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		out.Servers[i] = apigen.AssistantGateServer{
			Name: srv.Name, Enabled: !slices.Contains(settings.disabled, srv.Name), Usable: srv.Usable,
			Untrusted: slices.Contains(st.UntrustedServers, srv.Name), Tools: []apigen.AssistantGateTool{},
		}
		switch {
		case !srv.Usable:
			if srv.Reason != "" {
				r := apigen.AssistantMcpServerReason(srv.Reason)
				out.Servers[i].Reason = &r
			}
		case out.Servers[i].Enabled:
			// 各服务器并行探测（单个最长 mcpProbeTimeout）；每个 goroutine 只写自己那一项
			wg.Go(func() {
				item := &out.Servers[i]
				tools, err := s.mcpServerTools(ctx, srv)
				if err != nil {
					msg := errMessage(err)
					item.Error = &msg
					return
				}
				for _, t := range tools {
					item.Tools = append(item.Tools, gateToolAPI(st, srv.Name, t.Name, t.Title, t.Description,
						t.Annotations, slices.Contains(research[srv.Name], t.Name)))
				}
			})
		}
	}
	wg.Wait()
	return out, nil
}

// gateToolAPI 是工具表的一行：注解、当前的工具级覆盖与判定预览（与出站代理一样把缓存里的注解交给引擎）。
func gateToolAPI(st gate.Settings, server, name, title, description string, ann mcpprobe.Annotations, research bool) apigen.AssistantGateTool {
	item := apigen.AssistantGateTool{
		Name: name, ResearchTool: research,
		Annotations: apigen.AssistantGateAnnotations{
			ReadOnlyHint: ann.ReadOnlyHint, DestructiveHint: ann.DestructiveHint,
			IdempotentHint: ann.IdempotentHint, OpenWorldHint: ann.OpenWorldHint,
		},
		Preview: apigen.AssistantGatePreview(gate.Preview(st, server, name, &ann, research)),
	}
	if title == "" {
		title = ann.Title
	}
	if title != "" {
		item.Title = &title
	}
	if description != "" {
		item.Description = &description
	}
	target := server + "/" + name
	if i := slices.IndexFunc(st.ToolRules, func(r gate.ToolRule) bool { return r.Surface == gate.SurfaceMCP && r.Target == target }); i >= 0 {
		d := apigen.AssistantGateToolDecision(st.ToolRules[i].Decision)
		item.Override = &d
	}
	return item
}

// gateResearchTools 读后台研究可用的 MCP 工具（服务器名 → 工具名），口径同出站路由的 ResearchTools：只在研究总开关与
// MCP 检查都开着时有效；没有设置行或解析失败时为空表。
func (s *Service) gateResearchTools(ctx context.Context) (map[string][]string, error) {
	tools := map[string][]string{}
	row, err := s.st.Q.GetResearchSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return tools, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Enabled != 1 || row.Mcp != 1 {
		return tools, nil
	}
	lenient(row.McpTools, &tools)
	return tools, nil
}

// ---- 审查记录 ----

// GateReviews 列出审查记录（GET assistant/gate/reviews），从新到旧；游标是上一页最后一条的 `createdAt:id`。
func (s *Service) GateReviews(ctx context.Context, p apigen.ListAssistantGateReviewsParams) (apigen.AssistantGateReviewPage, error) {
	limit := gateReviewsDefault
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > gateReviewsMax {
			return apigen.AssistantGateReviewPage{}, errf(CodeInvalid, "limit: must be 1..%d", gateReviewsMax)
		}
		limit = *p.Limit
	}
	q := db.ListGateReviewsParams{ThreadID: p.ThreadID, Limit: int64(limit + 1)}
	if p.Surface != nil {
		if !p.Surface.Valid() {
			return apigen.AssistantGateReviewPage{}, errf(CodeInvalid, "surface: must be one of mcp, oryn")
		}
		v := string(*p.Surface)
		q.Surface = &v
	}
	if p.Outcome != nil {
		if !p.Outcome.Valid() {
			return apigen.AssistantGateReviewPage{}, errf(CodeInvalid, "outcome: unknown outcome %q", *p.Outcome)
		}
		v := string(*p.Outcome)
		q.Outcome = &v
	}
	if p.Cursor != nil {
		at, id, ok := strings.Cut(*p.Cursor, ":")
		ts, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || id == "" {
			return apigen.AssistantGateReviewPage{}, errf(CodeInvalid, "cursor: invalid cursor")
		}
		q.BeforeAt, q.BeforeID = &ts, &id
	}
	rows, err := s.st.Q.ListGateReviews(ctx, q)
	if err != nil {
		return apigen.AssistantGateReviewPage{}, err
	}
	page := apigen.AssistantGateReviewPage{Items: make([]apigen.AssistantGateReview, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next := strconv.FormatInt(last.CreatedAt, 10) + ":" + last.ID
		page.NextCursor = &next
	}
	for _, rv := range rows {
		page.Items = append(page.Items, gateReviewAPI(rv))
	}
	return page, nil
}

// gateReviewAPI 是一条审查记录：不含重放用的 request，改给截断到 gateReviewArgsMax 的参数摘要；展示字段从判官结论与卡面展开。
func gateReviewAPI(rv db.GateReview) apigen.AssistantGateReview {
	out := apigen.AssistantGateReview{
		ID: rv.ID, BotID: rv.BotID, ThreadID: rv.ThreadID, Surface: apigen.AssistantGateSurface(rv.Surface), Target: rv.Target,
		Fingerprint: rv.Fingerprint, Path: rv.Path, Stage: int(rv.Stage), LatencyMs: rv.LatencyMs, Model: rv.Model,
		Recipients: int(rv.Recipients), NewRecipients: int(rv.NewRecipients), AuthorizedBy: []string{},
		ScheduleID: rv.ScheduleID, Outcome: apigen.AssistantGateOutcome(rv.Outcome), Reason: rv.Reason,
		ConfirmationID: rv.ConfirmationID, OwnerTurn: rv.OwnerTurn, CreatedAt: rv.CreatedAt, DecidedAt: rv.DecidedAt,
	}
	lenient(rv.AuthorizedBy, &out.AuthorizedBy)
	if out.AuthorizedBy == nil {
		out.AuthorizedBy = []string{}
	}
	var card gateCardData
	lenient(rv.Card, &card)
	args, truncated := string(gateReviewArgs(rv)), false
	if args == "" {
		args, truncated = card.Args, card.ArgsTruncated
	}
	if len(args) > gateReviewArgsMax {
		args, truncated = strings.ToValidUTF8(args[:gateReviewArgsMax], ""), true
	}
	out.Args, out.ArgsTruncated = args, truncated

	var as gate.Assessment
	if rv.Verdict != nil && json.Unmarshal([]byte(*rv.Verdict), &out.Verdict) == nil {
		_ = json.Unmarshal([]byte(*rv.Verdict), &as)
	}
	out.ActionDescription = nonEmptyPtr(as.ActionDescription, card.ActionDescription)
	out.Effect = nonEmptyPtr(as.Effect, card.Effect)
	out.Floor = nonEmptyPtr(string(card.Floor))
	out.Quota = nonEmptyPtr(string(card.Quota))
	if card.Surface != "" {
		out.Audience = &apigen.AssistantGateAudience{
			Recipients: card.Audience.Recipients, Internal: card.Audience.Internal,
			External: card.Audience.External, New: card.Audience.New,
		}
	}
	if t := card.Trigger; t.Kind != "" {
		out.Trigger = &apigen.AssistantGateTrigger{
			Kind: t.Kind, ScheduleID: nonEmptyPtr(t.ScheduleID), ScheduleName: nonEmptyPtr(t.ScheduleName), Label: nonEmptyPtr(t.Label),
		}
	}
	return out
}

// gateReviewArgs 从重放用的 request 里取出参数：MCP 为 tools/call 体的 params.arguments，oryn 为 args。取不到时为空。
func gateReviewArgs(rv db.GateReview) json.RawMessage {
	if masked, ok := parseMaskedGateRequest(rv.Request); ok {
		rv.Request = string(masked)
	}
	switch gate.Surface(rv.Surface) {
	case gate.SurfaceMCP:
		var req struct {
			Body struct {
				Params struct {
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			} `json:"body"`
		}
		if json.Unmarshal([]byte(rv.Request), &req) == nil {
			return req.Body.Params.Arguments
		}
	case gate.SurfaceOryn:
		var req apiConfirmArgs
		if json.Unmarshal([]byte(rv.Request), &req) == nil {
			return req.Args
		}
	}
	return nil
}

// nonEmptyPtr 返回第一个非空值的指针；都为空时为 nil。
func nonEmptyPtr(vs ...string) *string {
	for _, v := range vs {
		if v != "" {
			return &v
		}
	}
	return nil
}

// ---- 统计 ----

// gateCardOutcomes 是出了卡的记录的结果（排队、亮着、已作答、过期与批准后执行失败）。
var gateCardOutcomes = []string{"queued", "carded", "approved", "denied", "expired", "failed"}

// GateStats 是近 gateStatsDays 天的统计（GET assistant/gate/stats）：主人时区里含今天在内的自然日，按天分桶、从旧到新。
func (s *Service) GateStats(ctx context.Context) (apigen.AssistantGateStats, error) {
	loc := s.gateLocation(ctx)
	now := s.cfg.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day()-(gateStatsDays-1), 0, 0, 0, 0, loc)
	out := apigen.AssistantGateStats{Timezone: loc.String(), Since: start.UnixMilli(), Days: make([]apigen.AssistantGateStatDay, 0, gateStatsDays)}
	var total gateCounts
	for i := range gateStatsDays {
		// 按日历日加，夏令时切换的那天不是 24 小时
		day := time.Date(start.Year(), start.Month(), start.Day()+i, 0, 0, 0, 0, loc)
		next := time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, loc)
		rows, err := s.st.Q.GateReviewStatsBetween(ctx, db.GateReviewStatsBetweenParams{Since: day.UnixMilli(), Until: next.UnixMilli()})
		if err != nil {
			return apigen.AssistantGateStats{}, err
		}
		var c gateCounts
		for _, r := range rows {
			c.add(r)
		}
		total.merge(c)
		out.Days = append(out.Days, apigen.AssistantGateStatDay{Date: day.Format(time.DateOnly), Start: day.UnixMilli(), Counts: c.api()})
	}
	out.Totals = total.api()
	return out, nil
}

// gateCounts 累计统计口径（见 getAssistantGateStats 的说明）。
type gateCounts struct {
	calls, skipped, reviewed, blocked, cards, floorCards, quotaCards int
	latencyMs                                                        int64
}

func (c *gateCounts) add(r db.GateReviewStatsBetweenRow) {
	n := int(r.N)
	c.calls += n
	switch {
	case r.Outcome == "skipped":
		c.skipped += n
	case r.Outcome == "blocked":
		c.blocked += n
	case slices.Contains(gateCardOutcomes, r.Outcome):
		c.cards += n
		switch gate.Path(r.Path) {
		case gate.PathFloor:
			c.floorCards += n
		case gate.PathQuota:
			c.quotaCards += n
		}
	}
	if r.Stage > 0 {
		c.reviewed += n
		c.latencyMs += r.LatencyMs
	}
}

func (c *gateCounts) merge(o gateCounts) {
	c.calls += o.calls
	c.skipped += o.skipped
	c.reviewed += o.reviewed
	c.blocked += o.blocked
	c.cards += o.cards
	c.floorCards += o.floorCards
	c.quotaCards += o.quotaCards
	c.latencyMs += o.latencyMs
}

func (c gateCounts) api() apigen.AssistantGateStatCounts {
	out := apigen.AssistantGateStatCounts{
		Calls: c.calls, Skipped: c.skipped, Reviewed: c.reviewed, Blocked: c.blocked,
		Cards: c.cards, FloorCards: c.floorCards, QuotaCards: c.quotaCards,
	}
	if c.reviewed > 0 {
		out.AvgLatencyMs = c.latencyMs / int64(c.reviewed)
	}
	return out
}
