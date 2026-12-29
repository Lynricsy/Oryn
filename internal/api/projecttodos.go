package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// TodosDeps 是项目待办接口的依赖。
type TodosDeps struct {
	Service *todos.Service
}

func (s *Server) todosSvc(w http.ResponseWriter) (*todos.Service, bool) {
	if s.Todos == nil || s.Todos.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "project todos not configured")
		return nil, false
	}
	return s.Todos.Service, true
}

// todoErrStatus 把待办错误码映射成 HTTP 状态。
var todoErrStatus = map[string]int{
	todos.CodeNotFound:        http.StatusNotFound,
	todos.CodeInvalid:         http.StatusBadRequest,
	todos.CodeProjectArchived: http.StatusConflict,
	todos.CodeLimit:           http.StatusConflict,
}

func writeTodoErr(w http.ResponseWriter, r *http.Request, err error) {
	var te *todos.Error
	if errors.As(err, &te) {
		status, ok := todoErrStatus[te.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		WriteError(w, status, te.Code, te.Message)
		return
	}
	writeErr(w, r, err)
}

// ListProjectTodos 对应 `GET projects/{id}/todos`。
func (s *Server) ListProjectTodos(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), id)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ProjectTodoList{Todos: list})
}

// CreateProjectTodo 对应 `POST projects/{id}/todos`；全局助手经 oryn 工具调用时记 origin = assistant。
func (s *Server) CreateProjectTodo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	var body apigen.ProjectTodoCreate
	if !decodeJSON(w, r, &body) {
		return
	}
	origin := apigen.ProjectTodoOriginOwner
	if p, ok := auth.FromContext(r.Context()); ok && p.Kind == auth.KindAssistant {
		origin = apigen.ProjectTodoOriginAssistant
	}
	todo, err := svc.Add(r.Context(), id, todos.AddInput{Text: body.Text, Origin: origin})
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, todo)
}

// ReorderProjectTodos 对应 `PUT projects/{id}/todos`。
func (s *Server) ReorderProjectTodos(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	var body apigen.ProjectTodoOrder
	if !decodeJSON(w, r, &body) {
		return
	}
	list, err := svc.Reorder(r.Context(), id, body.Ids)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ProjectTodoList{Todos: list})
}

// ClearDoneProjectTodos 对应 `DELETE projects/{id}/todos`：只删已完成的。
func (s *Server) ClearDoneProjectTodos(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ClearDoneProjectTodosParams) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	ids := params.Ids
	if len(ids) == 0 && r.URL.Query().Has("ids") {
		ids = []string{}
	}
	list, err := svc.ClearDone(r.Context(), id, ids)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ProjectTodoList{Todos: list})
}

// ListProjectTodoSpaceEdits 对应 `GET projects/{id}/todos/{todoId}/space-edits`。
func (s *Server) ListProjectTodoSpaceEdits(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, todoID apigen.ProjectTodoIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	edits, err := svc.SpaceEdits(r.Context(), id, todoID)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ProjectTodoSpaceEditList{Edits: edits})
}

// UpdateProjectTodo 对应 `PATCH projects/{id}/todos/{todoId}`；全局助手经 oryn 工具调用时最后修改者记 assistant。
func (s *Server) UpdateProjectTodo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, todoID apigen.ProjectTodoIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	var body apigen.ProjectTodoPatch
	if !decodeJSON(w, r, &body) {
		return
	}
	by := apigen.ProjectTodoEditorOwner
	if p, ok := auth.FromContext(r.Context()); ok && p.Kind == auth.KindAssistant {
		by = apigen.ProjectTodoEditorAssistant
	}
	todo, err := svc.Patch(r.Context(), id, todoID, body, by)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, todo)
}

// DeleteProjectTodo 对应 `DELETE projects/{id}/todos/{todoId}`。
func (s *Server) DeleteProjectTodo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, todoID apigen.ProjectTodoIDPath) {
	svc, ok := s.todosSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id, todoID); err != nil {
		writeTodoErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
