package coord

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/todos"
)

const opClearTodos = "clearDoneProjectTodos"

type clearTodoArgs struct {
	ProjectID string   `json:"id"`
	IDs       []string `json:"ids,omitempty"`
}

// pinClearTodos 用同一批行生成预览和执行范围。调用方指定的范围只能缩小，不能变成清空全部。
func (s *Service) pinClearTodos(ctx context.Context, args json.RawMessage) (json.RawMessage, *cardEffect, error) {
	var a clearTodoArgs
	if json.Unmarshal(args, &a) != nil || len(a.IDs) > todos.MaxPerProject {
		return nil, nil, errf(CodeInvalid, "expected a project id and at most %d to-do IDs", todos.MaxPerProject)
	}
	var selected map[string]bool
	if a.IDs != nil {
		selected = make(map[string]bool, len(a.IDs))
		for _, id := range a.IDs {
			selected[id] = true
		}
		a.IDs = nil
	}
	rows, err := s.st.Q.ListProjectTodos(ctx, a.ProjectID)
	if err != nil {
		// 仍能出卡，但不能把一次查询失败变成批准时的全量删除。
		raw, e := json.Marshal(a)
		return raw, nil, e
	}
	effect := &cardEffect{Unit: "todo"}
	for _, row := range rows {
		if row.DoneAt != nil && (selected == nil || selected[row.ID]) {
			a.IDs = append(a.IDs, row.ID)
			effect.add(row.Text)
		}
	}
	raw, err := json.Marshal(a)
	return raw, effect, err
}

// remainingTodos 只数确认时固定的集合。旧卡没有编号，不能把它当成空集合。
func (s *Service) remainingTodos(ctx context.Context, p confirmParams) *int {
	if p.Card == nil || p.Card.Op != opClearTodos {
		return nil
	}
	var call apiConfirmArgs
	var a clearTodoArgs
	if json.Unmarshal(p.Args, &call) != nil || json.Unmarshal(call.Args, &a) != nil || len(a.IDs) == 0 {
		return nil
	}
	n, err := s.st.Q.CountDoneProjectTodosByIDs(ctx, db.CountDoneProjectTodosByIDsParams{ProjectID: a.ProjectID, Ids: a.IDs})
	if err != nil {
		slog.Warn("coord: 统计确认卡剩余待办失败", "err", err)
		return nil
	}
	return new(int(n))
}

// ProjectTodosChanged 在待办事务提交后调用；不重新挂卡，避免重复通知。
func (s *Service) ProjectTodosChanged(projectID string) {
	ctx := context.Background()
	target := opClearTodos + " " + strings.ReplaceAll(apiRoutes()[opClearTodos].Path, "{id}", projectID)
	rows, err := s.st.Q.ListPendingAPIConfirmationsForTarget(ctx, target)
	if err != nil {
		slog.Warn("coord: 查询待办清理确认卡失败", "err", err)
		return
	}
	for _, row := range rows {
		var p confirmParams
		if json.Unmarshal([]byte(row.Params), &p) == nil {
			s.expireEmptyClear(ctx, row, p)
		}
	}
	if len(rows) != 0 {
		s.attentionChanged()
	}
}

func (s *Service) expireEmptyClear(ctx context.Context, row db.AssistantConfirmation, p confirmParams) bool {
	if n := s.remainingTodos(ctx, p); n != nil && *n == 0 {
		s.expireWithReason(ctx, row, apigen.ResolutionNothingLeft)
		return true
	}
	return false
}
