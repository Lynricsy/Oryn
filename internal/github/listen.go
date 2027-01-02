package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func init() {
	on("pull_request_review", (*Service).onReview)
	on("pull_request_review_comment", (*Service).onReviewComment)
	on("issue_comment", (*Service).onIssueComment)
}

// hookIssue 是事件载荷里的 issue 或 pull_request（本包用到的字段）。
type hookIssue struct {
	Number  int64         `json:"number"`
	NodeID  string        `json:"node_id"`
	Title   string        `json:"title"`
	Body    *string       `json:"body"`
	HTMLURL string        `json:"html_url"`
	User    senderPayload `json:"user"`
	// AuthorAssociation 是作者与仓库的关系（OWNER / MEMBER / COLLABORATOR / CONTRIBUTOR / NONE …）。
	AuthorAssociation string `json:"author_association"`
	Labels            []struct {
		Name string `json:"name"`
	} `json:"labels"`
	// PullRequest 只在 issue 视图出现：非空表示这个 issue 是 PR。
	PullRequest json.RawMessage `json:"pull_request"`
}

func (i *hookIssue) isPull() bool {
	return len(i.PullRequest) > 0 && string(i.PullRequest) != "null"
}

func (i *hookIssue) body() string {
	if i.Body == nil {
		return ""
	}
	return *i.Body
}

// hookEvent 是评审、评论与 issue 事件载荷里本包用到的字段。
type hookEvent struct {
	Repository  repoPayload   `json:"repository"`
	Sender      senderPayload `json:"sender"`
	PullRequest *hookIssue    `json:"pull_request"`
	Issue       *hookIssue    `json:"issue"`
	Review      struct {
		ID                int64   `json:"id"`
		NodeID            string  `json:"node_id"`
		Body              *string `json:"body"`
		State             string  `json:"state"`
		AuthorAssociation string  `json:"author_association"`
	} `json:"review"`
	Comment struct {
		ID                int64  `json:"id"`
		NodeID            string `json:"node_id"`
		Body              string `json:"body"`
		Path              string `json:"path"`
		Line              *int   `json:"line"`
		OriginalLine      *int   `json:"original_line"`
		AuthorAssociation string `json:"author_association"`
		// InReplyTo / ReviewID 只在行内评审评论出现（防回流用）。
		InReplyTo int64 `json:"in_reply_to_id"`
		ReviewID  int64 `json:"pull_request_review_id"`
	} `json:"comment"`
	Label *struct {
		Name string `json:"name"`
	} `json:"label"`
}

// listenTarget 是一条回流的目标线程。
type listenTarget struct {
	threadID  string
	pull      bool // 来自 thread_pulls（否则来自 thread_issues）
	listening bool
}

// pullTarget 取 PR 关联的目标线程；没有返回 ok = false。
func (s *Service) pullTarget(ctx context.Context, repoID, number int64) (listenTarget, bool, error) {
	row, err := s.st.Q.PullTargetThread(ctx, db.PullTargetThreadParams{RepoID: repoID, Number: number})
	if err != nil {
		if isNoRows(err) {
			return listenTarget{}, false, nil
		}
		return listenTarget{}, false, err
	}
	return listenTarget{threadID: row.ThreadID, pull: true, listening: row.Listening}, true, nil
}

// issueTarget 取触发规则建立的 issue 关联线程；线程已归档视为没有。
func (s *Service) issueTarget(ctx context.Context, repoID, number int64) (listenTarget, bool, error) {
	row, err := s.st.Q.GetThreadIssue(ctx, db.GetThreadIssueParams{RepoID: repoID, Number: number})
	if err != nil {
		if isNoRows(err) {
			return listenTarget{}, false, nil
		}
		return listenTarget{}, false, err
	}
	if row.ArchivedAt != nil {
		return listenTarget{}, false, nil
	}
	return listenTarget{threadID: row.ThreadID, listening: true}, true, nil
}

// decodeEvent 解析载荷并做公共前置：准入见 admitted（编号取载荷里的 PR 或 issue）。
func (s *Service) decodeEvent(ctx context.Context, body []byte) (hookEvent, string, error) {
	var ev hookEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, "", err
	}
	var number int64
	switch {
	case ev.PullRequest != nil:
		number = ev.PullRequest.Number
	case ev.Issue != nil:
		number = ev.Issue.Number
	}
	ok, err := s.admitted(ctx, ev.Repository.ID, number)
	if err != nil {
		return ev, "", err
	}
	if !ok {
		return ev, "ignored:unbound_repo", nil
	}
	return ev, "", nil
}

// admitted 是事件的准入条件（M15 步骤 3.1）：仓库已绑定（有未归档项目），或 (repoID, number) 有未取消、线程未归档的
// PR 关联或 issue 关联（如向上游开的 PR、无项目线程的 PR）。
func (s *Service) admitted(ctx context.Context, repoID, number int64) (bool, error) {
	prjs, err := s.st.Q.ListProjectsByGithubRepo(ctx, &repoID)
	if err != nil || len(prjs) > 0 {
		return err == nil, err
	}
	if number == 0 {
		return false, nil
	}
	n, err := s.st.Q.CountLivePullLinks(ctx, db.CountLivePullLinksParams{RepoID: repoID, Number: number})
	if err != nil || n > 0 {
		return err == nil, err
	}
	_, ok, err := s.issueTarget(ctx, repoID, number)
	return ok, err
}

func (s *Service) onReview(ctx context.Context, action string, body []byte) (string, error) {
	if action != "submitted" {
		return "ignored:action", nil
	}
	ev, skip, err := s.decodeEvent(ctx, body)
	if err != nil || skip != "" {
		return skip, err
	}
	if ev.PullRequest == nil {
		return "ignored:payload", nil
	}
	text := ""
	if ev.Review.Body != nil {
		text = *ev.Review.Body
	}
	state := strings.ToLower(ev.Review.State)
	if text == "" && state == "commented" {
		return "ignored:empty", nil // 行内评论各自有事件
	}
	tgt, ok, err := s.pullTarget(ctx, ev.Repository.ID, ev.PullRequest.Number)
	if err != nil || !ok {
		return "ignored:no_thread", err
	}
	return s.listen(ctx, ev, tgt, "review", ev.PullRequest, true, outboxItem{State: state, Body: text})
}

func (s *Service) onReviewComment(ctx context.Context, action string, body []byte) (string, error) {
	if action != "created" {
		return "ignored:action", nil
	}
	ev, skip, err := s.decodeEvent(ctx, body)
	if err != nil || skip != "" {
		return skip, err
	}
	if ev.PullRequest == nil {
		return "ignored:payload", nil
	}
	tgt, ok, err := s.pullTarget(ctx, ev.Repository.ID, ev.PullRequest.Number)
	if err != nil || !ok {
		return "ignored:no_thread", err
	}
	line := ev.Comment.Line
	if line == nil {
		line = ev.Comment.OriginalLine
	}
	it := outboxItem{Path: ev.Comment.Path, Body: ev.Comment.Body}
	if line != nil {
		it.Line = *line
	}
	return s.listen(ctx, ev, tgt, "review_comment", ev.PullRequest, true, it)
}

func (s *Service) onIssueComment(ctx context.Context, action string, body []byte) (string, error) {
	if action != "created" {
		return "ignored:action", nil
	}
	ev, skip, err := s.decodeEvent(ctx, body)
	if err != nil || skip != "" {
		return skip, err
	}
	if ev.Issue == nil {
		return "ignored:payload", nil
	}
	repoID, number := ev.Repository.ID, ev.Issue.Number
	var tgt listenTarget
	ok := false
	if ev.Issue.isPull() {
		if tgt, ok, err = s.pullTarget(ctx, repoID, number); err != nil {
			return "", err
		}
	}
	if !ok {
		// issue，或 PR 没有关联（如触发规则在 fork PR 上建的线程）：看 issue 关联
		if tgt, ok, err = s.issueTarget(ctx, repoID, number); err != nil {
			return "", err
		}
	}
	if !ok {
		return s.onUntargetedComment(ctx, ev)
	}
	return s.listen(ctx, ev, tgt, "comment", ev.Issue, ev.Issue.isPull(), outboxItem{Body: ev.Comment.Body})
}

func commentKey(id int64) string { return fmt.Sprintf("comment:%d", id) }

// listen 对一条评审 / 评论做准入，通过后写进回流队列。subject 是载荷里的 PR 或 issue。
func (s *Service) listen(ctx context.Context, ev hookEvent, tgt listenTarget, kind string, subject *hookIssue, isPull bool, it outboxItem) (string, error) {
	th, err := s.st.Q.GetThread(ctx, tgt.threadID)
	if err != nil {
		if isNoRows(err) {
			return "ignored:no_thread", nil
		}
		return "", err
	}
	// 项目取目标线程自己的项目：多个项目绑同一仓库时开关不能取错；无项目线程（M15 步骤 3.1）的开关都取默认开启
	listenComments, listenReviews := true, true
	if th.ProjectID != nil {
		prj, err := s.st.Q.GetProject(ctx, *th.ProjectID)
		if err != nil {
			if isNoRows(err) {
				return "ignored:no_thread", nil
			}
			return "", err
		}
		listenComments, listenReviews = prj.GithubListenComments, prj.GithubListenReviews
	}
	// webhook 与 REST 轮询的 guid 不同。用 GitHub 的对象编号认同一条，重启后也能识别已入队或已投递的副本。
	id := ev.Comment.ID
	if kind == "review" {
		id = ev.Review.ID
	}
	var outboxID string
	replayID, replay := ctx.Value(replayKey{}).(string)
	if id != 0 || replay {
		outboxID = fmt.Sprintf("gho_%d_%s_%d", ev.Repository.ID, kind, id)
		// 自动投递也要认出首次成功来自手动重放的对象。手动重放只和同一次请求去重，仍过下面全部准入检查。
		copies := outboxID + "_replay_*"
		if replay {
			outboxID += "_" + replayID
			copies = ""
		}
		if exists, err := s.st.Q.GithubOutboxExists(ctx, db.GithubOutboxExistsParams{ID: outboxID, Copies: copies}); err != nil || exists {
			return "ignored:duplicate", err
		}
		if !replay && kind == "comment" {
			known, err := s.st.Q.ListGithubSeenKeys(ctx, db.ListGithubSeenKeysParams{
				ThreadID: tgt.threadID, RepoID: ev.Repository.ID, Number: subject.Number, Keys: []string{commentKey(id)},
			})
			if err != nil || len(known) != 0 {
				return "ignored:duplicate", err
			}
		}
	} else {
		outboxID = ids.New("gho")
	}
	who := senderOf(ev.Sender)
	if self, err := s.isSelfEvent(ctx, listenProbe(ev, kind)); err != nil {
		return "", err
	} else if self {
		return "ignored:self", nil
	}
	if kind == "comment" {
		// R18：期间有任何人（不是 agent 自己）发新评论，待执行的自动关闭同步取消
		s.cancelAutoclose(ctx, ev.Repository.ID, subject.Number, autocloseCommented)
	}
	// 评审取 review 的 author_association，评论取 comment 的
	assoc := ev.Comment.AuthorAssociation
	if kind == "review" {
		assoc = ev.Review.AuthorAssociation
	}
	// 驱动判定按线程来源规则的档位（R13）；没有来源规则的线程只认写权限者
	rule, pool := defaultDriveRule, []apigen.ModelRef(nil)
	trig, ruled, err := s.threadRule(ctx, tgt.threadID)
	if err != nil {
		return "", err
	}
	if ruled {
		rule, pool = ruleOf(trig), modelsOf(trig)
	}
	it.Actor, it.ActorType, it.Opener = who.Login, who.Type, subject.User.Login
	d, err := s.canDrive(ctx, ev.Repository.ID, who, subject.User.Login, assoc, rule)
	if err != nil {
		return "", err
	}
	if !d.ok {
		if d.reason == reasonUnverified {
			s.withheld(ctx, tgt.threadID, ev.Repository.ID, ev.Repository.FullName, subject.Number, []heldItem{{it, d.doubt}})
		}
		return "ignored:" + d.reason, nil
	}
	var why doubt
	if it.Relation, why, err = s.relationOf(ctx, ev.Repository.ID, who, subject.User.Login, rule, false); err != nil { // 投递前还会现查
		return "", err
	}
	if it.Relation.external() {
		it.Doubt = &why
	}
	// issue 任务：评论授权实现（R16）；终态任务只接受维护者 @Agent 的重开指令，其余评论回一条固定回帖（R15）
	if out, err := s.taskComment(ctx, ev, tgt.threadID, kind, subject.Number, it.Body, assoc, rule); err != nil || out != "" {
		return out, err
	}
	listen := listenComments
	if kind == "review" || kind == "review_comment" {
		listen = listenReviews
	}
	if !listen || tgt.pull && !tgt.listening {
		return "ignored:muted", nil
	}
	if no, err := s.barred(ctx, th, ev.Repository.ID, it.Relation, rule, ruled); err != nil {
		return "", err
	} else if no {
		s.withheld(ctx, tgt.threadID, ev.Repository.ID, ev.Repository.FullName, subject.Number, []heldItem{{it, why}})
		return "ignored:trusted_thread", nil
	}
	repoID, number := ev.Repository.ID, subject.Number
	now := s.now()
	n, err := s.st.Q.CountGithubOutboxSince(ctx, db.CountGithubOutboxSinceParams{
		ThreadID: tgt.threadID, RepoID: repoID, Number: number, Since: now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		return "", err
	}
	if n >= maxPerLinkPerHour {
		if tgt.pull {
			s.pauseLink(ctx, tgt.threadID, ev.Repository.FullName, repoID, number)
		}
		return "ignored:rate_limited", nil
	}
	text := it.Body
	it.Body = clip(it.Body, maxItemBody)
	raw, err := json.Marshal(it)
	if err != nil {
		return "", err
	}
	if err := s.st.Q.InsertGithubOutbox(ctx, db.InsertGithubOutboxParams{
		ID: outboxID, ThreadID: tgt.threadID, RepoID: repoID, Number: number, IsPull: isPull,
		Title: subject.Title, Url: subject.HTMLURL, Kind: kind, Item: string(raw),
		CreatedAt: now.UnixMilli(), DeliverAfter: now.Add(s.cfg.Debounce).UnixMilli(),
	}); err != nil {
		return "", err
	}
	delete(s.intakeTold, tgt.threadID)
	s.retryRejected(func(k outboxKey) bool { return k == outboxKey{tgt.threadID, repoID, number} })
	s.applyPragmas(ctx, tgt.threadID, text, ev.Sender.Login, assoc, rule, pool)
	return "handled", nil
}

// threadRule 取线程的来源规则：线程最近一条 issue 任务的 rule_id（缺省取 trigger_id）。没有任务或规则已删除时 ok 为假。
func (s *Service) threadRule(ctx context.Context, threadID string) (db.GithubTrigger, bool, error) {
	ti, err := s.st.Q.GetThreadIssueByThread(ctx, threadID)
	if err != nil {
		if isNoRows(err) {
			return db.GithubTrigger{}, false, nil
		}
		return db.GithubTrigger{}, false, err
	}
	id := ti.RuleID
	if id == nil {
		id = ti.TriggerID
	}
	if id == nil {
		return db.GithubTrigger{}, false, nil
	}
	t, err := s.st.Q.GetGithubTrigger(ctx, *id)
	if err != nil {
		if isNoRows(err) {
			return db.GithubTrigger{}, false, nil
		}
		return db.GithubTrigger{}, false, err
	}
	return t, true, nil
}

// barred 报告作者关系为 rel 的内容是否不能送进线程，入队与投递前各判一次。拦的是能用主人密钥的线程上的外部内容：线程本该算
// 不可信（openedByOutsider），或 issue / PR 的作者开线程时有写权限、后来没了（或一直查不到）。出错时没有结论，调用方重试。
func (s *Service) barred(ctx context.Context, th db.Thread, repoID int64, rel relation, rule driveRule, ruled bool) (bool, error) {
	if th.Untrusted || !rel.external() {
		return false, nil
	}
	if ruled && rel == relAuthor {
		return true, nil
	}
	return s.openedByOutsider(ctx, th, repoID, rule)
}

// turnAhead 报告评论此刻投递是否只会排在 agent 的队列里：自动消息要等这一轮结束才被读到，作者关系却已写进消息。
// 这时留在 outbox，等这一轮结束再现查、再投。读不到线程时也留着；线程没了则照常投，由投递结果丢弃。
func (s *Service) turnAhead(ctx context.Context, threadID string) bool {
	ahead, err := s.th.TurnAhead(ctx, threadID)
	return ahead || err != nil && !errors.Is(err, threads.ErrNotFound)
}

// recheckAuthors 在投递前按现在的规则与权限复核每一条，返回可以送的行（item 里的关系已改写）与不能送的行（按行 id）。
//
// 关系只降不升：入队时是外部的（含没有这项信息的旧行）保持外部，排队期间权限被收回、被移出规则的改成外部。外部的再过一次
// 入队时的闸门（barred）；能用主人密钥的线程另外不收「入队后确认没了权限」的，他现在来说同样进不来。出错时这一批先不投，稍后
// 重试；last 为真表示重试已到上限，仍查不到的作者按外部算（额度用尽的除外：等得到恢复的时刻，不必猜）。
func (s *Service) recheckAuthors(ctx context.Context, threadID string, repoID int64, rows []db.GithubOutbox, last bool) (keep []db.GithubOutbox, held map[string]heldItem, err error) {
	ctx, cancel := context.WithTimeout(ctx, recheckTimeout)
	defer cancel()
	th, err := s.st.Q.GetThread(ctx, threadID)
	if err != nil {
		if isNoRows(err) {
			return rows, nil, nil // 线程没了：由投递结果丢弃
		}
		return nil, nil, err
	}
	trig, ruled, err := s.threadRule(ctx, threadID)
	if err != nil {
		return nil, nil, err
	}
	rule := defaultDriveRule
	if ruled {
		rule = ruleOf(trig)
	}
	// giveUp 报告查不到时不再等、按外部算
	giveUp := func(err error) bool {
		_, limited := s.quotaReset(err)
		return last && errors.Is(err, errUnverified) && !limited
	}
	type verdict struct {
		rel relation
		why doubt
	}
	checked, barred := map[sender]verdict{}, map[relation]bool{}
	held = map[string]heldItem{}
	for _, r := range rows {
		if r.Kind == "ci" {
			keep = append(keep, r)
			continue
		}
		var it outboxItem
		_ = json.Unmarshal([]byte(r.Item), &it) // 读不懂的按没有关系的旧行，即外部
		why, lost := doubtTemporary, false      // 升级前入队的行没有 Doubt：没查过
		if it.Doubt != nil {
			why = *it.Doubt
		}
		if !it.Relation.external() {
			who := sender{Login: it.Actor, Type: it.ActorType}
			v, ok := checked[who]
			if !ok {
				rel, why, err := s.relationOf(ctx, repoID, who, it.Opener, rule, true)
				if err != nil && !giveUp(err) {
					return nil, nil, err
				}
				v = verdict{rel, why}
				checked[who] = v
			}
			it.Relation, why = v.rel, v.why
			lost = v.rel.external() && v.why == doubtNone // 确认没有权限了，不是没查到
			raw, _ := json.Marshal(it)
			r.Item = string(raw)
		}
		no, ok := barred[it.Relation]
		if !ok {
			if no, err = s.barred(ctx, th, repoID, it.Relation, rule, ruled); err != nil {
				if !giveUp(err) {
					return nil, nil, err
				}
				no = true // 一直查不到线程由谁触发：按外人触发算
			}
			barred[it.Relation] = no
		}
		if no || lost && !th.Untrusted {
			held[r.ID] = heldItem{it, why}
			continue
		}
		keep = append(keep, r)
	}
	return keep, held, nil
}

// pauseLink 在 PR 关联超出每小时上限时暂停它，并通知所有者。
func (s *Service) pauseLink(ctx context.Context, threadID, repo string, repoID, number int64) {
	if _, err := s.st.Q.SetThreadPullListening(ctx, db.SetThreadPullListeningParams{
		Listening: false, ThreadID: threadID, RepoID: repoID, Number: number,
	}); err != nil {
		slog.Warn("github: 暂停 PR 关联失败", "thread", threadID, "err", err)
		return
	}
	if s.n != nil {
		body := s.st.OwnerText(ctx,
			fmt.Sprintf("GitHub 事件已暂停：%s#%d 最近一小时的事件太多，这个 PR 的事件先不再送来。可以点 PR 标签恢复。", repo, number),
			fmt.Sprintf("GitHub events paused: Too many events on %s#%d in the last hour; event delivery for this pull request is paused. Resume it from the pull request chip.", repo, number))
		if err := s.n.PostThread(ctx, threadID, "error", body); err != nil {
			slog.Warn("github: 发送暂停通知失败", "thread", threadID, "err", err)
		}
	}
	s.th.Publish(ctx, threadID)
}

type outboxKey struct {
	threadID string
	repoID   int64
	number   int64
}

// flush 投递到期的回流：同一 (线程, 仓库, 编号) 的全部未投递行（含未到期的）合成一条自动消息。
func (s *Service) flush(ctx context.Context) {
	now := s.now()
	due, err := s.st.Q.ListDueGithubOutbox(ctx, now.UnixMilli())
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("github: 读取到期回流失败", "err", err)
		}
		return
	}
	var keys []outboxKey
	for _, r := range due {
		k := outboxKey{r.ThreadID, r.RepoID, r.Number}
		if len(keys) == 0 || keys[len(keys)-1] != k {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		s.flushKey(ctx, k, now)
	}
}

// flushKey 把一个键的未投递回流（跳过已交出、等应答的行）合成一条自动消息投进线程。agent 接受（ack(nil)）后才标为
// 已投递：只排在线程服务内存队列里时控制面重启，这些行仍是待投，重启后重投（可能与已被接受却没等到应答的一次重复，
// 但不丢）。拒收或 agent 退出时留着，下一轮重试；线程没了或超过最长保留时间的丢弃。
// CI 行先经 reconcileCI 对账：过时的直接结清，线程还在回合里时留待回合结束，其余按投递当时现查的失败检查改写。
func (s *Service) flushKey(ctx context.Context, k outboxKey, now time.Time) {
	s.outboxMu.Lock()
	retry := s.outboxRetry[k]
	if now.Before(retry.at) {
		s.outboxMu.Unlock()
		return
	}
	rows, err := s.st.Q.ListPendingGithubOutboxByKey(ctx, db.ListPendingGithubOutboxByKeyParams{
		ThreadID: k.threadID, RepoID: k.repoID, Number: k.number,
	})
	// 定时与回合结束的投递会并发：前一批评论还没结清时后面的不能越过它，整键等下一轮
	if slices.ContainsFunc(rows, func(r db.GithubOutbox) bool { return r.Kind != "ci" && s.outboxSending[r.ID] }) {
		s.outboxMu.Unlock()
		return
	}
	rows = slices.DeleteFunc(rows, func(r db.GithubOutbox) bool { return s.outboxSending[r.ID] })
	rows = rows[:min(len(rows), maxPerLinkPerHour)] // 线程忙时会积压：一条消息不超过一小时的量，其余下一轮
	if err != nil || len(rows) == 0 {
		delete(s.outboxRetry, k)
		s.outboxMu.Unlock()
		if err != nil && ctx.Err() == nil {
			slog.Warn("github: 读取回流行失败", "thread", k.threadID, "err", err)
		}
		return
	}
	if s.outboxSending == nil {
		s.outboxSending = map[string]bool{}
	}
	for _, r := range rows {
		s.outboxSending[r.ID] = true
	}
	s.outboxMu.Unlock()
	var ci []db.GithubOutbox
	rows = slices.DeleteFunc(rows, func(r db.GithubOutbox) bool {
		if r.Kind == "ci" {
			ci = append(ci, r)
			return true
		}
		return false
	})
	if len(rows) > 0 && s.turnAhead(ctx, k.threadID) {
		s.releaseOutbox(rows)
		rows = nil
	}
	// sent 是这次投递结清的原始行；msg 是拼消息用的行（CI 行换成现查结果）；seen 是投递被接受后记入已知集合的检查运行
	sent, msg := rows, slices.Clone(rows)
	var seen ciReconciled
	if len(ci) > 0 {
		switch v := s.reconcileCI(ctx, k, ci, now); v.verdict {
		case ciStale:
			s.settleOutbox(ctx, k.threadID, ci, true)
		case ciHold:
			s.releaseOutbox(ci)
		case ciDeliver:
			sent = append(sent, ci...)
			msg = append(msg, v.row)
			seen = v
		}
	}
	if len(sent) == 0 {
		return
	}
	// 排队期间仓库可能改名或转走：按现在的名字查权限、拼消息，行里的旧地址只作链接。没有项目记着这个仓库时才用旧地址里的名字
	var held map[string]heldItem
	repo, err := s.repoFullName(ctx, k.repoID)
	if repo == "" {
		repo = repoFromURL(msg[len(msg)-1].Url)
	}
	if err == nil {
		msg, held, err = s.recheckAuthors(ctx, k.threadID, k.repoID, msg, retry.unverified >= maxDeliveryAttempts-1)
	}
	if err != nil || ctx.Err() != nil {
		if ctx.Err() == nil {
			slog.Info("github: 没查到评论作者的权限，稍后重试", "thread", k.threadID, "err", err)
			if at, ok := s.quotaReset(err); ok {
				s.waitQuota(k, retry, at)
			} else if len(rows) != 0 && intakeReadFailed(err) {
				// 本地读库失败不消耗 GitHub 权限查询的次数，也不能把整批降为外部。
				retry.readFailures++
				s.retryOutbox(k, retry, retry.readFailures)
				if retry.readFailures >= maxDeliveryAttempts {
					s.tellDelayed(ctx, k, repo, rows)
				}
			} else {
				retry.unverified++
				s.retryOutbox(k, retry, retry.unverified)
			}
		}
		s.releaseOutbox(sent)
		return
	}
	if retry.readFailures != 0 {
		retry.readFailures, retry.readNotified = 0, false
		s.outboxMu.Lock()
		delete(s.outboxRetry, k)
		s.outboxMu.Unlock()
	}
	retry.unverified = 0
	if len(held) > 0 {
		var out, rest []db.GithubOutbox
		var items []heldItem
		for _, r := range sent {
			if h, ok := held[r.ID]; ok {
				out, items = append(out, r), append(items, h)
			} else {
				rest = append(rest, r)
			}
		}
		slog.Info("github: 作者没有写权限或没查到，不送进能用主人密钥的线程", "thread", k.threadID, "repo", repo, "number", k.number, "rows", len(out))
		s.settleOutbox(ctx, k.threadID, out, true)
		s.withheld(ctx, k.threadID, k.repoID, repo, k.number, items)
		if sent = rest; len(sent) == 0 {
			s.outboxMu.Lock()
			delete(s.outboxRetry, k)
			s.outboxMu.Unlock()
			return
		}
	}
	if len(rows) > 0 && s.turnAhead(ctx, k.threadID) { // 现查期间开始了别的回合；评论全被拦、只剩 CI 时也等
		s.releaseOutbox(sent)
		return
	}
	retry.rejected++
	ack := func(err error) {
		// 在线程锁下回调：只做本服务的落库与集合维护，不回调线程服务
		if err == nil {
			s.outboxMu.Lock()
			delete(s.outboxRetry, k)
			s.outboxMu.Unlock()
			s.settleOutbox(context.Background(), k.threadID, sent, true)
			s.markSeen(context.Background(), k.threadID, k.repoID, k.number, seen.head, seenDelivered, seen.keys)
			return
		}
		s.undelivered(k, repo, sent, retry, err)
	}
	// 带标签：回合正常结束时驱动完成提醒（R25，见 TurnObserver）
	_, err = s.th.Deliver(ctx, k.threadID, threads.AutoMessage{Text: composeEvent(repo, k.number, msg), Tag: newTurnTag()}, ack)
	var te *threads.Error
	switch {
	case err == nil:
		return
	case errors.As(err, &te) && te.Code == threads.CodeWorkspaceArchiveCorrupt:
		s.settleOutbox(ctx, k.threadID, sent, true)
		slog.Warn("github: 工作区存档损坏，回流未送达", "thread", k.threadID, "repo", repo, "number", k.number, "code", te.Code)
		if _, told := s.archiveTold.LoadOrStore(k.threadID, struct{}{}); !told && s.n != nil {
			s.postThreadError(ctx, k.threadID, s.st.OwnerText(ctx,
				"GitHub 消息没有送达：工作区的存档坏了，恢复不了。",
				"GitHub messages were not delivered because the workspace archive is damaged and cannot be restored."))
		}
	case errors.As(err, &te) && (te.Code == "not_found" || te.Code == "archived"):
		// 线程没了：丢弃
		s.settleOutbox(ctx, k.threadID, sent, true)
	case ctx.Err() != nil: // 停机中：重启后再投
		s.releaseOutbox(sent)
	default:
		s.undelivered(k, repo, sent, retry, err)
	}
}

// undelivered 处理线程没收下的一批：逐条看，超过最长保留时间的丢弃并告诉主人，其余留着，按退避再投。可在线程锁下调用，
// 所以通知另行排队。
func (s *Service) undelivered(k outboxKey, repo string, rows []db.GithubOutbox, retry outboxBackoff, err error) {
	cutoff := s.now().Add(-outboxMaxAge).UnixMilli()
	var expired, kept []db.GithubOutbox
	for _, r := range rows {
		if r.CreatedAt < cutoff {
			expired = append(expired, r)
		} else {
			kept = append(kept, r)
		}
	}
	if len(kept) > 0 {
		slog.Info("github: 线程未接受回流，稍后重试", "thread", k.threadID, "err", err)
		s.retryOutbox(k, retry, retry.rejected)
		s.settleOutbox(context.Background(), k.threadID, kept, false)
	}
	if len(expired) == 0 {
		return
	}
	slog.Warn("github: 回流超过最长保留时间，丢弃", "thread", k.threadID, "repo", repo, "number", k.number, "rows", len(expired), "err", err)
	s.settleOutbox(context.Background(), k.threadID, expired, true)
	if s.n != nil && !s.enqueue(func(ctx context.Context) { s.tellExpired(ctx, k, repo, expired) }) {
		slog.Warn("github: 任务队列已满，没有通知回流已丢弃", "thread", k.threadID, "number", k.number)
	}
}

// outboxBackoff 是一个键连续没投成的次数与下次投递的时刻；只在内存里，重启后重新计。
type outboxBackoff struct {
	at                   time.Time
	unverified, rejected int  // 没查到作者权限、线程拒收
	readFailures         int  // 复核前本地读库失败
	readNotified         bool // 本次读库故障已经提醒过
	quota                bool // 在等 GitHub 额度恢复
}

// quotaReset 报告 err 是不是 GitHub 额度用尽，以及什么时候恢复；已经过了的不算。
func (s *Service) quotaReset(err error) (time.Time, bool) {
	var ge *ghError
	if !errors.As(err, &ge) || ge.Kind != kindRateLimited || !ge.RetryAt.After(s.now()) {
		return time.Time{}, false
	}
	return ge.RetryAt, true
}

// waitQuota 让一个键等到额度恢复再查，不计入重试次数。
func (s *Service) waitQuota(k outboxKey, b outboxBackoff, at time.Time) {
	b.at, b.quota = at, true
	s.setBackoff(k, b)
}

// retryOutbox 记下一个键第 n 次没投成，隔 outboxRetryAfter 再投，按次数翻倍（至多 8 分钟）。
func (s *Service) retryOutbox(k outboxKey, b outboxBackoff, n int) {
	b.at, b.quota = s.now().Add(outboxRetryAfter<<min(n-1, 4)), false
	s.setBackoff(k, b)
}

func (s *Service) setBackoff(k outboxKey, b outboxBackoff) {
	s.outboxMu.Lock()
	defer s.outboxMu.Unlock()
	if s.outboxRetry == nil {
		s.outboxRetry = map[outboxKey]outboxBackoff{}
	}
	s.outboxRetry[k] = b
}

// retryRejected 清掉 match 的键因线程拒收而排定的等待：agent 就绪、回合结束或来了新评论，不必再等。没查到权限、等额度恢复的照旧等。
func (s *Service) retryRejected(match func(outboxKey) bool) {
	s.outboxMu.Lock()
	defer s.outboxMu.Unlock()
	maps.DeleteFunc(s.outboxRetry, func(k outboxKey, b outboxBackoff) bool {
		return b.unverified == 0 && b.readFailures == 0 && !b.quota && match(k)
	})
}

// ciVerdict 是 CI 回流行在投递前的对账结论。
type ciVerdict int

const (
	ciStale   ciVerdict = iota // 已不成立（PR 不再打开、头提交已变、CI 已转好、失败已消失或超过保留时间）：直接结清
	ciHold                     // 暂不投递，留待下一轮（线程还在回合里，或现查出错）
	ciDeliver                  // 按现查的失败检查投递
)

type ciReconciled struct {
	verdict ciVerdict
	row     db.GithubOutbox // ciDeliver：取最新一行，item 换成现查结果
	head    string          // ciDeliver：PR 当前头提交
	keys    []string        // ciDeliver：消息里列出的检查运行（投递被接受后记入已知集合）
}

// reconcileCI 在投递前核对一个键的 CI 回流行。入队时的失败快照可能在排队期间过时：agent 自己在回合里盯着 CI
// 修好、重跑或合并时，回合结束后再收到这条失败只会误导它。所以：
//   - 只读库就能判定过时的（PR 不再打开、头提交已变、汇总已是 success、超过保留时间）每一轮都先判，线程在回合里也结清；
//   - 线程还在回合里时不交给 omp（followUp 会在回合结束后才被处理，期间再变就晚了），留到线程静止后的下一轮；
//   - 线程静止时现查头提交上的失败检查并去掉线程已知的运行（github_seen）：没有剩下的就结清，否则按剩下的投递。
//     投递后 agent 立即开始处理，不再排队变旧。
func (s *Service) reconcileCI(ctx context.Context, k outboxKey, ci []db.GithubOutbox, now time.Time) ciReconciled {
	hold := ciReconciled{verdict: ciHold}
	pull, err := s.st.Q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: k.repoID, Number: k.number})
	if isNoRows(err) {
		return ciReconciled{}
	}
	if err != nil {
		slog.Warn("github: 读取 PR 失败，CI 回流留待下一轮", "thread", k.threadID, "number", k.number, "err", err)
		return hold
	}
	if pull.State != "open" || deref(pull.Checks) == "success" || ci[0].CreatedAt < now.Add(-outboxMaxAge).UnixMilli() {
		return ciReconciled{}
	}
	latest := ci[len(ci)-1]
	var it outboxItem
	if err := json.Unmarshal([]byte(latest.Item), &it); err != nil || !ciHeadMatches(it, pull.HeadSha) {
		return ciReconciled{}
	}
	th, err := s.st.Q.GetThread(ctx, k.threadID)
	if err != nil && !isNoRows(err) {
		slog.Warn("github: 读取线程失败，CI 回流留待下一轮", "thread", k.threadID, "err", err)
		return hold
	}
	if err == nil && th.State == threads.StateWorking {
		return hold
	}
	slot, err := s.repoSlot(ctx, k.repoID, k.threadID)
	if err != nil {
		slog.Info("github: 取仓库槽位失败，CI 回流留待下一轮", "thread", k.threadID, "err", err)
		return hold
	}
	checks, complete, err := s.failedChecks(ctx, slot, pull.RepoFullName, pull.HeadSha)
	if err != nil {
		if ctx.Err() == nil {
			slog.Info("github: 现查失败检查出错，CI 回流留待下一轮", "thread", k.threadID, "number", k.number, "err", err)
		}
		return hold
	}
	visible := len(checks)
	if checks, err = s.unseenChecks(ctx, k.threadID, k.repoID, k.number, checks); err != nil {
		slog.Warn("github: 读取已知集合失败，CI 回流留待下一轮", "thread", k.threadID, "err", err)
		return hold
	}
	truncated := false
	if len(checks) == 0 {
		// 列表完整、或列出的失败线程都已知、或汇总已不是失败：结清。
		// 列表被截断、列出的检查里没有失败而汇总仍是失败时，失败在没列出的部分：照实投递一条（不列检查、不记入已知集合），
		// 不反复留待现查
		if complete || visible > 0 || deref(pull.Checks) != "failure" {
			return ciReconciled{}
		}
		truncated = true
	}
	checks, more := capChecks(checks)
	it.SHA, it.Head, it.Checks, it.More, it.Truncated = pull.HeadSha[:min(7, len(pull.HeadSha))], pull.HeadSha, checks, more, truncated
	raw, err := json.Marshal(it)
	if err != nil {
		return hold
	}
	latest.Item = string(raw)
	return ciReconciled{verdict: ciDeliver, row: latest, head: pull.HeadSha, keys: checkKeys(checks)}
}

// ciHeadMatches 报告 CI 回流行是否针对 PR 当前的头提交（旧行只有 7 位短 sha，按前缀比对）。
func ciHeadMatches(it outboxItem, head string) bool {
	if it.Head != "" {
		return it.Head == head
	}
	return it.SHA != "" && strings.HasPrefix(head, it.SHA)
}

// releaseOutbox 把留待下一轮的行移出在途集合（库里仍是待投）。
func (s *Service) releaseOutbox(rows []db.GithubOutbox) {
	s.outboxMu.Lock()
	defer s.outboxMu.Unlock()
	for _, r := range rows {
		delete(s.outboxSending, r.ID)
	}
}

// settleOutbox 结束一批回流的在途状态：done 为真时标为已投递（含丢弃），否则留作待投；随后移出 outboxSending。
func (s *Service) settleOutbox(ctx context.Context, threadID string, rows []db.GithubOutbox, done bool) {
	s.outboxMu.Lock()
	defer s.outboxMu.Unlock()
	if done {
		idList := make([]string, len(rows))
		for i, r := range rows {
			idList[i] = r.ID
		}
		at := s.now().UnixMilli()
		if err := s.st.Q.MarkGithubOutboxDelivered(ctx, db.MarkGithubOutboxDeliveredParams{DeliveredAt: &at, Ids: idList}); err != nil {
			slog.Warn("github: 标记回流已投递失败", "thread", threadID, "err", err)
		}
	}
	for _, r := range rows {
		delete(s.outboxSending, r.ID)
	}
}
