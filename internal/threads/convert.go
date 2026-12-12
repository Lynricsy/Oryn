package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/portalhost"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Entry 是条目的线路形态（REST `GET threads/{id}/entries` 与 WS `entries` 共用）。
// 与 apigen.Entry 同形，但 payload 保持原始字节，避免把每行 JSON 解码成 map 再编码。
type Entry struct {
	Seq      int64           `json:"seq"`
	File     string          `json:"file"`
	EntryID  string          `json:"entryId"`
	ParentID *string         `json:"parentId,omitempty"`
	Type     string          `json:"type"`
	TS       *int64          `json:"ts,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	// Embeds 是该条目（助手消息）登记的媒体快照（M51；见 embeds.go）；没有时省略。
	Embeds []apigen.EntryEmbed `json:"embeds,omitempty"`
}

func entryFromDB(e db.Entry) Entry {
	return Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload}
}

// modelString / parseModel 在 threads.model 列（`<provider>/<id>`）与 ModelRef 之间转换。
func modelString(m *apigen.ModelRef) *string {
	if m == nil || m.Provider == "" || m.ID == "" {
		return nil
	}
	s := m.Provider + "/" + m.ID
	return &s
}

func parseModel(s *string) *apigen.ModelRef {
	if s == nil || *s == "" {
		return nil
	}
	p, id, ok := strings.Cut(*s, "/")
	if !ok {
		return nil
	}
	return &apigen.ModelRef{Provider: p, ID: id}
}

// ThreadToAPI 把线程行转换成 API 形态。
func ThreadToAPI(t db.Thread, labels []string) apigen.Thread {
	if labels == nil {
		labels = []string{}
	}
	out := apigen.Thread{
		ID:                t.ID,
		ProjectID:         t.ProjectID,
		OrbID:             t.OrbID,
		Title:             t.Title,
		TitleSource:       apigen.ThreadTitleSource(t.TitleSource),
		State:             apigen.ThreadState(t.State),
		StateChangedAt:    t.StateChangedAt,
		ParentThreadID:    t.ParentThreadID,
		ForkedFromEntryID: t.ForkedFromEntryID,
		LeafEntryID:       t.LeafEntryID,
		Model:             parseModel(t.Model),
		ThinkingLevel:     t.ThinkingLevel,
		Color:             t.Color,
		Pinned:            t.Pinned,
		SnoozedUntil:      t.SnoozedUntil,
		ArchivedAt:        t.ArchivedAt,
		Unread:            t.Unread,
		Labels:            labels,
		CreatedAt:         t.CreatedAt,
		UpdatedAt:         t.UpdatedAt,
		LastMessageAt:     t.LastMessageAt,
		LastPromptAt:      t.LastPromptAt,
		SpaceID:           t.SpaceID,
		ShippedAt:         t.ShippedAt,
	}
	if t.Kind != "" && t.Kind != KindWork {
		k := apigen.ThreadKind(t.Kind)
		out.Kind = &k
	}
	if t.Main == 1 {
		out.Main = new(true)
	}
	if t.BotID != nil && *t.BotID != "" {
		out.BotID = t.BotID
	}
	if t.OriginBotID != nil && *t.OriginBotID != "" {
		out.OriginBotID = t.OriginBotID
	}
	if t.ScheduleID != nil && t.ScheduleRun != nil {
		out.ScheduleRun = &apigen.ThreadScheduleRun{ScheduleID: *t.ScheduleID, Run: *t.ScheduleRun}
	}
	if t.Cwd != nil && *t.Cwd != "" {
		out.Cwd = t.Cwd
	}
	out.Worktree = parseWorktree(t.Worktree)
	return out
}

// orbAPI 把 orb 行转换成 API 形态（orbs.View），特性取活动 link 的 hello（M11b），附 M37 的 swap / rollback；
// 读库失败时记录并返回已有字段。
func (s *Service) orbAPI(ctx context.Context, o db.Orb) apigen.Orb {
	v, err := orbs.View(ctx, s.st.Reader(), o)
	if err != nil {
		slog.Warn("threads: 转换 orb 失败", "orb", o.ID, "err", err)
		return apigen.Orb{ID: o.ID, ProviderID: o.ProviderID, Type: o.Type, Image: o.Image, ProjectID: o.ProjectID,
			State: apigen.OrbState(o.State), StateChangedAt: o.StateChangedAt, CreatedAt: o.CreatedAt, ThreadIds: []string{}}
	}
	if _, f := s.orbs.Features(o.ID); f != nil {
		v.Features = f
	}
	if st, err := s.SwapStates(ctx, o.ID); err != nil {
		slog.Warn("threads: 读取 orb 搬迁状态失败", "orb", o.ID, "err", err)
	} else {
		ApplySwapState(&v, st[o.ID])
	}
	if s.reclaimer != nil {
		s.reclaimer.ApplyReclaim(ctx, &v)
	}
	return v
}

// portalTemplate 返回线程的 portal 地址模板（Config.PortalURLTemplate）；未配置或为空时 nil。
func (s *Service) portalTemplate(threadID string) *string {
	if s.cfg.PortalURLTemplate == nil {
		return nil
	}
	if v := s.cfg.PortalURLTemplate(threadID); v != "" {
		return &v
	}
	return nil
}

// shortCode 返回线程 portal 主机名里的短码（threads.short_code）；id 不是 UUIDv7 形态时为 nil。
func shortCode(threadID string) *string {
	if code, ok := portalhost.Code(threadID); ok {
		return &code
	}
	return nil
}

// threadError 返回线程 state=error 的原因：所在 orb 为 failed 时为 {orb_failed, reason}；否则线程 failed
// （agent 没能启动）时为 {agent_failed, reason}。reasons 缓存 orb id → orb 失败原因（nil = orb 未失败），供列表批量转换复用。
// 只取 s.mu（agent 失败原因），不取线程锁：publish 在持有 t.mu 时经 threadAPI 调到这里。
func (s *Service) threadError(ctx context.Context, t db.Thread, reasons map[string]*apigen.ThreadError) *apigen.ThreadError {
	if t.State != StateError {
		return nil
	}
	if e := s.orbError(ctx, t.OrbID, reasons); e != nil {
		return e
	}
	if reason, ok := s.agentFailReason(t.ID); ok {
		return newThreadError(apigen.AgentFailed, reason)
	}
	return s.agentCrashError(t.ID)
}

// orbError 返回 orb 为 failed 时的 {orb_failed, reason}，否则 nil；结果按 orb id 缓存在 reasons 里。
func (s *Service) orbError(ctx context.Context, orbID *string, reasons map[string]*apigen.ThreadError) *apigen.ThreadError {
	if orbID == nil {
		return nil
	}
	if e, ok := reasons[*orbID]; ok {
		return e
	}
	var out *apigen.ThreadError
	if o, err := s.st.Reader().GetOrb(ctx, *orbID); err == nil && o.State == orbStateFailed {
		reason, err := orbs.FailureReason(ctx, s.st.Reader(), o.ID)
		if err != nil {
			slog.Warn("threads: 读取 orb 失败原因失败", "orb", o.ID, "err", err)
		}
		out = newThreadError(apigen.OrbFailed, reason)
	}
	reasons[*orbID] = out
	return out
}

// threadAPI 读取线程行、标签与子线程计数（TH2-11：单线程走索引计数，不再全表扫描 threads）。
func (s *Service) threadAPI(ctx context.Context, t db.Thread) (apigen.Thread, error) {
	q := s.st.Reader()
	labels, err := q.ListThreadLabels(ctx, t.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	out := ThreadToAPI(t, labels)
	out.PortalURLTemplate = s.portalTemplate(t.ID)
	out.Error = s.threadError(ctx, t, map[string]*apigen.ThreadError{})
	out.Workspace = s.workspaceView(ctx, t)
	cs, err := q.CountDirectChildrenSummary(ctx, t.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	if cs.Total > 0 {
		total, done := int(cs.Total), int(cs.Done)
		out.ChildCount, out.ChildDoneCount = &total, &done
	}
	out.Activity = s.activityPtr(t.ID)
	out.PublicShares = s.publicShares(ctx, t.ID)
	pulls, err := q.ListThreadPulls(ctx, t.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	for _, p := range pulls {
		out.Pulls = append(out.Pulls, threadPullAPI(p))
	}
	task, err := s.threadTask(ctx, t.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	out.GithubTask = task
	// 推送状态：主项目那一行是 Thread.workState，关联项目的行进各自的 LinkedRepo.workState（M53）
	workRows, err := q.ListThreadWorkStatesByThread(ctx, t.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	works := make(map[string]db.ThreadWorkState, len(workRows))
	for _, w := range workRows {
		works[workKey(t.ID, w.ProjectID)] = w
	}
	if w, ok := works[workKey(t.ID, deref(t.ProjectID))]; ok && t.ProjectID != nil {
		out.WorkState = workStateAPI(w)
	}
	if orbID, err := s.linkedOrb(ctx, t); err != nil {
		return apigen.Thread{}, err
	} else if orbID != "" {
		repos, err := q.ListOrbRepos(ctx, orbID)
		if err != nil {
			return apigen.Thread{}, err
		}
		out.LinkedRepos = linkedReposAPI(t.ID, repos, works)
	}
	if t.Main == 1 {
		// 主线有多条提醒，单数的 schedule 摘要不适用
		return out, nil
	}
	sum, err := q.GetScheduleSummary(ctx, t.ID)
	switch {
	case err == nil:
		out.Schedule = &apigen.ThreadScheduleSummary{Enabled: sum.Enabled, NextRunAt: sum.NextRunAt}
	case !errors.Is(err, sql.ErrNoRows):
		return apigen.Thread{}, err
	}
	return out, nil
}

// linkedOrb 返回承载线程关联仓库挂载的 orb（M53）：线程的 orb；orb 已回收时取工作区归档的来源 orb；都没有时为空。
func (s *Service) linkedOrb(ctx context.Context, t db.Thread) (string, error) {
	if t.OrbID != nil && *t.OrbID != "" {
		return *t.OrbID, nil
	}
	if t.WorkspaceArchiveID == nil {
		return "", nil
	}
	a, err := s.st.Reader().GetWorkspaceArchive(ctx, *t.WorkspaceArchiveID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	}
	return a.OrbID, nil
}

// linkedOrbOf 同 linkedOrb，归档 → 来源 orb 取自预加载的 archiveOrbs（列表批量转换用）。
func linkedOrbOf(t db.Thread, archiveOrbs map[string]string) string {
	if t.OrbID != nil && *t.OrbID != "" {
		return *t.OrbID
	}
	if t.WorkspaceArchiveID != nil {
		return archiveOrbs[*t.WorkspaceArchiveID]
	}
	return ""
}

// mountsProject 报告挂载清单里有没有 projectID。
func mountsProject(repos []db.ListOrbReposRow, projectID string) bool {
	for _, r := range repos {
		if r.ProjectID == projectID {
			return true
		}
	}
	return false
}

// workKey 是推送状态行在按线程与项目分组的表里的键（线程 id + NUL + 项目 id）。
func workKey(threadID, projectID string) string { return threadID + "\x00" + projectID }

// linkedReposAPI 把 orb 的挂载行转成 Thread.linkedRepos（按挂载名排序，与查询一致），并带上线程在各关联项目仓库上的
// 推送状态（works 以 workKey 为键）；没有挂载时为 nil（字段省略）。
func linkedReposAPI(threadID string, repos []db.ListOrbReposRow, works map[string]db.ThreadWorkState) []apigen.LinkedRepo {
	if len(repos) == 0 {
		return nil
	}
	out := make([]apigen.LinkedRepo, len(repos))
	for i, r := range repos {
		out[i] = apigen.LinkedRepo{
			ProjectID: r.ProjectID, ProjectName: r.Name, MountName: r.MountName,
			State: apigen.LinkedRepoState(r.State), Error: r.Error, BaseBranch: r.BaseBranch,
		}
		if repo := orbs.RepoLabel(r.RepoUrl, r.Hosted); repo != "" {
			out[i].Repo = &repo
		}
		if w, ok := works[workKey(threadID, r.ProjectID)]; ok {
			out[i].WorkState = workStateAPI(w)
		}
	}
	return out
}

// workStateAPI 把推送状态行转成 API 形状：未推送数只在 unpushed 时给出。
func workStateAPI(w db.ThreadWorkState) *apigen.ThreadWorkState {
	out := &apigen.ThreadWorkState{
		State: apigen.ThreadWorkStateState(w.State), Uncommitted: int(w.Uncommitted), SampledAt: w.SampledAt, CheckedAt: w.CheckedAt,
	}
	if w.UncommittedTruncated != 0 {
		yes := true
		out.UncommittedTruncated = &yes
	}
	if w.State == string(apigen.ThreadWorkStateStateUnpushed) && w.Unpushed != nil && *w.Unpushed > 0 {
		n := int(*w.Unpushed)
		out.Unpushed = &n
	}
	return out
}

// threadTask 取单个线程的页头任务徽标：先取最新的 issue 任务，没有时取最新的发布哨兵行；都没有返回 nil。
// 一个线程按设计只挂其中一种（触发规则建 issue 线程，发布哨兵另建修复线程）；万一两者都在，issue 任务优先，
// 与列表（List）一致。
func (s *Service) threadTask(ctx context.Context, threadID string) (*apigen.GitHubThreadTask, error) {
	q := s.st.Reader()
	issue, err := q.GetThreadTaskSummary(ctx, threadID)
	switch {
	case err == nil:
		return issueTaskAPI(db.ListThreadTaskSummariesRow(issue)), nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	rel, err := q.GetThreadReleaseSummary(ctx, threadID)
	switch {
	case err == nil:
		return releaseTaskAPI(db.ListThreadReleaseSummariesRow(rel)), nil
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	default:
		return nil, err
	}
}

// issueTaskAPI 把线程的 issue 任务摘要转成页头徽标（M15 R15；单线程与列表共用）。仓库取线程项目的 repo_url 路径。
func issueTaskAPI(r db.ListThreadTaskSummariesRow) *apigen.GitHubThreadTask {
	return &apigen.GitHubThreadTask{
		Kind: apigen.GitHubThreadTaskKindIssue, Repo: repoPathOf(r.RepoUrl), Number: &r.Number, State: r.State,
	}
}

// releaseTaskAPI 把线程的发布哨兵摘要转成页头徽标（M15 步骤 6.1 / R15；单线程与列表共用）。github_releases 不存仓库名，
// 仓库同 issue 路径取线程项目的 repo_url 路径；状态原样取发布行（awaiting_ci / fixing / green / failed / superseded）。
func releaseTaskAPI(r db.ListThreadReleaseSummariesRow) *apigen.GitHubThreadTask {
	return &apigen.GitHubThreadTask{
		Kind: apigen.GitHubThreadTaskKindRelease, Repo: repoPathOf(r.RepoUrl), Version: &r.Version, State: r.State,
	}
}

// repoPathOf 取仓库地址的 owner/repo（去掉主机、结尾的 `.git` 与斜杠）；解析不出时返回空串。
func repoPathOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git"), "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// threadPullAPI 把线程 ↔ PR 关联摘要行转成 API 形态（单线程与列表共用；M14）。
func threadPullAPI(r db.ListThreadPullsRow) apigen.ThreadPull {
	out := apigen.ThreadPull{
		Repo: r.RepoFullName, Number: r.Number, Title: r.Title, State: apigen.ThreadPullState(r.State),
		Draft: r.Draft, URL: r.HtmlUrl, Listening: r.Listening,
	}
	if r.Checks != nil {
		c := apigen.ThreadPullChecks(*r.Checks)
		out.Checks = &c
	}
	return out
}

// childCounts 返回 父线程 id → [子线程数, 处于 idle 的子线程数]。
func (s *Service) childCounts(ctx context.Context) (map[string][2]int, error) {
	all, err := s.st.Reader().ListThreads(ctx, db.ListThreadsParams{})
	if err != nil {
		return nil, err
	}
	return childCountsOf(all), nil
}

func childCountsOf(all []db.Thread) map[string][2]int {
	out := map[string][2]int{}
	for _, t := range all {
		if t.ParentThreadID == nil {
			continue
		}
		c := out[*t.ParentThreadID]
		c[0]++
		if t.State == StateIdle {
			c[1]++
		}
		out[*t.ParentThreadID] = c
	}
	return out
}
