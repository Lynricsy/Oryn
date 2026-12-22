package coord

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// Todos 是项目待办服务（*todos.Service 实现；orb 内 oryn todo 与 Space 协调者的待办工具用）。
type Todos interface {
	List(ctx context.Context, projectID string) ([]apigen.ProjectTodo, error)
	Add(ctx context.Context, projectID string, in todos.AddInput) (apigen.ProjectTodo, error)
	EditOwn(ctx context.Context, projectID, threadID, id, text string) (apigen.ProjectTodo, error)
	RemoveOwn(ctx context.Context, projectID, threadID, id string) error
	Complete(ctx context.Context, projectID, threadID, id, commit string) (apigen.ProjectTodo, error)
	Get(ctx context.Context, projectID, id string) (apigen.ProjectTodo, error)
	SpaceEditors(ctx context.Context, projectID string) ([]string, error)
	EditBySpace(ctx context.Context, projectID, id string, in todos.SpaceEdit) (apigen.ProjectTodo, error)
}

// SetTodos 设置项目待办服务；须在服务对外可用之前调用。未设置时 orb 内 todo.* 回 coordinator_unavailable。
func (s *Service) SetTodos(t Todos) { s.todos = t }

// todoCaller 是 todo.* 共用的前置检查：调用方线程属于本 orb、orb 不是全自动入口建立的（待办之后会被主人当提示词派发，
// 不可信输入不能写进去）、线程属于某个项目、待办服务可用。
func (s *Service) todoCaller(ctx context.Context, orbID, threadID string) (db.Thread, error) {
	c, err := s.caller(ctx, orbID, threadID)
	if err != nil {
		return db.Thread{}, err
	}
	auto, err := s.automationThread(ctx, c)
	if err != nil {
		return db.Thread{}, err
	}
	if auto {
		return db.Thread{}, ctlErr(CodeForbidden, "threads started by automation cannot use project todos")
	}
	if c.ProjectID == nil {
		return db.Thread{}, ctlErr(CodeInvalid, "this thread has no project")
	}
	if s.todos == nil {
		return db.Thread{}, ctlErr(CodeCoordinatorUnavailable, "project todos are not available")
	}
	return c, nil
}

// todoCtlErr 把待办服务的错误转成 ctl 错误（保留错误码）。
func todoCtlErr(err error) error {
	var te *todos.Error
	if errors.As(err, &te) {
		return ctlErr(te.Code, te.Message)
	}
	return asCtlErr(err)
}

// onTodoList 列出调用方线程所属项目的全部待办（含已完成）。只读：不限速、不审计。
func (s *Service) onTodoList(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlTodoListParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.todoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	list, err := s.todos.List(ctx, *c.ProjectID)
	if err != nil {
		return nil, todoCtlErr(err)
	}
	return apigen.LinkCtlTodoListResult{Todos: list}, nil
}

// onTodoAdd 给调用方线程所属项目加一条待办（origin = agent），限速并记审计。
func (s *Service) onTodoAdd(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlTodoAddParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.todoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionAddTodo), c.ID, "", p.Text, err)
	}()
	if !s.lim.allow(c.ID+"|todo_add", s.cfg.Now(), todoAddRules) {
		return nil, ctlErr(CodeRateLimited, "project todos are limited to 10 per 10 minutes and 40 per 24 hours per thread")
	}
	todo, aerr := s.todos.Add(ctx, *c.ProjectID, todos.AddInput{Text: p.Text, Origin: apigen.ProjectTodoOriginAgent, SourceThreadID: c.ID})
	if aerr != nil {
		return nil, todoCtlErr(aerr)
	}
	return apigen.LinkCtlTodoAddResult{Todo: todo}, nil
}

// onTodoEdit 改调用方线程自己登记的一条待办（能改哪些由待办服务把关），与 todo.remove 合计限速并记审计。
func (s *Service) onTodoEdit(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlTodoEditParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.todoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionEditTodo), c.ID, "", p.TodoID+" "+p.Text, err)
	}()
	if !s.lim.allow(c.ID+"|todo_fix", s.cfg.Now(), todoFixRules) {
		return nil, ctlErr(CodeRateLimited, "editing or removing project todos is limited to 10 per 10 minutes and 40 per 24 hours per thread")
	}
	todo, eerr := s.todos.EditOwn(ctx, *c.ProjectID, c.ID, p.TodoID, p.Text)
	if eerr != nil {
		return nil, todoCtlErr(eerr)
	}
	return apigen.LinkCtlTodoEditResult{Todo: todo}, nil
}

// onTodoRemove 撤回调用方线程自己登记的一条待办（能撤哪些由待办服务把关），与 todo.edit 合计限速并记审计。
func (s *Service) onTodoRemove(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlTodoRemoveParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.todoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionRemoveTodo), c.ID, "", p.TodoID, err)
	}()
	if !s.lim.allow(c.ID+"|todo_fix", s.cfg.Now(), todoFixRules) {
		return nil, ctlErr(CodeRateLimited, "editing or removing project todos is limited to 10 per 10 minutes and 40 per 24 hours per thread")
	}
	if rerr := s.todos.RemoveOwn(ctx, *c.ProjectID, c.ID, p.TodoID); rerr != nil {
		return nil, todoCtlErr(rerr)
	}
	return apigen.LinkCtlOkResult{Ok: true}, nil
}

// onTodoDone 勾选调用方线程所属项目里的一条未完成待办（谁登记的都可以，可附提交哈希），单独限速并记审计。
func (s *Service) onTodoDone(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlTodoDoneParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.todoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	commit := ""
	if p.Commit != nil {
		commit = *p.Commit
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionDoneTodo), c.ID, "", strings.TrimSpace(p.TodoID+" "+commit), err)
	}()
	if !s.lim.allow(c.ID+"|todo_done", s.cfg.Now(), todoDoneRules) {
		return nil, ctlErr(CodeRateLimited, "completing project todos is limited to 30 per 10 minutes and 100 per 24 hours per thread")
	}
	todo, derr := s.todos.Complete(ctx, *c.ProjectID, c.ID, p.TodoID, commit)
	if derr != nil {
		return nil, todoCtlErr(derr)
	}
	return apigen.LinkCtlTodoDoneResult{Todo: todo}, nil
}
