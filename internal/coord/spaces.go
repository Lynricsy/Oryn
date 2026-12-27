package coord

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const (
	maxSpaceName = 100
	maxSpaceGoal = 2000
)

// SpaceToAPI 把 spaces 行转成 API 形态。
func SpaceToAPI(r db.Space) apigen.Space {
	return apigen.Space{
		ID: r.ID, Name: r.Name, Goal: r.Goal, Icon: r.Icon, ProjectID: r.ProjectID, NotifyLevel: apigen.SpaceNotifyLevel(r.NotifyLevel), ReviewMode: apigen.SpaceReviewMode(r.ReviewMode), ThreadID: r.ThreadID,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ArchivedAt: r.ArchivedAt,
	}
}

// checkProject 确认项目存在；不存在 → not_found。
func (s *Service) checkProject(ctx context.Context, id string) error {
	if _, err := s.st.Q.GetProject(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errf(CodeNotFound, "project not found")
		}
		return err
	}
	return nil
}

// checkSpaceName 校验名称长度与唯一性（self 为改名的 Space 自身）。
func (s *Service) checkSpaceName(ctx context.Context, name, self string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxSpaceName {
		return "", errf(CodeInvalid, "space name must be 1-%d characters", maxSpaceName)
	}
	other, err := s.st.Q.GetSpaceByName(ctx, name)
	switch {
	case err == nil && other.ID != self:
		return "", errf(CodeSpaceNameTaken, "a Space named %q already exists", name)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	return name, nil
}

// spaceIcon 校验图标：nil 或空串 → nil（未设置 / 清除）；否则须是单个字形。
func spaceIcon(v *string) (*string, error) {
	icon, ok := glyph.ParseIcon(v)
	if !ok {
		return nil, errf(CodeInvalid, "icon must be a single glyph of at most %d bytes", glyph.MaxIconBytes)
	}
	return icon, nil
}

// CreateSpace 建 Space：确保协调 orb → 建聊天线程（kind = space）→ 写 spaces 行（失败则删掉刚建的线程）。
func (s *Service) CreateSpace(ctx context.Context, in apigen.SpaceCreate) (apigen.Space, error) {
	name, err := s.checkSpaceName(ctx, in.Name, "")
	if err != nil {
		return apigen.Space{}, err
	}
	goal := ""
	if in.Goal != nil {
		goal = strings.TrimSpace(*in.Goal)
	}
	if utf8.RuneCountInString(goal) > maxSpaceGoal {
		return apigen.Space{}, errf(CodeInvalid, "goal must be at most %d characters", maxSpaceGoal)
	}
	icon, err := spaceIcon(in.Icon)
	if err != nil {
		return apigen.Space{}, err
	}
	var projectID *string
	if in.ProjectID != nil && *in.ProjectID != "" {
		if err := s.checkProject(ctx, *in.ProjectID); err != nil {
			return apigen.Space{}, err
		}
		projectID = in.ProjectID
	}
	if err := s.checkHost(ctx); err != nil {
		return apigen.Space{}, err
	}
	orbID, err := s.EnsureOrb(ctx)
	if err != nil {
		return apigen.Space{}, err
	}
	id := ids.New("spc")
	now := s.nowMs()
	_, err = s.th.CreateCoordinator(ctx, threads.CoordinatorParams{
		Kind: threads.KindSpace, OrbID: orbID, Title: name, SpaceID: id, Model: s.cfg.Model,
		// spaces 行与聊天线程同一事务写入：agent 一启动就要按 Space 生成系统提示词
		Extra: func(q *db.Queries, threadID string) error {
			return q.CreateSpace(ctx, db.CreateSpaceParams{
				ID: id, Name: name, Goal: goal, Icon: icon, ProjectID: projectID, ThreadID: threadID, CreatedAt: now, UpdatedAt: now,
			})
		},
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return apigen.Space{}, errf(CodeSpaceNameTaken, "a Space named %q already exists", name)
		}
		return apigen.Space{}, err
	}
	return s.GetSpace(ctx, id)
}

// GetSpace 返回 Space；不存在 → space_not_found。
func (s *Service) GetSpace(ctx context.Context, id string) (apigen.Space, error) {
	r, err := s.st.Q.GetSpace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.Space{}, errf(CodeSpaceNotFound, "space not found")
	}
	if err != nil {
		return apigen.Space{}, err
	}
	return SpaceToAPI(r), nil
}

// ListSpaces 列出 Space（按名称）；archived 为真时含已归档的。
func (s *Service) ListSpaces(ctx context.Context, archived bool) ([]apigen.Space, error) {
	rows, err := s.st.Q.ListSpaces(ctx, archived)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.Space, 0, len(rows))
	for _, r := range rows {
		out = append(out, SpaceToAPI(r))
	}
	return out, nil
}

// UpdateSpace 改 Space：改名同步聊天线程标题；名称 / 目标 / 项目变化后让协调 agent 在静止后以新的系统提示词重启；
// archived 同步归档聊天线程。
func (s *Service) UpdateSpace(ctx context.Context, id string, p apigen.SpacePatch) (apigen.Space, error) {
	cur, err := s.st.Q.GetSpace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.Space{}, errf(CodeSpaceNotFound, "space not found")
	}
	if err != nil {
		return apigen.Space{}, err
	}
	next := db.UpdateSpaceParams{ID: id, Name: cur.Name, Goal: cur.Goal, SetIcon: p.Icon != nil, ProjectID: cur.ProjectID, ArchivedAt: cur.ArchivedAt, UpdatedAt: s.nowMs()}
	if p.Name != nil {
		if next.Name, err = s.checkSpaceName(ctx, *p.Name, id); err != nil {
			return apigen.Space{}, err
		}
	}
	if p.Goal != nil {
		next.Goal = strings.TrimSpace(*p.Goal)
		if utf8.RuneCountInString(next.Goal) > maxSpaceGoal {
			return apigen.Space{}, errf(CodeInvalid, "goal must be at most %d characters", maxSpaceGoal)
		}
	}
	if p.Icon != nil {
		if next.Icon, err = spaceIcon(p.Icon); err != nil {
			return apigen.Space{}, err
		}
	}
	if p.ProjectID != nil {
		next.ProjectID = nil
		if *p.ProjectID != "" {
			if err := s.checkProject(ctx, *p.ProjectID); err != nil {
				return apigen.Space{}, err
			}
			next.ProjectID = p.ProjectID
		}
	}
	if p.NotifyLevel != nil {
		if !p.NotifyLevel.Valid() {
			return apigen.Space{}, errf(CodeInvalid, "notifyLevel must be all, important or off")
		}
		next.NotifyLevel = (*string)(p.NotifyLevel)
	}
	if p.ReviewMode != nil {
		if !p.ReviewMode.Valid() {
			return apigen.Space{}, errf(CodeInvalid, "reviewMode must be off, auto or all")
		}
		next.ReviewMode = (*string)(p.ReviewMode)
	}
	archiveChange := 0 // 1 = 归档，-1 = 取消归档
	if p.Archived != nil {
		switch {
		case *p.Archived && cur.ArchivedAt == nil:
			now := next.UpdatedAt
			next.ArchivedAt, archiveChange = &now, 1
		case !*p.Archived && cur.ArchivedAt != nil:
			next.ArchivedAt, archiveChange = nil, -1
		}
	}
	projectChanged := !eqStr(next.ProjectID, cur.ProjectID)
	var names map[string]string
	if archiveChange == 1 {
		if names, err = s.openSenderNames(ctx, cur); err != nil {
			return apigen.Space{}, err
		}
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if archiveChange == 1 {
			if err := s.closeSpaceMessages(ctx, q, cur, spaceStatusArchived, names); err != nil {
				return err
			}
		}
		if projectChanged {
			// 引用只记密钥名：不删的话，新项目的同名密钥会未经主人重新引用就注册给协调者
			if err := q.DropSpaceProjectSecretRefs(ctx, db.DropSpaceProjectSecretRefsParams{SpaceID: id, NextProjectID: next.ProjectID}); err != nil {
				return err
			}
		}
		_, err := q.UpdateSpace(ctx, next)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return apigen.Space{}, errf(CodeSpaceNameTaken, "a Space named %q already exists", next.Name)
		}
		return apigen.Space{}, err
	}
	if len(names) > 0 {
		s.spaceMailDue.Store(true)
		s.kick()
	}
	if s.sched != nil && projectChanged {
		s.sched.ScopeChanged(context.WithoutCancel(ctx))
	}
	if next.Name != cur.Name {
		if err := s.th.SetCoordinatorTitle(ctx, cur.ThreadID, next.Name); err != nil {
			return apigen.Space{}, err
		}
	}
	switch archiveChange {
	case 1:
		if err := s.th.Archive(ctx, cur.ThreadID); err != nil {
			return apigen.Space{}, err
		}
	case -1:
		no := false
		if _, err := s.th.Patch(ctx, cur.ThreadID, apigen.ThreadPatch{Archived: &no}); err != nil {
			return apigen.Space{}, err
		}
	}
	if next.Name != cur.Name || next.Goal != cur.Goal || projectChanged {
		s.th.RefreshAgent(ctx, cur.ThreadID)
	}
	return s.GetSpace(ctx, id)
}

// DeleteSpace 删 Space（契约 C4）：耗时的 agent.stop 在事务之前；随后在删聊天线程行的同一事务里依次记下 Space 内的
// 工作线程、告诉还在等答复的协调者不会再有答复、把挂在它上面的「新建线程」定时与工作线程移出、删 spaces 行。与「复核 Space + 写引用」的事务串行，
// 不会留下指向已删 Space 的引用。提交后推送被移出线程的 index。
func (s *Service) DeleteSpace(ctx context.Context, id string) error {
	cur, err := s.st.Q.GetSpace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return errf(CodeSpaceNotFound, "space not found")
	}
	if err != nil {
		return err
	}
	names, err := s.openSenderNames(ctx, cur)
	if err != nil {
		return err
	}
	var moved []string
	inTx := func(q *db.Queries) error {
		moved = moved[:0]
		if err := s.closeSpaceMessages(ctx, q, cur, spaceStatusDeleted, names); err != nil {
			return err
		}
		rows, err := q.ListThreads(ctx, db.ListThreadsParams{SpaceID: &id})
		if err != nil {
			return err
		}
		for _, t := range rows {
			if t.Kind == threads.KindWork {
				moved = append(moved, t.ID)
			}
		}
		if err := q.ClearSpaceSchedules(ctx, &id); err != nil {
			return err
		}
		if err := q.ClearSpaceThreads(ctx, id); err != nil {
			return err
		}
		_, err = q.DeleteSpace(ctx, id)
		return err
	}
	err = s.th.DeleteSpaceThread(ctx, cur.ThreadID, inTx)
	if errors.Is(err, threads.ErrNotFound) {
		// 聊天线程已不存在：同一段单独成一个事务
		err = s.st.Tx(ctx, inTx)
	}
	if err != nil {
		return err
	}
	if len(names) > 0 {
		s.spaceMailDue.Store(true)
		s.kick()
	}
	for _, tid := range moved {
		s.th.Publish(ctx, tid)
	}
	return nil
}

// CreateConversation 新建一个全局助手对话（无标题，由 omp 自动起标题）。p 只取第一条用户消息与模型、思考档位
// （Prompt、Images、Files、Model、ThinkingLevel；全空 = 空对话）、首页草稿认领（HomeDraft）与所属 Bot（BotID，空 = 主 Bot），
// Kind 与 OrbID 由这里填；
// Model 为空用默认模型。主 Bot 的对话在有就绪的备用对话时直接认领它（agent 已在跑，免冷启动），否则新建并起 agent；
// 备用对话只给主 Bot 预热，专职 Bot 的对话按需新建（M44）。
func (s *Service) CreateConversation(ctx context.Context, p threads.CoordinatorParams) (apigen.Thread, error) {
	botID := p.BotID
	if botID == "" {
		botID = bots.PrimaryID
	}
	b, err := s.activeBot(ctx, botID)
	if err != nil {
		return apigen.Thread{}, err
	}
	if err := s.checkHost(ctx); err != nil {
		return apigen.Thread{}, err
	}
	orbID, err := s.EnsureOrb(ctx)
	if err != nil {
		return apigen.Thread{}, err
	}
	defModel, defThinking := s.botDefaults(ctx, b)
	if p.Model == "" {
		p.Model = defModel
	}
	if p.ThinkingLevel == "" {
		p.ThinkingLevel = defThinking
	}
	params := threads.CoordinatorParams{
		Kind: threads.KindAssistant, OrbID: orbID, Model: p.Model, ThinkingLevel: p.ThinkingLevel,
		Prompt: p.Prompt, Images: p.Images, Files: p.Files, HomeDraft: p.HomeDraft, BotID: botID,
	}
	if botID == bots.PrimaryID {
		if t, ok, err := s.claimSpare(ctx, orbID, params); ok || err != nil {
			return t, err
		}
	}
	return s.th.CreateCoordinator(ctx, params)
}

// activeBot 返回未归档的 Bot：不存在 → not_found，已归档 → invalid_request。
func (s *Service) activeBot(ctx context.Context, botID string) (db.Bot, error) {
	b, err := s.st.Q.GetBot(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Bot{}, errf(CodeNotFound, "no bot %s", botID)
	}
	if err != nil {
		return db.Bot{}, err
	}
	if b.ArchivedAt != nil {
		return db.Bot{}, errf(CodeInvalid, "bot %s is archived", botID)
	}
	return b, nil
}

// EnsureMain 返回 Bot 的主线对话，没有则创建（M19；M44 起每个 Bot 一条，只由这里创建）。按 Bot 单飞：同一 Bot 的并发
// 调用只建一行，不同 Bot 互不等待。botID 为空 = 主 Bot。已有主线时原样返回（已归档的 Bot 返回它已归档的主线）；
// 新建时 Bot 必须存在且未归档。主线带固定标题（title_source = user），omp 不会改名。
func (s *Service) EnsureMain(ctx context.Context, botID string) (apigen.Thread, error) {
	if botID == "" {
		botID = bots.PrimaryID
	}
	bm := s.botMain(botID)
	bm.ensureMu.Lock()
	defer bm.ensureMu.Unlock()
	row, err := s.st.Q.GetMainThreadByBot(ctx, botID)
	if err == nil {
		s.setMainID(botID, row.ID)
		return s.th.Get(ctx, row.ID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return apigen.Thread{}, err
	}
	b, err := s.activeBot(ctx, botID)
	if err != nil {
		return apigen.Thread{}, err
	}
	if err := s.checkHost(ctx); err != nil {
		return apigen.Thread{}, err
	}
	orbID, err := s.EnsureOrb(ctx)
	if err != nil {
		return apigen.Thread{}, err
	}
	defModel, defThinking := s.botDefaults(ctx, b)
	// M41 D5：Bot 自己设的思考档位覆盖设置里的档位（只管主线）
	if b.Effort != nil && *b.Effort != "" {
		defThinking = *b.Effort
	}
	t, err := s.th.CreateCoordinator(ctx, threads.CoordinatorParams{
		Kind: threads.KindAssistant, Main: true, BotID: botID, OrbID: orbID, Model: defModel, ThinkingLevel: defThinking, Title: "Main",
	})
	if err == nil {
		s.setMainID(botID, t.ID)
	}
	return t, err
}

// Progress 返回 Space 近 days 天（含今天，按 loc 的自然日）的进度：shipped = 当日标记为已交付；
// archived = 当日归档且未标记已交付；open = 当日结束时已创建且未归档。
func (s *Service) Progress(ctx context.Context, id string, days int, loc *time.Location) (apigen.SpaceProgress, error) {
	if _, err := s.GetSpace(ctx, id); err != nil {
		return apigen.SpaceProgress{}, err
	}
	if days <= 0 {
		days = 30
	}
	days = min(days, 90)
	if loc == nil {
		loc = time.UTC
	}
	rows, err := s.st.Q.ListSpaceThreadTimes(ctx, id)
	if err != nil {
		return apigen.SpaceProgress{}, err
	}
	return progress(rows, s.cfg.Now().In(loc), days), nil
}

// progress 是 Progress 的纯计算部分。
func progress(rows []db.ListSpaceThreadTimesRow, now time.Time, days int) apigen.SpaceProgress {
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	out := apigen.SpaceProgress{Days: make([]apigen.SpaceProgressDay, 0, days)}
	for i := days - 1; i >= 0; i-- {
		start := today.AddDate(0, 0, -i)
		end := start.AddDate(0, 0, 1)
		s0, e0 := start.UnixMilli(), end.UnixMilli()
		d := apigen.SpaceProgressDay{Date: start.Format("2006-01-02")}
		for _, r := range rows {
			in := func(ts *int64) bool { return ts != nil && *ts >= s0 && *ts < e0 }
			switch {
			case in(r.ShippedAt):
				d.Shipped++
			case in(r.ArchivedAt) && r.ShippedAt == nil:
				d.Archived++
			}
			if r.CreatedAt < e0 && (r.ArchivedAt == nil || *r.ArchivedAt >= e0) {
				d.Open++
			}
		}
		out.Days = append(out.Days, d)
	}
	return out
}

func eqStr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
