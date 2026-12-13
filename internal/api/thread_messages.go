package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// messageKeyPattern 是 postThreadMessage 的幂等键格式（同 WS cmd 的 key）。
var messageKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// PostThreadMessage 对应 `POST threads/{id}/messages`（M52）：主人身份向已有线程发一条消息，等同带幂等键的 WS prompt 帧
// （streamingBehavior = followUp，agent 忙时排队）。受理即回 202；同一个 key 重发只投递一次。
func (s *Server) PostThreadMessage(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var req apigen.PostThreadMessageRequest
	if !decodeThreadBody(w, r, &req) {
		return
	}
	switch {
	case strings.TrimSpace(req.Message) == "":
		WriteError(w, http.StatusBadRequest, "invalid_request", "message 不能为空")
		return
	case strings.HasPrefix(req.Message, "/"):
		// 与 omp 判定斜杠命令的规则一致（不去前导空白）：斜杠命令只在 Oryn 的输入框里执行
		WriteError(w, http.StatusBadRequest, "invalid_request", "message 不能以 / 开头")
		return
	case !messageKeyPattern.MatchString(req.Key):
		WriteError(w, http.StatusBadRequest, "invalid_request", "key 须为 8–64 个 [A-Za-z0-9_-] 字符")
		return
	}
	row, err := s.Store.Q.GetThread(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeThreadErr(w, threads.ErrNotFound)
		return
	}
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	// Command 不看归档（只有 Deliver 看），这里先拦
	if row.ArchivedAt != nil {
		WriteError(w, http.StatusConflict, "archived", "thread is archived")
		return
	}
	frame := map[string]any{"type": "prompt", "message": req.Message, "streamingBehavior": "followUp"}
	if len(req.Attachments) > 0 {
		frame["orynAttachments"] = req.Attachments
	}
	if len(req.Files) > 0 {
		frame["orynFiles"] = req.Files
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	// 应答由 agent 回给命令本身，HTTP 调用方不等它；重发时 CommandKeyed 会重放已结束的应答，回调须非空。
	// 受理过程不随客户端断开而中途放弃（绑定文件、入队要么都做完、要么同步报错），客户端结果未知时用同一个 key 重试
	if err := svc.CommandKeyed(context.WithoutCancel(r.Context()), id, req.Key, raw, func(json.RawMessage) {}); err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, apigen.ThreadMessageAccepted{ThreadID: id, Queued: true})
}
