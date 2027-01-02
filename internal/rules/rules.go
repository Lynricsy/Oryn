// Package rules 是项目规矩：主人定的、这个项目的线程一直要照做的话。只有主人能让一条生效、改、停或删。
// 线程在每条消息送达前来问该照做哪几条（ForThread），正文随那条消息送进对话，系统提示词不变。
package rules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// MaxText、MaxTopic 是一条规矩与「什么时候用得上」的字数上限（rune）。
	MaxText  = 120
	MaxTopic = 12
	// MaxChars 是一个项目生效中的规矩合计字数上限：线程只会拿到其中管得着它的，不会更多。超了不让再生效，从不截短。
	MaxChars = 2000
	// MaxPerProject 是一个项目的规矩总数上限，含停用、提议与不要的。
	MaxPerProject = 200
)

// 错误码。
const (
	CodeNotFound        = "not_found"
	CodeInvalid         = "invalid_request"
	CodeProjectArchived = "project_archived"
	CodeConflict        = "conflict"
	CodeFull            = "rules_full"
	CodeLimit           = "rule_limit"
)

// Error 是带错误码的业务错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Service 是项目规矩服务。
type Service struct {
	st  *store.Store
	now func() time.Time
}

// New 创建服务；now 为 nil 时用 time.Now。
func New(st *store.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{st: st, now: now}
}

// List 返回项目的全部规矩、各自的出处与生效中的合计字数。
func (s *Service) List(ctx context.Context, projectID string) (apigen.ProjectRuleList, error) {
	out := apigen.ProjectRuleList{Rules: []apigen.ProjectRule{}, MaxChars: MaxChars}
	if _, err := project(ctx, s.st.Q, projectID, false); err != nil {
		return out, err
	}
	rows, err := s.st.Q.ListProjectRules(ctx, projectID)
	if err != nil {
		return out, err
	}
	srcs, err := s.st.Q.ListProjectRuleSources(ctx, projectID)
	if err != nil {
		return out, err
	}
	byRule := map[string][]db.ProjectRuleSource{}
	for _, src := range srcs {
		byRule[src.RuleID] = append(byRule[src.RuleID], src)
	}
	for _, r := range rows {
		out.Rules = append(out.Rules, toAPI(r, byRule[r.ID]))
	}
	out.Chars = activeChars(rows)
	return out, nil
}

// Create 新增一条主人自己写的规矩，马上生效。
func (s *Service) Create(ctx context.Context, projectID string, in apigen.ProjectRuleCreate) (apigen.ProjectRule, error) {
	r := db.ProjectRule{Text: in.Text, Scope: string(in.Scope), SpaceID: in.SpaceID}
	if in.Topic != nil {
		r.Topic = *in.Topic
	}
	id, now := ids.New("prl"), s.now().UnixMilli()
	return s.write(ctx, projectID, id, func(q *db.Queries, rows []db.ProjectRule) error {
		if len(rows) >= MaxPerProject {
			return errf(CodeLimit, "a project can have at most %d rules; delete some first", MaxPerProject)
		}
		if err := clean(ctx, q, &r); err != nil {
			return err
		}
		if err := fits(rows, r); err != nil {
			return err
		}
		if err := q.InsertProjectRule(ctx, db.InsertProjectRuleParams{ID: id, ProjectID: projectID, Text: r.Text, Topic: r.Topic,
			Scope: r.Scope, SpaceID: r.SpaceID, State: string(apigen.ProjectRuleStateActive), Phrases: "[]", Now: now, DecidedAt: &now}); err != nil {
			return err
		}
		return q.InsertProjectRuleSource(ctx, db.InsertProjectRuleSourceParams{ID: ids.New("prs"), RuleID: id,
			Kind: string(apigen.ProjectRuleSourceWritten), Quote: r.Text, SaidAt: &now, CreatedAt: now})
	})
}

// Patch 修改一条规矩的文字、时机、范围或状态。
func (s *Service) Patch(ctx context.Context, projectID, id string, p apigen.ProjectRulePatch) (apigen.ProjectRule, error) {
	if p.Text == nil && p.Topic == nil && p.Scope == nil && p.State == nil {
		return apigen.ProjectRule{}, errf(CodeInvalid, "nothing to change")
	}
	if p.SpaceID != nil && p.Scope == nil {
		return apigen.ProjectRule{}, errf(CodeInvalid, "spaceId needs scope")
	}
	return s.write(ctx, projectID, id, func(q *db.Queries, rows []db.ProjectRule) error {
		r, rest, ok := split(rows, id)
		if !ok {
			return errf(CodeNotFound, "rule not found")
		}
		if r.Rev != p.Rev {
			return errf(CodeConflict, "the rule was changed elsewhere; reload it")
		}
		if p.Text != nil {
			r.Text = *p.Text
		}
		if p.Topic != nil {
			r.Topic = *p.Topic
		}
		if p.Scope != nil {
			r.Scope, r.SpaceID = string(*p.Scope), p.SpaceID
		}
		if p.State != nil {
			if err := moves(r.State, *p.State); err != nil {
				return err
			}
			r.State = string(*p.State)
		}
		// Space 已经删了的规矩仍能停用、不要；改范围或让它生效时才要求 Space 还在
		if p.Scope != nil || p.Text != nil || p.Topic != nil || r.State == string(apigen.ProjectRuleStateActive) {
			if err := clean(ctx, q, &r); err != nil {
				return err
			}
		}
		if r.State == string(apigen.ProjectRuleStateActive) {
			if err := fits(rest, r); err != nil {
				return err
			}
		}
		n, err := q.UpdateProjectRule(ctx, db.UpdateProjectRuleParams{Text: r.Text, Topic: r.Topic, Scope: r.Scope, SpaceID: r.SpaceID,
			State: r.State, Now: s.now().UnixMilli(), ID: id, ProjectID: projectID, Rev: p.Rev})
		if err == nil && n == 0 {
			return errf(CodeConflict, "the rule was changed elsewhere; reload it")
		}
		return err
	})
}

// Delete 删掉一条规矩，连同出处。
func (s *Service) Delete(ctx context.Context, projectID, id string) error {
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		n, err := q.DeleteProjectRule(ctx, db.DeleteProjectRuleParams{ID: id, ProjectID: projectID})
		if err == nil && n == 0 {
			return errf(CodeNotFound, "rule not found")
		}
		return err
	})
}

// ForThread 返回工作线程 t 现在该照做的规矩，只含正文。没有项目的线程一条也没有。
//
// 由不可信输入驱动的线程（外人写的 issue 等）也不带：它的回复可能公开，规矩里又写着什么情况下可以合并这类放行条件。
func (s *Service) ForThread(ctx context.Context, t db.Thread) ([]apigen.LinkCtlRule, error) {
	out := []apigen.LinkCtlRule{}
	if t.ProjectID == nil || t.Kind != "work" || t.Untrusted {
		return out, nil
	}
	rows, err := s.st.Q.ListActiveProjectRules(ctx, *t.ProjectID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if applies(r, t) {
			out = append(out, apigen.LinkCtlRule{ID: r.ID, Rev: r.Rev, Text: r.Text, Topic: r.Topic})
		}
	}
	return out, nil
}

// applies 报告规矩 r 管不管线程 t。按建线程时记下的来处认，不看内容：Space 派的有 space_id；全局助手派的是主 Bot 来源，
// 别的 Bot 派的不算。分叉与子线程沿用来源线程的来处。
func applies(r db.ProjectRule, t db.Thread) bool {
	switch apigen.ProjectRuleScope(r.Scope) {
	case apigen.ProjectRuleScopeProject:
		return true
	case apigen.ProjectRuleScopeAssistant:
		return t.SpaceID == nil && t.OriginBotID != nil && *t.OriginBotID == bots.PrimaryID
	case apigen.ProjectRuleScopeSpace:
		return t.SpaceID != nil && r.SpaceID != nil && *t.SpaceID == *r.SpaceID
	}
	return false
}

// write 在一个事务里读出项目现有的规矩、执行 fn，再读回 id 这一条。
func (s *Service) write(ctx context.Context, projectID, id string, fn func(*db.Queries, []db.ProjectRule) error) (apigen.ProjectRule, error) {
	var out apigen.ProjectRule
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		rows, err := q.ListProjectRules(ctx, projectID)
		if err != nil {
			return err
		}
		if err := fn(q, rows); err != nil {
			return err
		}
		r, err := q.GetProjectRule(ctx, db.GetProjectRuleParams{ID: id, ProjectID: projectID})
		if err != nil {
			return err
		}
		srcs, err := q.ListProjectRuleSources(ctx, projectID)
		if err != nil {
			return err
		}
		var own []db.ProjectRuleSource
		for _, src := range srcs {
			if src.RuleID == id {
				own = append(own, src)
			}
		}
		out = toAPI(r, own)
		return nil
	})
	return out, err
}

func project(ctx context.Context, q *db.Queries, id string, write bool) (db.Project, error) {
	p, err := q.GetProject(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errf(CodeNotFound, "project not found")
	}
	if err == nil && write && p.ArchivedAt != nil {
		return p, errf(CodeProjectArchived, "rules of an archived project are read-only")
	}
	return p, err
}

// moves 检查状态能不能从 from 改成 to：提议由主人点头或不要；点过头的只在生效与停用之间换。
func moves(from string, to apigen.ProjectRuleState) error {
	switch to {
	case apigen.ProjectRuleStateActive:
		return nil
	case apigen.ProjectRuleStatePaused:
		if from == string(apigen.ProjectRuleStateActive) || from == string(to) {
			return nil
		}
	case apigen.ProjectRuleStateDeclined:
		if from == string(apigen.ProjectRuleStateProposed) || from == string(to) {
			return nil
		}
	}
	return errf(CodeInvalid, "a %s rule cannot become %s", from, to)
}

// clean 规整并校验要写入的字段。
func clean(ctx context.Context, q *db.Queries, r *db.ProjectRule) error {
	r.Text, r.Topic = oneLine(r.Text), oneLine(r.Topic)
	if n := utf8.RuneCountInString(r.Text); n == 0 || n > MaxText {
		return errf(CodeInvalid, "text must be 1 to %d characters", MaxText)
	}
	if utf8.RuneCountInString(r.Topic) > MaxTopic {
		return errf(CodeInvalid, "topic must be at most %d characters", MaxTopic)
	}
	switch apigen.ProjectRuleScope(r.Scope) {
	case apigen.ProjectRuleScopeProject, apigen.ProjectRuleScopeAssistant:
		if r.SpaceID != nil {
			return errf(CodeInvalid, "spaceId is only for scope space")
		}
	case apigen.ProjectRuleScopeSpace:
		if r.SpaceID == nil {
			return errf(CodeInvalid, "scope space needs spaceId")
		}
		if _, err := q.GetSpace(ctx, *r.SpaceID); errors.Is(err, sql.ErrNoRows) {
			return errf(CodeInvalid, "space not found")
		} else if err != nil {
			return err
		}
	default:
		return errf(CodeInvalid, "unknown scope")
	}
	return nil
}

// oneLine 把换行、控制字符与连续空白并成一个空格：规矩在送进对话的清单里占一行，不能自己另起一段。
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

func chars(r db.ProjectRule) int {
	return utf8.RuneCountInString(r.Text) + utf8.RuneCountInString(r.Topic)
}

func activeChars(rows []db.ProjectRule) int {
	n := 0
	for _, r := range rows {
		if r.State == string(apigen.ProjectRuleStateActive) {
			n += chars(r)
		}
	}
	return n
}

// fits 检查 r 生效后合计是否超限。
func fits(rest []db.ProjectRule, r db.ProjectRule) error {
	if n := activeChars(rest) + chars(r); n > MaxChars {
		return errf(CodeFull, "active rules would total %d characters, over the limit of %d; pause or shorten one first", n, MaxChars)
	}
	return nil
}

// split 从 rows 里取出 id 这一条与其余各条。
func split(rows []db.ProjectRule, id string) (db.ProjectRule, []db.ProjectRule, bool) {
	var r db.ProjectRule
	rest, ok := make([]db.ProjectRule, 0, len(rows)), false
	for _, x := range rows {
		if x.ID == id {
			r, ok = x, true
			continue
		}
		rest = append(rest, x)
	}
	return r, rest, ok
}

func toAPI(r db.ProjectRule, srcs []db.ProjectRuleSource) apigen.ProjectRule {
	out := apigen.ProjectRule{ID: r.ID, Text: r.Text, Topic: r.Topic, Scope: apigen.ProjectRuleScope(r.Scope), SpaceID: r.SpaceID,
		State: apigen.ProjectRuleState(r.State), Rev: r.Rev, Sources: []apigen.ProjectRuleSource{}, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	for _, s := range srcs {
		src := apigen.ProjectRuleSource{Kind: apigen.ProjectRuleSourceKind(s.Kind), Quote: s.Quote, ThreadID: s.ThreadID, SaidAt: s.SaidAt, Verified: s.Verified != 0}
		if s.SaidBy != "" {
			src.SaidBy = &s.SaidBy
		}
		if s.Ref != "" {
			src.Ref = &s.Ref
		}
		out.Sources = append(out.Sources, src)
	}
	return out
}
