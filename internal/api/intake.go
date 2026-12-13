package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// intakeMaxFiles 是一次分享至多带几个文件（与建线程、投递消息的附件上限一致）。
const intakeMaxFiles = 20

// ListIntakeTargets 对应 `GET intake/targets`（M52）：分享进来的落点。顺序为全局助手 → 最近 8 条工作线程 → 未归档的
// 专职 Bot → 未归档的 Space；只读，不创建主线（主线还没有时省略 threadId）。
func (s *Server) ListIntakeTargets(w http.ResponseWriter, r *http.Request) {
	att, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	ctx := r.Context()
	out, err := s.intakeTargets(ctx)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out.Limits = apigen.IntakeLimits{AttachmentBytes: att.MaxBytes(), LibraryBytes: library.MaxBytes, MaxFiles: intakeMaxFiles}
	WriteJSON(w, http.StatusOK, out)
}

func (s *Server) intakeTargets(ctx context.Context) (apigen.IntakeTargets, error) {
	q := s.Store.Q
	out := apigen.IntakeTargets{Targets: []apigen.IntakeTarget{}, Projects: []apigen.IntakeProject{}}

	// Bot id → 主线；没有 bot_id 的旧主线按主 Bot（同 coord.loadMainIDs）
	mains, err := q.ListMainThreads(ctx)
	if err != nil {
		return out, err
	}
	mainOf := make(map[string]db.Thread, len(mains))
	for _, m := range mains {
		id := bots.PrimaryID
		if m.BotID != nil && *m.BotID != "" {
			id = *m.BotID
		}
		mainOf[id] = m
	}
	botTarget := func(kind apigen.IntakeTargetKind, b db.Bot) apigen.IntakeTarget {
		t := apigen.IntakeTarget{Kind: kind, Title: notify.BotName(b, func() string { return ownerAgentName(ctx, q) }),
			Avatar: notify.BotAvatar(b), Pool: apigen.IntakeTargetPoolLibrary}
		if kind == apigen.IntakeTargetKindBot {
			t.BotID = new(b.ID)
		}
		if m, ok := mainOf[b.ID]; ok && m.ArchivedAt == nil {
			t.ThreadID = new(m.ID)
		}
		return t
	}

	primary, err := q.GetPrimaryBot(ctx)
	switch {
	case err == nil:
		out.Targets = append(out.Targets, botTarget(apigen.IntakeTargetKindAssistant, primary))
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}

	recent, err := q.ListIntakeThreads(ctx)
	if err != nil {
		return out, err
	}
	for _, t := range recent {
		out.Targets = append(out.Targets, apigen.IntakeTarget{Kind: apigen.IntakeTargetKindThread, ThreadID: new(t.ID),
			Title: cardText(t.Title), Avatar: notify.ThreadAvatar(t.Title, t.Color), Pool: apigen.IntakeTargetPoolAttachments})
	}

	list, err := q.ListBots(ctx, false)
	if err != nil {
		return out, err
	}
	for _, b := range list {
		if b.IsPrimary == 0 {
			out.Targets = append(out.Targets, botTarget(apigen.IntakeTargetKindBot, b))
		}
	}

	spaces, err := q.ListSpaces(ctx, false)
	if err != nil {
		return out, err
	}
	for _, sp := range spaces {
		t := apigen.IntakeTarget{Kind: apigen.IntakeTargetKindSpace, SpaceID: new(sp.ID), ThreadID: new(sp.ThreadID),
			Title: cardText(sp.Name), Pool: apigen.IntakeTargetPoolLibrary}
		th, err := q.GetThread(ctx, sp.ThreadID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return out, err
		}
		t.Avatar = notify.ThreadAvatar(th.Title, th.Color)
		out.Targets = append(out.Targets, t)
	}

	projects, err := q.ListProjects(ctx, new(false))
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		out.Projects = append(out.Projects, apigen.IntakeProject{ID: p.ID, Name: p.Name})
	}
	return out, nil
}

// cardText 去掉 omp 标题卡前缀（`<图标> <代号>: `），只留正文；不是标题卡格式的原样返回。
func cardText(title string) string {
	if card, ok := glyph.ParseTitleCard(title); ok {
		return card.Text
	}
	return title
}

// ownerAgentName 是主人设置的 agent 身份名（主 Bot 没有名字时的回落）；读不到为空。
func ownerAgentName(ctx context.Context, q *db.Queries) string {
	if g, err := q.GetOwnerAgentIdentity(ctx); err == nil && g.AgentName != nil {
		return *g.AgentName
	}
	return ""
}
