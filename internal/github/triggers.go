package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 触发规则的字段上限与数据块里的正文上限。
const (
	maxTriggerName    = 100
	maxTriggerPrompt  = 20000
	maxTriggerLabel   = 100
	maxTriggerBody    = 20000
	maxTriggerComment = 8000
	// 规则选项（M15）的上限
	maxTriggerLogins      = 50  // 维护者、评审机器人列表各自的条数
	maxTriggerLoginLen    = 100 // 单个登录名
	maxTriggerModels      = 20  // 模型池
	maxTriggerPrefix      = 200 // 发布哨兵的提交信息前缀
	maxAutocloseHours     = 720
	minTriggerDurationSec = 60
	maxTriggerDurationSec = 7 * 24 * 3600
)

// 触发事件（R12）。
const (
	evIssueOpened   = "issue_opened"
	evIssueReopened = "issue_reopened"
	evIssueLabeled  = "issue_labeled"
	evMention       = "mention"
	evPullOpened    = "pull_request_opened"
	evWorkflowRun   = "workflow_run_completed"
)

// githubSettingsPath 是 Web 上连接 GitHub 身份的设置页（无线程通知的落点）。
const githubSettingsPath = "/settings/git"

// 应用内通知直接落到 Agent 账号那一行，按钮文字按地址分「连接」与「重新授权」（Web 的 agentAccountAction）；推送只带路径部分。
const (
	githubAgentPath       = githubSettingsPath + "#github-agent"
	githubAgentReauthPath = githubSettingsPath + "?reauth=agent#github-agent"
)

// agentRequiredQuiet 之内同样的跳过通知只发一次。
const agentRequiredQuiet = 24 * time.Hour

func init() {
	on("issues", (*Service).onIssues)
	on("workflow_run", (*Service).onWorkflowRun)
}

var triggerEvents = map[string]bool{
	evIssueOpened: true, evIssueReopened: true, evIssueLabeled: true, evMention: true, evPullOpened: true, evWorkflowRun: true,
}

func triggerAPI(t db.GithubTrigger) apigen.GitHubTrigger {
	r := ruleOf(t)
	out := apigen.GitHubTrigger{
		ID: t.ID, ProjectID: t.ProjectID, Name: t.Name, Event: apigen.GitHubTriggerEvent(t.Event), Label: t.Label,
		Prompt: t.Prompt, Enabled: t.Enabled, Announce: t.Announce, RunCount: t.RunCount, LastRunAt: t.LastRunAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, HandToAssistant: t.HandToAssistant != 0,
		Drivers: new(apigen.GitHubTriggerDrivers(r.drivers)), Maintainers: r.maintainers, ReviewerBots: r.reviewerBots,
		Models: modelsOf(t), Thinking: t.Thinking, ImplAuth: new(t.ImplAuth), CommentOnlyReviews: new(t.CommentOnlyReviews),
		CompletionReminders: new(t.CompletionReminders), ReleasePrefix: t.ReleasePrefix, BotID: bots.PrimaryID,
	}
	if t.BotID != nil && *t.BotID != "" {
		out.BotID = *t.BotID
	}
	if t.AutocloseHours != nil {
		out.AutocloseHours = new(int(*t.AutocloseHours))
	}
	if t.MaxDurationSec != nil {
		out.MaxDurationSec = new(int(*t.MaxDurationSec))
	}
	return out
}

// triggerOriginBot 是规则建的线程的 Bot 来源（M48，写 threads.origin_bot_id）：交给助手的规则归它的 Bot（NULL = 主 Bot），
// 否则为空（没有 Bot 来源）。触发与发布哨兵同用；与 0110 的回填同一谓词。
func triggerOriginBot(t db.GithubTrigger) string {
	switch {
	case t.HandToAssistant == 0:
		return ""
	case t.BotID != nil && *t.BotID != "":
		return *t.BotID
	}
	return bots.PrimaryID
}

// triggerProject 读项目并要求已绑定。
func (s *Service) triggerProject(ctx context.Context, projectID string) (db.Project, error) {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		if isNoRows(err) {
			return prj, errf("not_found", "project not found")
		}
		return prj, err
	}
	if prj.GithubRepoID == nil || prj.GithubBindStatus != nil {
		return prj, errf("github_not_bound", "project is not bound to a GitHub repository")
	}
	return prj, nil
}

// triggerOptions 是创建与修改共用的规则选项（M15）；nil 表示不改（创建时取列默认值）。
type triggerOptions struct {
	drivers                                 *apigen.GitHubTriggerDrivers
	maintainers, reviewerBots               []string
	models                                  []apigen.ModelRef
	thinking                                *string
	implAuth, commentOnlyReviews, reminders *bool
	autocloseHours, maxDurationSec          *int
	releasePrefix                           *string
}

// apply 把选项写进 t 并校验：列表去空白、按登录名去重；思考级别规范为 omp 的级别；MaxDurationSec 为 0、Thinking 为空串
// 表示清除。
func (o triggerOptions) apply(t *db.GithubTrigger) error {
	if o.drivers != nil {
		if !o.drivers.Valid() {
			return errf("invalid_request", "drivers must be writers, writers_and_author or anyone")
		}
		t.Drivers = string(*o.drivers)
	}
	for _, l := range []struct {
		in   []string
		out  *string
		name string
	}{{o.maintainers, &t.Maintainers, "maintainers"}, {o.reviewerBots, &t.ReviewerBots, "reviewerBots"}} {
		if l.in == nil {
			continue
		}
		v, err := cleanLogins(l.in, l.name)
		if err != nil {
			return err
		}
		*l.out = v
	}
	if o.models != nil {
		if len(o.models) > maxTriggerModels {
			return errf("invalid_request", fmt.Sprintf("at most %d models", maxTriggerModels))
		}
		pool := make([]apigen.ModelRef, 0, len(o.models))
		for _, m := range o.models {
			m.Provider, m.ID = strings.TrimSpace(m.Provider), strings.TrimSpace(m.ID)
			if m.Provider == "" || m.ID == "" {
				return errf("invalid_request", "models need provider and id")
			}
			pool = append(pool, m)
		}
		b, _ := json.Marshal(pool)
		t.Models = string(b)
	}
	if o.thinking != nil {
		if strings.TrimSpace(*o.thinking) == "" {
			t.Thinking = nil
		} else {
			lv, ok := resolveThinking(*o.thinking)
			if !ok {
				return errf("invalid_request", "thinking must be off, low, medium, high, xhigh, max or persistent")
			}
			t.Thinking = &lv
		}
	}
	for _, b := range []struct {
		in  *bool
		out *bool
	}{{o.implAuth, &t.ImplAuth}, {o.commentOnlyReviews, &t.CommentOnlyReviews}, {o.reminders, &t.CompletionReminders}} {
		if b.in != nil {
			*b.out = *b.in
		}
	}
	if o.autocloseHours != nil {
		if *o.autocloseHours < 1 || *o.autocloseHours > maxAutocloseHours {
			return errf("invalid_request", fmt.Sprintf("autocloseHours must be 1–%d", maxAutocloseHours))
		}
		t.AutocloseHours = new(int64(*o.autocloseHours))
	}
	if o.maxDurationSec != nil {
		switch d := *o.maxDurationSec; {
		case d == 0:
			t.MaxDurationSec = nil
		case d < minTriggerDurationSec || d > maxTriggerDurationSec:
			return errf("invalid_request", fmt.Sprintf("maxDurationSec must be 0 or %d–%d", minTriggerDurationSec, maxTriggerDurationSec))
		default:
			t.MaxDurationSec = new(int64(d))
		}
	}
	if o.releasePrefix != nil {
		if *o.releasePrefix == "" {
			t.ReleasePrefix = nil
		} else {
			t.ReleasePrefix = new(*o.releasePrefix)
		}
	}
	return nil
}

// cleanLogins 规整登录名列表：去首尾空白、去掉空项、不区分大小写去重；返回 JSON 数组。
func cleanLogins(in []string, name string) (string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, l := range in {
		l = strings.TrimSpace(l)
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		if utf8.RuneCountInString(l) > maxTriggerLoginLen || strings.ContainsFunc(l, unicode.IsSpace) {
			return "", errf("invalid_request", name+" entries must be GitHub logins")
		}
		seen[strings.ToLower(l)] = true
		out = append(out, l)
	}
	if len(out) > maxTriggerLogins {
		return "", errf("invalid_request", fmt.Sprintf("at most %d %s", maxTriggerLogins, name))
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

// validateTrigger 校验并规整规则字段（name 去空白，非 issue_labeled 的 label 置空，非发布哨兵的前缀置空）。
func (s *Service) validateTrigger(ctx context.Context, t *db.GithubTrigger) error {
	t.Name = strings.TrimSpace(t.Name)
	if n := utf8.RuneCountInString(t.Name); n < 1 || n > maxTriggerName {
		return errf("invalid_request", "name must be 1–100 characters")
	}
	if n := utf8.RuneCountInString(t.Prompt); strings.TrimSpace(t.Prompt) == "" || n > maxTriggerPrompt {
		return errf("invalid_request", "prompt must be 1–20000 characters")
	}
	if !triggerEvents[t.Event] {
		return errf("invalid_request", "event must be issue_opened, issue_reopened, issue_labeled, mention, pull_request_opened or workflow_run_completed")
	}
	if t.Event != evIssueLabeled {
		t.Label = nil
	} else {
		if t.Label != nil {
			v := strings.TrimSpace(*t.Label)
			t.Label = &v
		}
		if t.Label == nil || *t.Label == "" || utf8.RuneCountInString(*t.Label) > maxTriggerLabel {
			return errf("invalid_request", "label must be 1–100 characters for issue_labeled")
		}
	}
	if t.Event != evWorkflowRun {
		t.ReleasePrefix = nil
	} else if t.ReleasePrefix != nil && utf8.RuneCountInString(*t.ReleasePrefix) > maxTriggerPrefix {
		return errf("invalid_request", fmt.Sprintf("releasePrefix must be at most %d characters", maxTriggerPrefix))
	}
	if t.Event == evMention {
		if _, err := s.st.Q.GetGithubIdentity(ctx, slotAgent); err != nil {
			if isNoRows(err) {
				return errf("github_agent_required", "connect the Agent account first")
			}
			return err
		}
	}
	return nil
}

// ListTriggers 列出项目的触发规则。
func (s *Service) ListTriggers(ctx context.Context, projectID string) ([]apigen.GitHubTrigger, error) {
	if _, err := s.st.Q.GetProject(ctx, projectID); err != nil {
		if isNoRows(err) {
			return nil, errf("not_found", "project not found")
		}
		return nil, err
	}
	rows, err := s.st.Q.ListGithubTriggers(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.GitHubTrigger, len(rows))
	for i, r := range rows {
		out[i] = triggerAPI(r)
	}
	return out, nil
}

// CreateTrigger 给已绑定的项目新建一条触发规则。归属 Bot（M44：交给助手时投给它的主线）取 in.BotID：省略或主 Bot
// 存 NULL；不存在或已归档的 Bot 回 invalid_request。
func (s *Service) CreateTrigger(ctx context.Context, projectID string, in apigen.GitHubTriggerInput) (apigen.GitHubTrigger, error) {
	if _, err := s.triggerProject(ctx, projectID); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	now := s.nowMs()
	t := db.GithubTrigger{
		ID: ids.New("ght"), ProjectID: projectID, Name: in.Name, Event: string(in.Event), Label: in.Label, Prompt: in.Prompt,
		Enabled: in.Enabled == nil || *in.Enabled, Announce: in.Announce == nil || *in.Announce, CreatedAt: now, UpdatedAt: now,
		Drivers: driversWritersAndAuthor, Maintainers: "[]", ReviewerBots: "[]", Models: "[]",
	}
	if in.HandToAssistant != nil && *in.HandToAssistant {
		t.HandToAssistant = 1
	}
	opts := triggerOptions{
		drivers: in.Drivers, maintainers: in.Maintainers, reviewerBots: in.ReviewerBots, models: in.Models, thinking: in.Thinking,
		implAuth: in.ImplAuth, commentOnlyReviews: in.CommentOnlyReviews, reminders: in.CompletionReminders,
		autocloseHours: in.AutocloseHours, maxDurationSec: in.MaxDurationSec, releasePrefix: in.ReleasePrefix,
	}
	if err := opts.apply(&t); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if err := s.validateTrigger(ctx, &t); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if err := s.setTriggerBot(ctx, &t, in.BotID); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.InsertGithubTrigger(ctx, db.InsertGithubTriggerParams{
			ID: t.ID, ProjectID: t.ProjectID, Name: t.Name, Event: t.Event, Label: t.Label, Prompt: t.Prompt,
			Enabled: t.Enabled, Announce: t.Announce, HandToAssistant: t.HandToAssistant, CreatedAt: t.CreatedAt,
			UpdatedAt: t.UpdatedAt, BotID: t.BotID,
		}); err != nil {
			return err
		}
		return q.SetGithubTriggerOptions(ctx, triggerOptionsParams(t))
	}); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	s.syncRepoWatchOf(ctx, projectID)
	s.changed()
	return triggerAPI(t), nil
}

func triggerOptionsParams(t db.GithubTrigger) db.SetGithubTriggerOptionsParams {
	return db.SetGithubTriggerOptionsParams{
		Drivers: t.Drivers, Maintainers: t.Maintainers, ReviewerBots: t.ReviewerBots, Models: t.Models, Thinking: t.Thinking,
		ImplAuth: t.ImplAuth, CommentOnlyReviews: t.CommentOnlyReviews, AutocloseHours: t.AutocloseHours,
		MaxDurationSec: t.MaxDurationSec, CompletionReminders: t.CompletionReminders, ReleasePrefix: t.ReleasePrefix,
		UpdatedAt: t.UpdatedAt, ID: t.ID,
	}
}

// UpdateTrigger 修改一条触发规则；修改后的结果须满足创建时的校验。归属 Bot 取 p.BotID：省略 = 沿用现值；
// 不存在或已归档的 Bot 回 invalid_request（沿用的现值不复核：主人仍可停用或修改已归档 Bot 名下的规则）。
func (s *Service) UpdateTrigger(ctx context.Context, id string, p apigen.GitHubTriggerPatch) (apigen.GitHubTrigger, error) {
	t, err := s.st.Q.GetGithubTrigger(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return apigen.GitHubTrigger{}, errf("not_found", "trigger not found")
		}
		return apigen.GitHubTrigger{}, err
	}
	if _, err := s.triggerProject(ctx, t.ProjectID); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if p.Name != nil {
		t.Name = *p.Name
	}
	if p.Event != nil {
		t.Event = string(*p.Event)
	}
	if p.Label != nil {
		t.Label = p.Label
	}
	if p.Prompt != nil {
		t.Prompt = *p.Prompt
	}
	if p.Enabled != nil {
		t.Enabled = *p.Enabled
	}
	if p.Announce != nil {
		t.Announce = *p.Announce
	}
	if p.HandToAssistant != nil {
		t.HandToAssistant = 0
		if *p.HandToAssistant {
			t.HandToAssistant = 1
		}
	}
	opts := triggerOptions{
		drivers: p.Drivers, maintainers: p.Maintainers, reviewerBots: p.ReviewerBots, models: p.Models, thinking: p.Thinking,
		implAuth: p.ImplAuth, commentOnlyReviews: p.CommentOnlyReviews, reminders: p.CompletionReminders,
		autocloseHours: p.AutocloseHours, maxDurationSec: p.MaxDurationSec, releasePrefix: p.ReleasePrefix,
	}
	if err := opts.apply(&t); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if err := s.validateTrigger(ctx, &t); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	if err := s.setTriggerBot(ctx, &t, p.BotID); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	t.UpdatedAt = s.nowMs()
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateGithubTrigger(ctx, db.UpdateGithubTriggerParams{
			Name: t.Name, Event: t.Event, Label: t.Label, Prompt: t.Prompt, Enabled: t.Enabled, Announce: t.Announce,
			HandToAssistant: t.HandToAssistant, BotID: t.BotID, UpdatedAt: t.UpdatedAt, ID: t.ID,
		}); err != nil {
			return err
		}
		return q.SetGithubTriggerOptions(ctx, triggerOptionsParams(t))
	}); err != nil {
		return apigen.GitHubTrigger{}, err
	}
	s.syncRepoWatchOf(ctx, t.ProjectID)
	s.changed()
	return triggerAPI(t), nil
}

// DeleteTrigger 删除一条触发规则。
func (s *Service) DeleteTrigger(ctx context.Context, id string) error {
	t, err := s.st.Q.GetGithubTrigger(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return errf("not_found", "trigger not found")
		}
		return err
	}
	n, err := s.st.Q.DeleteGithubTrigger(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return errf("not_found", "trigger not found")
	}
	s.syncRepoWatchOf(ctx, t.ProjectID)
	s.changed()
	return nil
}

// setTriggerBot 校验并写入规则的归属 Bot：botID 为 nil 时不动（UpdateGithubTrigger 整行替换，t 里是库里的现值）；
// 主 Bot 规范成 NULL。
func (s *Service) setTriggerBot(ctx context.Context, t *db.GithubTrigger, botID *string) error {
	if botID == nil {
		return nil
	}
	ref, err := schedule.BotRef(ctx, s.st.Q, *botID)
	switch {
	case errors.Is(err, schedule.ErrBotNotFound):
		return errf("invalid_request", "bot not found")
	case errors.Is(err, schedule.ErrBotArchived):
		return errf("invalid_request", "bot is archived; unarchive it or pick another bot")
	case err != nil:
		return err
	}
	t.BotID = ref
	return nil
}

// ---------- 匹配与触发 ----------

// triggerEvent 是一次可能触发规则的事件。
type triggerEvent struct {
	event  string // 规则事件（ev*）
	repoID int64
	repo   string // owner/repo
	// issue 是事件的 issue 或 PR（PR 事件里 PullRequest 置为非空，kind 因此是 pull request）。
	issue  hookIssue
	sender sender
	// assoc 是 sender 这条内容的 author_association：opened 取 issue / PR 的、mention 取评论的；
	// reopened 只在 sender 是作者时取；labeled 取不到，为空。
	assoc string
	// commentID / comment 是提及所在的评论（仅提及事件）。
	commentID int64
	comment   string
	// self 是防回流判定用的探针（isSelfEvent）。
	self selfProbe
	// manual 为真表示主人手动分诊：没开成时调用方当场拿到原因，不另发通知。
	manual bool
}

func (ev triggerEvent) isMention() bool { return ev.event == evMention }

func (ev triggerEvent) kind() string {
	if ev.issue.isPull() {
		return "pull request"
	}
	return "issue"
}

// pragmaSource 是可能带 `/model`、`/thinking` 指令的触发正文及其作者（R14）：提及取评论，其余取 issue / PR 正文。
func (ev triggerEvent) pragmaSource() (text, login, assoc string) {
	if ev.isMention() {
		return ev.comment, ev.sender.Login, ev.assoc
	}
	return ev.issue.body(), ev.issue.User.Login, ev.issue.AuthorAssociation
}

// triggerLabel 按 internal/coord/tools.go 的 label() 净化规则名：控制字符与换行→空格，`"`→`'`，`[`→`(`，`]`→`)`，截到 100 字符。
func triggerLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			return ' '
		case r == '"':
			return '\''
		case r == '[':
			return '('
		case r == ']':
			return ')'
		}
		return r
	}, s)
	return clip(s, 100)
}

// autocloseHours 是规则的自动关闭等待小时数（R18）；未配置时取 defaultAutocloseHours。
func autocloseHours(t db.GithubTrigger) int64 {
	if t.AutocloseHours != nil {
		return *t.AutocloseHours
	}
	return defaultAutocloseHours
}

// triggerAuthors 是触发事件里各段内容的作者关系：author 写了标题与正文，sender 触发事件（提及时写了评论）。关系是外部而
// Doubt 不是零值是没查到有没有写权限。
type triggerAuthors struct {
	author, sender           relation
	authorDoubt, senderDoubt doubt
}

// triggerPrompt 拼出新线程的首条提示词：首行、规则提示词（只替换五个变量），空一行后是不可信数据块。
func triggerPrompt(t db.GithubTrigger, ev triggerEvent, who triggerAuthors) string {
	n := ev.issue.Number
	head := fmt.Sprintf("[Oryn GitHub trigger \"%s\" on %s#%d — started automatically, not typed by the owner]", triggerLabel(t.Name), ev.repo, n)
	body := strings.NewReplacer(
		"{{repo}}", ev.repo, "{{number}}", fmt.Sprint(n), "{{kind}}", ev.kind(), "{{url}}", ev.issue.HTMLURL,
		"{{autoclose_hours}}", fmt.Sprint(autocloseHours(t)),
	).Replace(t.Prompt)
	labels := make([]string, 0, len(ev.issue.Labels))
	for _, l := range ev.issue.Labels {
		labels = append(labels, l.Name)
	}
	data := struct {
		Kind           string   `json:"kind"`
		Title          string   `json:"title"`
		Body           string   `json:"body"`
		Author         string   `json:"author"`
		AuthorRelation relation `json:"authorRelation"`
		Labels         []string `json:"labels"`
		Sender         string   `json:"sender"`
		SenderRelation relation `json:"senderRelation"`
		Comment        *string  `json:"comment,omitempty"`
	}{
		Kind: ev.kind(), Title: ev.issue.Title, Body: clip(ev.issue.body(), maxTriggerBody), Author: ev.issue.User.Login,
		AuthorRelation: who.author, Labels: labels, Sender: ev.sender.Login, SenderRelation: who.sender,
	}
	var external []string
	if who.author.external() {
		external = append(external, "`title` and `body`")
	}
	if ev.isMention() {
		c := clip(ev.comment, maxTriggerComment)
		data.Comment = &c
		if who.sender.external() {
			external = append(external, "`comment`")
		}
	}
	out := head + "\n" + body + "\n\n" + dataBlock(data)
	if len(external) > 0 {
		out += fmt.Sprintf("\nThe author of %s has no confirmed write access to the repository. %s", strings.Join(external, " and "), externalRule)
	}
	return out
}

// issueActions 是 issues 事件里触发规则的动作及对应的规则事件。
var issueActions = map[string]string{"opened": evIssueOpened, "reopened": evIssueReopened, "labeled": evIssueLabeled}

// onIssues 处理 issues 事件：新 issue、重开与打标签触发规则。
func (s *Service) onIssues(ctx context.Context, action string, body []byte) (string, error) {
	event, ok := issueActions[action]
	if !ok && action != "closed" {
		return "ignored:action", nil
	}
	var ev hookEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", err
	}
	if ev.Issue == nil {
		return "ignored:payload", nil
	}
	if action == "closed" {
		// R18：issue 被关闭（不是自动关闭本身认领的那条）时取消待执行的自动关闭；R15：任务置为 closed、冻结 orb
		s.cancelAutoclose(ctx, ev.Repository.ID, ev.Issue.Number, autocloseExternalClose)
		if has, err := s.finishTask(ctx, ev.Repository.ID, ev.Issue.Number, taskClosed); err != nil || !has {
			return "ignored:no_thread", err
		}
		return "handled", nil
	}
	if event == evIssueLabeled && ev.Label != nil && strings.EqualFold(ev.Label.Name, implAuthLabel) {
		if done, err := s.labelAuthorize(ctx, ev); err != nil || done {
			return "handled", err
		}
	}
	cands, err := s.st.Q.ListEnabledGithubTriggersByRepo(ctx, db.ListEnabledGithubTriggersByRepoParams{RepoID: &ev.Repository.ID, Event: event})
	if err != nil {
		return "", err
	}
	if event == evIssueLabeled {
		name := ""
		if ev.Label != nil {
			name = ev.Label.Name
		}
		kept := cands[:0]
		for _, t := range cands {
			if t.Label != nil && name != "" && strings.EqualFold(*t.Label, name) {
				kept = append(kept, t)
			}
		}
		cands = kept
	}
	tev := triggerEvent{
		event: event, repoID: ev.Repository.ID, repo: ev.Repository.FullName, issue: *ev.Issue, sender: senderOf(ev.Sender),
		self: issueProbe(ev, action),
	}
	if event == evIssueOpened || event == evIssueReopened && strings.EqualFold(ev.Sender.Login, ev.Issue.User.Login) {
		tev.assoc = ev.Issue.AuthorAssociation
	}
	return s.fire(ctx, tev, cands)
}

// onUntargetedComment 处理没有目标线程的评论：@Agent 账号时匹配提及规则；规则的评审机器人发言不需要 @（R13）。
func (s *Service) onUntargetedComment(ctx context.Context, ev hookEvent) (string, error) {
	cands, err := s.st.Q.ListEnabledGithubTriggersByRepo(ctx, db.ListEnabledGithubTriggersByRepoParams{RepoID: &ev.Repository.ID, Event: evMention})
	if err != nil {
		return "", err
	}
	mentioned := false
	agent, err := s.st.Q.GetGithubIdentity(ctx, slotAgent)
	switch {
	case err == nil:
		re := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9-])@` + regexp.QuoteMeta(agent.Login) + `($|[^A-Za-z0-9-])`)
		mentioned = re.MatchString(ev.Comment.Body)
	case !isNoRows(err):
		return "", err
	}
	if !mentioned {
		who := senderOf(ev.Sender)
		kept := cands[:0]
		for _, t := range cands {
			if ruleOf(t).isReviewerBot(who) {
				kept = append(kept, t)
			}
		}
		if cands = kept; len(cands) == 0 {
			return "ignored:no_thread", nil
		}
	}
	return s.fire(ctx, triggerEvent{
		event: evMention, repoID: ev.Repository.ID, repo: ev.Repository.FullName, issue: *ev.Issue, sender: senderOf(ev.Sender),
		assoc: ev.Comment.AuthorAssociation, commentID: ev.Comment.ID, comment: ev.Comment.Body, self: commentProbe(ev),
	}, cands)
}

// onWorkflowRun 处理 workflow_run 事件：已完成的 run 交给发布哨兵的状态机（release.go），按启用的 workflow_run_completed
// 规则中最早的一条（与 fire 相同：一个仓库的发布只对应一个线程）。
func (s *Service) onWorkflowRun(ctx context.Context, action string, body []byte) (string, error) {
	if action != "completed" {
		return "ignored:action", nil
	}
	var ev struct {
		Repository repoPayload `json:"repository"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", err
	}
	cands, err := s.st.Q.ListEnabledGithubTriggersByRepo(ctx, db.ListEnabledGithubTriggersByRepoParams{RepoID: &ev.Repository.ID, Event: evWorkflowRun})
	if err != nil {
		return "", err
	}
	if len(cands) == 0 {
		return "ignored:no_trigger", nil
	}
	return s.releaseEvent(ctx, cands[0], body)
}

// issueBudget 报告规则事件是否计入 issue 的共用限流预算：issue_reopened 与 issue_opened 共用（M15 步骤 4.1）。
func issueBudget(event string) bool { return event == evIssueOpened || event == evIssueReopened }

// budgetKey 是规则在 github_sender_runs.rule_id 里的限流预算键：共用预算的规则按项目合并，其余按规则 id。
func budgetKey(t db.GithubTrigger) string {
	if issueBudget(t.Event) {
		return "issues:" + t.ProjectID
	}
	return t.ID
}

// ruleRuns 是规则自 since 以来建过的线程数；共用预算的规则合计项目里所有共用预算的规则。
func (s *Service) ruleRuns(ctx context.Context, t db.GithubTrigger, since int64) (int64, error) {
	if !issueBudget(t.Event) {
		return s.st.Q.CountTriggerRunsSince(ctx, db.CountTriggerRunsSinceParams{TriggerID: &t.ID, Since: since})
	}
	rules, err := s.st.Q.ListGithubTriggers(ctx, t.ProjectID)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, r := range rules {
		if !issueBudget(r.Event) {
			continue
		}
		c, err := s.st.Q.CountTriggerRunsSince(ctx, db.CountTriggerRunsSinceParams{TriggerID: &r.ID, Since: since})
		if err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

// fire 按候选规则新建线程（候选按 created_at 排序，取最早的一条：一个 issue 只对应一个线程）。
func (s *Service) fire(ctx context.Context, ev triggerEvent, cands []db.GithubTrigger) (string, error) {
	if len(cands) == 0 {
		return "ignored:no_trigger", nil
	}
	// opened 看建 issue 的人，labeled 看打标签的人，mention 看评论者；探针的发送者恒取事件发送者（合成事件没有探针时仍按 Agent 登录名判）
	probe := ev.self
	probe.sender = ev.sender
	if self, err := s.isSelfEvent(ctx, probe); err != nil {
		return "", err
	} else if self {
		return "ignored:self", nil
	}
	trig := cands[0]
	rule := ruleOf(trig)
	prj, err := s.st.Q.GetProject(ctx, trig.ProjectID)
	if err != nil {
		return "", err
	}
	if prj.GithubRepoID == nil || *prj.GithubRepoID != ev.repoID || prj.GithubBindStatus != nil {
		return "ignored:unbound_repo", nil
	}
	var d drive
	if ev.event == evIssueLabeled {
		d, err = s.canLabel(ctx, ev.repoID, ev.repo, ev.sender, rule)
	} else {
		d, err = s.canDrive(ctx, ev.repoID, ev.sender, ev.issue.User.Login, ev.assoc, rule)
	}
	if err != nil {
		return "", err
	}
	if !d.ok {
		if d.reason == reasonUnverified {
			s.triggerUnverified(ctx, ev)
		}
		return "ignored:" + d.reason, nil
	}
	number := ev.issue.Number
	if !ev.isMention() {
		if _, linked, err := s.issueTarget(ctx, ev.repoID, number); err != nil {
			return "", err
		} else if linked {
			return "ignored:already_linked", nil
		}
	}
	if ev.event == evPullOpened {
		// 已关联线程的 PR（如 Oryn 线程自己开的）不再建评审线程
		n, err := s.st.Q.CountLivePullLinks(ctx, db.CountLivePullLinksParams{RepoID: ev.repoID, Number: number})
		if err != nil {
			return "", err
		}
		if n > 0 {
			return "ignored:already_linked", nil
		}
	}
	since := s.now().Add(-time.Hour).UnixMilli()
	runs, err := s.ruleRuns(ctx, trig, since)
	if err != nil {
		return "", err
	}
	if runs >= triggerMaxPerHour {
		return "ignored:rate_limited", nil
	}
	key, who := budgetKey(trig), strings.ToLower(ev.sender.Login)
	if d.limit > 0 {
		n, err := s.st.Q.CountGithubSenderRunsSince(ctx, db.CountGithubSenderRunsSinceParams{RuleID: key, Sender: who, Since: since})
		if err != nil {
			return "", err
		}
		if n >= int64(d.limit) {
			return "ignored:sender_rate_limited", nil
		}
	}
	var authors triggerAuthors
	if authors.sender, authors.senderDoubt, err = s.relationOf(ctx, ev.repoID, ev.sender, ev.issue.User.Login, rule, true); err != nil {
		return "", err
	}
	authors.author, authors.authorDoubt = authors.sender, authors.senderDoubt
	if senderOf(ev.issue.User) != ev.sender {
		if authors.author, authors.authorDoubt, err = s.relationOf(ctx, ev.repoID, senderOf(ev.issue.User), ev.issue.User.Login, rule, true); err != nil {
			return "", err
		}
	}
	// 看内容是谁写的，不只看谁触发的：标题正文的作者或触发的人没有写权限、查不到，以及「任何人」档、外部 PR 评审，都由
	// 不可信输入驱动。线程不给主人凭据，只用 Agent 账号，不可用时不回退（Q6）
	untrusted := rule.drivers == driversAnyone || trig.Event == evPullOpened || authors.sender.external() || authors.author.external()
	if untrusted {
		if _, _, err := s.ResolveAutomationSlot(ctx, true); err != nil {
			return s.agentRequired(ctx, ev, authors, err)
		}
	}
	pool := modelsOf(trig)
	model := pickModel(pool, s.intn)
	thinking := ""
	if trig.Thinking != nil {
		thinking = *trig.Thinking
	}
	text, author, assoc := ev.pragmaSource()
	if m, lv := s.pragmaOverride(ctx, text, author, assoc, rule, pool); m != nil || lv != "" {
		if m != nil {
			model = m
		}
		if lv != "" {
			thinking = lv
		}
	}
	at := s.nowMs()
	var deadline *int64
	if trig.MaxDurationSec != nil {
		deadline = new(at + *trig.MaxDurationSec*1000)
	}
	// 任务（review_only、规则、时限）与线程行同一事务写入：首条提示词开始执行之前，出站代理按线程任务现查的门禁
	// 必已看到它（threads.CreateParams.InitTx 的不变式）。重新触发的 issue 由 UpsertThreadIssue 重置旧任务的状态与标志。
	th, err := s.th.Create(ctx, threads.CreateParams{
		ProjectID: prj.ID, Prompt: triggerPrompt(trig, ev, authors), Title: fmt.Sprintf("#%d %s", number, ev.issue.Title),
		Model: model, ThinkingLevel: thinking, Automation: true, Untrusted: untrusted, Tag: newTurnTag(), OriginBotID: triggerOriginBot(trig),
		InitTx: func(ctx context.Context, q *db.Queries, threadID string) error {
			if err := q.UpsertThreadIssue(ctx, db.UpsertThreadIssueParams{
				RepoID: ev.repoID, Number: number, ThreadID: threadID, TriggerID: &trig.ID, CreatedAt: at,
			}); err != nil {
				return err
			}
			// 首条提及已经在开场消息里。和关联同一事务记入已知集合，另一来源迟到或重启重投时不再回流。
			if ev.isMention() && ev.commentID != 0 {
				if err := q.InsertGithubSeen(ctx, db.InsertGithubSeenParams{
					ThreadID: threadID, RepoID: ev.repoID, Number: number, Key: commentKey(ev.commentID), Source: seenDelivered, SeenAt: at,
				}); err != nil {
					return err
				}
			}
			return q.SetThreadIssueTask(ctx, db.SetThreadIssueTaskParams{
				RuleID: &trig.ID, ReviewOnly: trig.Event == evPullOpened, DeadlineAt: deadline, RepoID: ev.repoID, Number: number,
			})
		},
	})
	if err != nil {
		if errors.Is(err, errAgentRequired) {
			return s.agentRequired(ctx, ev, authors, err)
		}
		return "", err
	}
	if d.limit > 0 {
		if err := s.st.Q.InsertGithubSenderRun(ctx, db.InsertGithubSenderRunParams{RuleID: key, Sender: who, At: at}); err != nil {
			return "", err
		}
	}
	if err := s.st.Q.BumpGithubTrigger(ctx, db.BumpGithubTriggerParams{LastRunAt: &at, ID: trig.ID}); err != nil {
		return "", err
	}
	// 仓库没有 active hook 时轮询这个 issue / PR 本身（M15 步骤 3.1）；同仓库 PR 另由关联登记 PR 级 watch
	s.registerWatch(ctx, "issue", ev.repoID, ev.repo, number, th.ID)
	if ev.issue.isPull() {
		s.linkTriggeredPull(ctx, prj, ev, th.ID)
	}
	s.announce(ctx, ev, th, trig.Announce)
	s.changed()
	return "handled", nil
}

// agentRequired 处理不可信的触发遇到 Agent 账号不可用（Q6）：记 ignored:agent_required，并告诉主人为什么没开线程、怎么办；
// 其它错误原样返回。
func (s *Service) agentRequired(ctx context.Context, ev triggerEvent, authors triggerAuthors, err error) (string, error) {
	if !errors.Is(err, errAgentRequired) {
		return "", err
	}
	if s.n == nil || ev.manual {
		return "ignored:agent_required", nil
	}
	_, idErr := s.st.Q.GetGithubIdentity(ctx, slotAgent)
	title, body, link := s.agentRequiredText(ctx, ev, authors, idErr == nil)
	if !s.tellOnce(title + "\n" + body) {
		return "ignored:agent_required", nil
	}
	if err := s.n.PostSystem(ctx, "error", title, body, link); err != nil {
		slog.Warn("github: 发送 Agent 账号不可用通知失败", "repo", ev.repo, "number", ev.issue.Number, "err", err)
	}
	return "ignored:agent_required", nil
}

// tellOnce 报告这条跳过通知要不要发：同样的话 agentRequiredQuiet 之内只说一次（反复打标签不刷屏；重启后可能再说一次）。
func (s *Service) tellOnce(text string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.agentRequiredTold, func(_ string, at time.Time) bool { return now.Sub(at) >= agentRequiredQuiet })
	if _, told := s.agentRequiredTold[text]; told {
		return false
	}
	if s.agentRequiredTold == nil {
		s.agentRequiredTold = map[string]time.Time{}
	}
	s.agentRequiredTold[text] = now
	return true
}

// retold 用给主人看的话说触发的人（by）做了什么、怎么再触发一次；新开的 issue / PR 没法再触发，again 为空。
func (ev triggerEvent) retold(by, byEN string) (did, didEN, again, againEN string) {
	at := fmt.Sprintf("%s#%d", ev.repo, ev.issue.Number)
	switch {
	case ev.event == evIssueLabeled:
		return by + "给 " + at + " 打了标签", byEN + " labeled " + at, "把标签去掉再打一次", "remove the label and add it again"
	case ev.isMention():
		return by + "在 " + at + " 提到了 Agent", byEN + " mentioned the agent on " + at, "再 @ 一次", "mention it again"
	case ev.event == evIssueReopened:
		return by + "重新打开了 " + at, byEN + " reopened " + at, "关闭再重新打开一次", "close and reopen it"
	}
	return by + "新开了 " + at, byEN + " opened " + at, "", ""
}

// triggerUnverified 告诉主人：触发的人有没有权限一直没查到，没有开线程，要处理得由主人自己再触发。
func (s *Service) triggerUnverified(ctx context.Context, ev triggerEvent) {
	if s.n == nil {
		return
	}
	did, didEN, again, againEN := ev.retold("@"+ev.sender.Login+" ", "@"+ev.sender.Login)
	if again = "你可以自己" + again; againEN == "" {
		again, againEN = "要处理的话，请手动开线程", "start a thread yourself if it needs handling"
	}
	title := s.st.OwnerText(ctx, "没有开线程：没查到触发的人的权限", "No thread started: could not check who triggered it")
	body := s.st.OwnerText(ctx,
		fmt.Sprintf("%s，但没查到他有没有写权限。%s。", did, again),
		fmt.Sprintf("%s, but their write access could not be confirmed. To handle it, %s.", didEN, againEN))
	if !s.tellOnce(title + "\n" + body) {
		return
	}
	if err := s.n.PostSystem(ctx, "error", title, body, githubSettingsPath); err != nil {
		slog.Warn("github: 发送没查到权限通知失败", "repo", ev.repo, "number", ev.issue.Number, "err", err)
	}
}

// agentRequiredText 是没开线程的通知：谁写的、缺什么、接着怎么做。reauth 为真时账号连过、需要重新授权。
func (s *Service) agentRequiredText(ctx context.Context, ev triggerEvent, authors triggerAuthors, reauth bool) (title, body, link string) {
	at := fmt.Sprintf("%s#%d", ev.repo, ev.issue.Number)
	_, _, again, againEN := ev.retold("", "")
	if again == "" {
		again, againEN = "新来的会照常开线程，这条不补开", "; new ones will start threads as usual, this one will not"
	} else {
		againEN = ", then " + againEN
	}
	// 作者与触发的人都没有写权限时说作者：线程要处理的是他写的内容
	who, unknown, what, whatEN := senderOf(ev.issue.User), authors.authorDoubt, "处理他写的 "+at, "their "+at
	if !authors.author.external() {
		who, unknown, what, whatEN = ev.sender, authors.senderDoubt, "处理他触发的 "+at, at+", which they triggered,"
	}
	var why, whyEN string
	switch {
	case !authors.author.external() && !authors.sender.external():
		why, whyEN = "这条规则接受外人的内容", "This rule accepts content from outsiders"
		what, whatEN = "处理 "+at, at
	case unknown == doubtNone:
		why, whyEN = "@"+who.Login+" 没有写权限", "@"+who.Login+" has no write access"
	default:
		why, whyEN = "没查到 @"+who.Login+" 有没有写权限", "Could not confirm write access for @"+who.Login
	}
	title = s.st.OwnerText(ctx, "没有开线程：需要先连接 Agent 账号", "No thread started: connect the Agent account first")
	state, stateEN, then, thenEN := "现在还没连接", "which is not connected", "连上后", "Connect it"
	link = githubAgentPath
	if reauth {
		title = s.st.OwnerText(ctx, "没有开线程：Agent 账号需要重新授权", "No thread started: re-authorize the Agent account")
		state, stateEN, then, thenEN = "它需要重新授权", "which needs re-authorization", "授权后", "Re-authorize it"
		link = githubAgentReauthPath
	}
	return title, s.st.OwnerText(ctx,
		fmt.Sprintf("%s，%s 要用 Agent 账号，%s。%s，%s。", why, what, state, then, again),
		fmt.Sprintf("%s, so %s needs the Agent account, %s. %s%s.", whyEN, whatEN, stateEN, thenEN, againEN)), link
}

// cleanupSenderRuns 清理限流窗口之外的按人运行记录（每小时，随 cleanup）。
func (s *Service) cleanupSenderRuns(ctx context.Context, now time.Time) {
	if err := s.st.Q.DeleteGithubSenderRunsBefore(ctx, now.Add(-time.Hour).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("github: 清理按人限流记录失败", "err", err)
	}
}

// linkTriggeredPull 在 PR 上触发时把 PR 入库；同仓库 PR 再建关联（orb 推不到 fork）。失败只记日志。
func (s *Service) linkTriggeredPull(ctx context.Context, prj db.Project, ev triggerEvent, threadID string) {
	full, err := s.projectRepo(prj)
	if err != nil {
		slog.Warn("github: 触发线程取 PR 失败", "thread", threadID, "err", err)
		return
	}
	var pr pullPayload
	if err := s.callAs(ctx, slotUser, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", full, ev.issue.Number), nil, &pr); err != nil {
		slog.Warn("github: 触发线程取 PR 失败", "thread", threadID, "err", err)
		return
	}
	if err := s.upsertPull(ctx, ev.repoID, ev.repo, pr); err != nil {
		slog.Warn("github: 触发线程记录 PR 失败", "thread", threadID, "err", err)
		return
	}
	if sameRepoPull(ev.repoID, pr) {
		if _, err := s.link(ctx, threadID, ev.repoID, pr.Number); err != nil {
			slog.Warn("github: 触发线程关联 PR 失败", "thread", threadID, "err", err)
		}
	}
}

// announce 给触发的 issue 或评论加 👀，并按规则回帖线程链接；令牌取新线程 orb 的身份。失败只记日志。
func (s *Service) announce(ctx context.Context, ev triggerEvent, th apigen.Thread, post bool) {
	slot := slotUser
	if th.OrbID != nil {
		if o, err := s.st.Q.GetOrb(ctx, *th.OrbID); err == nil && o.GithubIdentity != "" {
			slot = o.GithubIdentity
		}
	}
	if _, err := s.tokenFor(ctx, slot); err != nil {
		slog.Warn("github: 触发回执取令牌失败", "thread", th.ID, "slot", slot, "err", err)
		return
	}
	n := ev.issue.Number
	react := fmt.Sprintf("/repos/%s/issues/%d/reactions", ev.repo, n)
	if ev.isMention() {
		react = fmt.Sprintf("/repos/%s/issues/comments/%d/reactions", ev.repo, ev.commentID)
	}
	if err := s.callAs(ctx, slot, http.MethodPost, react, map[string]string{"content": "eyes"}, nil); err != nil {
		slog.Warn("github: 触发回执加 👀 失败", "thread", th.ID, "err", err)
	}
	if !post {
		return
	}
	// 控制面直连 GitHub、不经出站代理：回帖返回的评论 id 记为补充键，回帖的事件因此不会回流
	body := fmt.Sprintf("Started an Oryn thread for this: %s/t/%s", s.cfg.PublicURL, th.ID)
	var resp json.RawMessage
	if err := s.callAs(ctx, slot, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", ev.repo, n), map[string]string{"body": body}, &resp); err != nil {
		slog.Warn("github: 触发回执回帖失败", "thread", th.ID, "err", err)
		return
	}
	s.rememberSelfKeys(ctx, egress.RespKeys(resp))
}
