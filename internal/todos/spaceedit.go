package todos

import (
	"context"
	"database/sql"
	"errors"
	"regexp"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Space 协调者改动待办（coord 的 update_todo / complete_todo）。能动项目里的任何一条，不论谁登记；来源不变，每次改动留一行
// 记录（project_todo_space_edits），主人据此看到修改前的文字。

// CodeConflict：待办在调用方读到之后被改过。
const CodeConflict = "conflict"

// 协调者改动的种类（project_todo_space_edits.action）。
const (
	editText   = "text"
	editDone   = "done"
	editReopen = "reopen"
)

// ConflictError 表示修订号不符，没有写入；Todo 是当前的内容。
type ConflictError struct{ Todo apigen.ProjectTodo }

func (e *ConflictError) Error() string { return CodeConflict + ": the todo changed since it was read" }

// SpaceEdit 是协调者对一条待办的一次改动。
type SpaceEdit struct {
	// ThreadID 是协调对话。
	ThreadID string
	// Base 是调用方读到的修订号，与当前的不符 → ConflictError。
	Base int64
	// Text 非 nil 时改文字；Done 非 nil 时完成或重新打开。
	Text *string
	Done *bool
	// Commit 是完成时附上的提交（可空）；Basis 是协调者写的依据。
	Commit, Basis string
	// Redact 遮住凭据，用于改动记录；原文里有它要遮的内容时不许改文字：协调者看不到那部分，整体改写会把它丢掉。
	Redact func(string) string
}

var idRe = regexp.MustCompile(`^ptd_[0-9A-Z]{26}$`)

// ValidID 报告 id 是否是待办 id 的格式（不查是否存在）。
func ValidID(id string) bool { return idRe.MatchString(id) }

// SpaceEditors 返回改动过该项目待办的全部 Space 协调对话。
func (s *Service) SpaceEditors(ctx context.Context, projectID string) ([]string, error) {
	return s.st.Q.ListProjectTodoSpaceEditors(ctx, projectID)
}

// Get 读一条待办；不存在或不属于该项目 → not_found。
func (s *Service) Get(ctx context.Context, projectID, id string) (apigen.ProjectTodo, error) {
	cur, err := getTodo(ctx, s.st.Q, projectID, id)
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	return toAPI(cur), nil
}

// EditBySpace 执行一次协调者的改动，修订号、当前状态与写入在同一事务里核对。
func (s *Service) EditBySpace(ctx context.Context, projectID, id string, in SpaceEdit) (apigen.ProjectTodo, error) {
	var text string
	if in.Text != nil {
		t, err := cleanText(*in.Text)
		if err != nil {
			return apigen.ProjectTodo{}, err
		}
		text = t
	}
	hash, err := cleanCommit(in.Commit)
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
		if cur.Revision != in.Base {
			return &ConflictError{Todo: toAPI(cur)}
		}
		up := updateOf(cur, now)
		record := func(action string, before, after *string) error {
			return q.InsertProjectTodoSpaceEdit(ctx, db.InsertProjectTodoSpaceEditParams{TodoID: id, ThreadID: in.ThreadID, At: now,
				Action: action, BeforeText: before, AfterText: after, Basis: in.Redact(in.Basis)})
		}
		changed := false
		if in.Text != nil && text != cur.Text {
			before := in.Redact(cur.Text)
			if before != cur.Text {
				return errf(CodeForbidden, "this todo contains a protected value you cannot see, and rewriting it would lose that value; ask the owner to edit it")
			}
			after := in.Redact(text)
			if err := record(editText, &before, &after); err != nil {
				return err
			}
			up.Text, up.SpaceEditedAt, changed = text, &now, true
		}
		if in.Done != nil {
			switch {
			case *in.Done && cur.DoneAt != nil:
				return errf(CodeInvalid, "todo is already done")
			case !*in.Done && cur.DoneAt == nil:
				return errf(CodeInvalid, "todo is not done")
			case *in.Done:
				up.DoneAt, up.DoneThreadID, up.DoneCommit, up.DoneSpace = &now, &in.ThreadID, hash, 1
				err = record(editDone, nil, nil)
			default:
				if err := reopen(ctx, q, &up); err != nil {
					return err
				}
				err = record(editReopen, nil, nil)
			}
			if err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return errf(CodeInvalid, "nothing to change")
		}
		editedBy(&up, apigen.ProjectTodoEditorSpace, in.ThreadID, now)
		if _, err := q.UpdateProjectTodo(ctx, up); err != nil {
			return err
		}
		row, err = getTodo(ctx, q, projectID, id)
		return err
	})
	if err != nil {
		return apigen.ProjectTodo{}, err
	}
	s.Notify(projectID)
	return toAPI(row), nil
}

// SpaceEdits 返回协调者对一条待办的全部改动，旧的在前；待办不存在 → not_found。
func (s *Service) SpaceEdits(ctx context.Context, projectID, id string) ([]apigen.ProjectTodoSpaceEdit, error) {
	if _, err := getTodo(ctx, s.st.Q, projectID, id); err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListProjectTodoSpaceEdits(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ProjectTodoSpaceEdit, 0, len(rows))
	for _, r := range rows {
		e := apigen.ProjectTodoSpaceEdit{ThreadID: r.ThreadID, At: r.At, Action: apigen.ProjectTodoSpaceEditAction(r.Action),
			BeforeText: r.BeforeText, AfterText: r.AfterText}
		if r.Basis != "" {
			e.Basis = &r.Basis
		}
		out = append(out, e)
	}
	return out, nil
}

func getTodo(ctx context.Context, q *db.Queries, projectID, id string) (db.ProjectTodo, error) {
	row, err := q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: projectID})
	if errors.Is(err, sql.ErrNoRows) {
		return row, errf(CodeNotFound, "todo not found")
	}
	return row, err
}

// updateOf 是保持 cur 不变的写回参数，调用方再改要动的字段。
func updateOf(cur db.ProjectTodo, now int64) db.UpdateProjectTodoParams {
	return db.UpdateProjectTodoParams{ID: cur.ID, ProjectID: cur.ProjectID, Text: cur.Text, Position: cur.Position, DoneAt: cur.DoneAt,
		ThreadID: cur.ThreadID, DoneThreadID: cur.DoneThreadID, DoneCommit: cur.DoneCommit, DoneSpace: cur.DoneSpace,
		EditedBy: cur.EditedBy, EditedThreadID: cur.EditedThreadID, EditedAt: cur.EditedAt, SpaceEditedAt: cur.SpaceEditedAt, UpdatedAt: now}
}

// editedBy 记下最后改文字、完成或重新打开它的一方；threadID 可空。
func editedBy(up *db.UpdateProjectTodoParams, by apigen.ProjectTodoEditor, threadID string, now int64) {
	who := string(by)
	up.EditedBy, up.EditedAt, up.EditedThreadID = &who, &now, nil
	if threadID != "" {
		up.EditedThreadID = &threadID
	}
}

// reopen 把已完成的待办改回未完成：排到未完成的末尾，勾选时留下的线程与提交一并清掉。
func reopen(ctx context.Context, q *db.Queries, up *db.UpdateProjectTodoParams) error {
	pos, err := q.MaxProjectTodoPosition(ctx, up.ProjectID)
	if err != nil {
		return err
	}
	up.DoneAt, up.Position, up.DoneThreadID, up.DoneCommit, up.DoneSpace = nil, pos+1, nil, nil, 0
	return nil
}
