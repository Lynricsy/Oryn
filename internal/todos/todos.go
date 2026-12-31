// Package todos 是项目待办：属于项目、不属于任何线程的待办清单。REST（主人与全局助手）、orb 内的 `oryn todo`
// 与建线程时的关联共用这里的校验与排序。包只依赖 store 与 apigen，不引用 threads / coord，保持为叶子包。
package todos

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// MaxText 是单条待办的最大字符数（rune）。
	MaxText = 2000
	// MaxPerProject 是每个项目的待办上限（含已完成）。
	MaxPerProject = 500
)

// 错误码。
const (
	CodeNotFound        = "not_found"
	CodeInvalid         = "invalid_request"
	CodeProjectArchived = "project_archived"
	CodeLimit           = "todo_limit"
	CodeForbidden       = "forbidden"
)

// Error 是项目待办的业务错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Coded 让 threads 把它映射成同码的线程错误（建线程时关联待办失败）。
func (e *Error) Coded() (code, message string) { return e.Code, e.Message }

func errf(code, msg string) *Error { return &Error{Code: code, Message: msg} }

// Config 是服务的可选配置。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// Changed 在某项目的待办变了之后调用；nil = 不通知。
	Changed func(projectID string)
}

// Service 是项目待办服务。
type Service struct {
	cfg Config
	st  *store.Store
}

// New 创建服务。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

// AddInput 是新增一条待办的输入。
type AddInput struct {
	Text   string
	Origin apigen.ProjectTodoOrigin
	// SourceThreadID 只在 Origin = agent 时给：登记它的线程。
	SourceThreadID string
	// SourceSpace 为真表示 SourceThreadID 是 Space 协调对话。
	SourceSpace bool
}

// List 返回项目的全部待办：未完成的按排序在前，已完成的按完成时间倒序在后。
func (s *Service) List(ctx context.Context, projectID string) ([]apigen.ProjectTodo, error) {
	if _, err := project(ctx, s.st.Q, projectID, false); err != nil {
		return nil, err
	}
	return list(ctx, s.st.Q, projectID)
}

// Add 在未完成的末尾新增一条待办。
func (s *Service) Add(ctx context.Context, projectID string, in AddInput) (apigen.ProjectTodo, error) {
	text, err := cleanText(in.Text)
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	now := s.now()
	id := ids.New("ptd")
	var row db.ProjectTodo
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		n, err := q.CountProjectTodos(ctx, projectID)
		if err != nil {
			return err
		}
		if n >= MaxPerProject {
			return errf(CodeLimit, "a project can have at most 500 todos; clear completed ones first")
		}
		pos, err := q.MaxProjectTodoPosition(ctx, projectID)
		if err != nil {
			return err
		}
		var src *string
		if in.Origin == apigen.ProjectTodoOriginAgent && in.SourceThreadID != "" {
			src = &in.SourceThreadID
		}
		space := int64(0)
		if src != nil && in.SourceSpace {
			space = 1
		}
		if err := q.InsertProjectTodo(ctx, db.InsertProjectTodoParams{ID: id, ProjectID: projectID, Text: text, Position: pos + 1,
			Origin: string(in.Origin), SourceThreadID: src, SourceSpace: space, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		row, err = q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
		return err
	})
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	s.Notify(projectID)
	return toAPI(row), nil
}

// Patch 修改一条待办的文本、完成状态或承接线程；by 是主人或全局助手，改了文本或完成状态时记为最后修改者。
func (s *Service) Patch(ctx context.Context, projectID, id string, p apigen.ProjectTodoPatch, by apigen.ProjectTodoEditor) (apigen.ProjectTodo, error) {
	if p.Text == nil && p.Done == nil && p.ThreadID == nil {
		return apigen.ProjectTodo{}, errf(CodeInvalid, "nothing to change")
	}
	var text string
	if p.Text != nil {
		t, err := cleanText(*p.Text)
		if err != nil {
			return apigen.ProjectTodo{}, err
		}
		text = t
	}
	now := s.now()
	var row db.ProjectTodo
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		cur, err := q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
		if errors.Is(err, sql.ErrNoRows) {
			return errf(CodeNotFound, "todo not found")
		}
		if err != nil {
			return err
		}
		up := updateOf(cur, now)
		if p.Text != nil && text != cur.Text {
			up.Text = text
			editedBy(&up, by, "", now)
		}
		if p.Done != nil {
			switch {
			case *p.Done && cur.DoneAt == nil:
				up.DoneAt = &now
				editedBy(&up, by, "", now)
			case !*p.Done && cur.DoneAt != nil:
				if err := reopen(ctx, q, &up); err != nil {
					return err
				}
				editedBy(&up, by, "", now)
			}
		}
		if p.ThreadID != nil {
			if *p.ThreadID == "" {
				up.ThreadID = nil
			} else {
				th, err := q.GetThread(ctx, *p.ThreadID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err != nil || th.Kind != string(apigen.ThreadKindWork) || th.ProjectID == nil || *th.ProjectID != projectID {
					return errf(CodeInvalid, "threadId must be a work thread of this project")
				}
				tid := *p.ThreadID
				up.ThreadID = &tid
			}
		}
		if _, err := q.UpdateProjectTodo(ctx, up); err != nil {
			return err
		}
		row, err = q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
		return err
	})
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	s.Notify(projectID)
	return toAPI(row), nil
}

// Reorder 调整未完成待办的顺序：ids 中存在且未完成的（去重，保留首次出现）在前，其余未完成项按原相对顺序在后。
// 未知或已完成的 id 被忽略（并发下不报错）；已完成项不动。
func (s *Service) Reorder(ctx context.Context, projectID string, order []string) ([]apigen.ProjectTodo, error) {
	now := s.now()
	var out []apigen.ProjectTodo
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		rows, err := q.ListProjectTodos(ctx, projectID)
		if err != nil {
			return err
		}
		var open []db.ProjectTodo
		byID := map[string]db.ProjectTodo{}
		for _, r := range rows {
			if r.DoneAt == nil {
				open = append(open, r)
				byID[r.ID] = r
			}
		}
		final := make([]db.ProjectTodo, 0, len(open))
		seen := make(map[string]bool, len(open))
		for _, id := range order {
			if r, ok := byID[id]; ok && !seen[id] {
				seen[id] = true
				final = append(final, r)
			}
		}
		for _, r := range open {
			if !seen[r.ID] {
				final = append(final, r)
			}
		}
		for i, r := range final {
			pos := int64(i + 1)
			if r.Position == pos {
				continue
			}
			if err := q.SetProjectTodoPosition(ctx, db.SetProjectTodoPositionParams{Position: pos, UpdatedAt: now, ID: r.ID, ProjectID: projectID}); err != nil {
				return err
			}
		}
		out, err = list(ctx, q, projectID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Notify(projectID)
	return out, nil
}

// Delete 删除一条待办。
func (s *Service) Delete(ctx context.Context, projectID, id string) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		n, err := q.DeleteProjectTodo(ctx, db.DeleteProjectTodoParams{ID: id, ProjectID: projectID})
		if err != nil {
			return err
		}
		if n == 0 {
			return errf(CodeNotFound, "todo not found")
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.Notify(projectID)
	return nil
}

// EditOwn 改调用方线程自己登记的一条待办的文本（orb 内 `oryn todo edit`），能改哪些见 ownOpen。
func (s *Service) EditOwn(ctx context.Context, projectID, threadID, id, text string) (apigen.ProjectTodo, error) {
	text, err := cleanText(text)
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	now := s.now()
	var row db.ProjectTodo
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		cur, err := ownOpen(ctx, q, projectID, threadID, id)
		if err != nil {
			return err
		}
		up := updateOf(cur, now)
		up.Text = text
		editedBy(&up, apigen.ProjectTodoEditorAgent, threadID, now)
		if _, err := q.UpdateProjectTodo(ctx, up); err != nil {
			return err
		}
		row, err = q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
		return err
	})
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	s.Notify(projectID)
	return toAPI(row), nil
}

// RemoveOwn 撤回调用方线程自己登记的一条待办（orb 内 `oryn todo rm`），能撤哪些见 ownOpen。
func (s *Service) RemoveOwn(ctx context.Context, projectID, threadID, id string) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		if _, err := ownOpen(ctx, q, projectID, threadID, id); err != nil {
			return err
		}
		_, err := q.DeleteProjectTodo(ctx, db.DeleteProjectTodoParams{ID: id, ProjectID: projectID})
		return err
	})
	if err != nil {
		return err
	}
	s.Notify(projectID)
	return nil
}

// commitRe 是 Complete 接受的提交哈希：7–64 位小写十六进制（SHA-1 短 / 全哈希与 SHA-256 仓库都覆盖）。
var commitRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Complete 由 orb 内 agent 勾选一条待办（`oryn todo done`）：项目里任何未完成的待办都可以，不论谁登记、是否有线程承接。
// 记下勾选它的线程 threadID，commit 非空时一并记下（证明它已完成的提交哈希，存为小写）。已完成 → invalid_request（不覆盖
// 别人的勾选记录）；不存在 → not_found。主人可以随时重新打开，重新打开时这两项清空。
func (s *Service) Complete(ctx context.Context, projectID, threadID, id, commit string) (apigen.ProjectTodo, error) {
	hash, err := cleanCommit(commit)
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	now := s.now()
	var row db.ProjectTodo
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		cur, err := getTodo(ctx, q, projectID, id)
		if err != nil {
			return err
		}
		if cur.DoneAt != nil {
			return errf(CodeInvalid, "todo is already done")
		}
		up := updateOf(cur, now)
		up.DoneAt, up.DoneThreadID, up.DoneCommit, up.DoneSpace = &now, &threadID, hash, 0
		editedBy(&up, apigen.ProjectTodoEditorAgent, threadID, now)
		if _, err := q.UpdateProjectTodo(ctx, up); err != nil {
			return err
		}
		row, err = q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
		return err
	})
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	s.Notify(projectID)
	return toAPI(row), nil
}

// ownOpen 读一条 orb 内 agent 可以自行更正的待办：该线程登记的（origin = agent、sourceThreadId = threadID）、未完成、
// 还没有线程承接。别人登记的、已完成的、已派给线程的 → forbidden（删除与改别人的待办由主人决定，勾选见 Complete）；不存在 → not_found。
// 在写入的同一事务里检查，并发的勾选或派发不会被越过。threadID 是调用方声明的线程（orb 内可改的 ORYN_THREAD_ID，
// 控制面只校验它属于本 orb）：这里防的是误改，同一 orb 的线程之间不是安全边界；隔离靠 orb 与 origin。
func ownOpen(ctx context.Context, q *db.Queries, projectID, threadID, id string) (db.ProjectTodo, error) {
	cur, err := q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.ProjectTodo{}, errf(CodeNotFound, "todo not found")
	}
	if err != nil {
		return db.ProjectTodo{}, err
	}
	switch {
	case cur.Origin != string(apigen.ProjectTodoOriginAgent) || cur.SourceThreadID == nil || *cur.SourceThreadID != threadID:
		return db.ProjectTodo{}, errf(CodeForbidden, "only todos added by this thread can be edited or removed here")
	case cur.DoneAt != nil:
		return db.ProjectTodo{}, errf(CodeForbidden, "todo is already done")
	case cur.ThreadID != nil:
		return db.ProjectTodo{}, errf(CodeForbidden, "todo is already taken by a thread")
	}
	return cur, nil
}

// ClearDone 只删指定范围内仍已完成的待办。nil 表示全部，非 nil 的空切片不删。
func (s *Service) ClearDone(ctx context.Context, projectID string, ids []string) ([]apigen.ProjectTodo, error) {
	if len(ids) > MaxPerProject {
		return nil, errf(CodeInvalid, "too many to-do IDs")
	}
	var out []apigen.ProjectTodo
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := project(ctx, q, projectID, true); err != nil {
			return err
		}
		var err error
		if ids == nil {
			_, err = q.DeleteDoneProjectTodos(ctx, projectID)
		} else if len(ids) > 0 {
			_, err = q.DeleteDoneProjectTodosByIDs(ctx, db.DeleteDoneProjectTodosByIDsParams{ProjectID: projectID, Ids: ids})
		}
		if err != nil {
			return err
		}
		out, err = list(ctx, q, projectID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Notify(projectID)
	return out, nil
}

// CheckLinkable 确认待办存在、属于该项目且未完成，否则 not_found（建线程前预检，避免白建 orb）。
func (s *Service) CheckLinkable(ctx context.Context, projectID, id string) error {
	row, err := s.st.Q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.DoneAt != nil) {
		return errf(CodeNotFound, "todo not found or already done")
	}
	return err
}

// LinkTx 在建线程的事务里把待办挂到新线程（threads.CreateParams.InitTx 用）；待办不存在、不属于该项目或已完成 → not_found。
// 不查项目是否归档：归档项目本就不能建线程。
func (s *Service) LinkTx(ctx context.Context, q *db.Queries, projectID, id, threadID string) error {
	n, err := q.LinkProjectTodoThread(ctx, db.LinkProjectTodoThreadParams{ThreadID: &threadID, UpdatedAt: s.now(), ID: id, ProjectID: projectID})
	if err != nil {
		return err
	}
	if n == 0 {
		return errf(CodeNotFound, "todo not found or already done")
	}
	return nil
}

// Notify 广播该项目的待办变了（事务外的调用方在提交后用）。
func (s *Service) Notify(projectID string) {
	if s.cfg.Changed != nil {
		s.cfg.Changed(projectID)
	}
}

func (s *Service) now() int64 { return s.cfg.Now().UnixMilli() }

// project 读项目：不存在 → not_found；write 为真且项目已归档 → project_archived。
func project(ctx context.Context, q *db.Queries, projectID string, write bool) (db.Project, error) {
	p, err := q.GetProject(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errf(CodeNotFound, "project not found")
	}
	if err != nil {
		return p, err
	}
	if write && p.ArchivedAt != nil {
		return p, errf(CodeProjectArchived, "todos of an archived project are read-only")
	}
	return p, nil
}

// cleanCommit 规整提交哈希（小写）；空 → nil，格式不对 → invalid_request。
func cleanCommit(s string) (*string, error) {
	c := strings.ToLower(strings.TrimSpace(s))
	if c == "" {
		return nil, nil
	}
	if !commitRe.MatchString(c) {
		return nil, errf(CodeInvalid, "commit must be a 7-64 character hex commit hash")
	}
	return &c, nil
}

func cleanText(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errf(CodeInvalid, "text is required")
	}
	if utf8.RuneCountInString(s) > MaxText {
		return "", errf(CodeInvalid, "text must be at most 2000 characters")
	}
	return s, nil
}

func list(ctx context.Context, q *db.Queries, projectID string) ([]apigen.ProjectTodo, error) {
	rows, err := q.ListProjectTodos(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ProjectTodo, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAPI(r))
	}
	return out, nil
}

func toAPI(r db.ProjectTodo) apigen.ProjectTodo {
	flag := func(v int64) *bool {
		if v == 0 {
			return nil
		}
		return new(true)
	}
	var last *apigen.ProjectTodoLastEdit
	if r.EditedBy != nil && r.EditedAt != nil {
		last = &apigen.ProjectTodoLastEdit{By: apigen.ProjectTodoEditor(*r.EditedBy), At: *r.EditedAt, ThreadID: r.EditedThreadID}
	}
	return apigen.ProjectTodo{
		Revision:       r.Revision,
		SourceSpace:    flag(r.SourceSpace),
		DoneSpace:      flag(r.DoneSpace),
		SpaceEditedAt:  r.SpaceEditedAt,
		LastEdit:       last,
		ID:             r.ID,
		Text:           r.Text,
		Origin:         apigen.ProjectTodoOrigin(r.Origin),
		DoneAt:         r.DoneAt,
		ThreadID:       r.ThreadID,
		SourceThreadID: r.SourceThreadID,
		DoneThreadID:   r.DoneThreadID,
		DoneCommit:     r.DoneCommit,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}
