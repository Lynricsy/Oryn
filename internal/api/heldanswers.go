package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/fault"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 尚未送出的回答连列表也只对主人本人的网页会话和设备开放。
func (s *Server) heldAnswerSvc(w http.ResponseWriter, r *http.Request) (*threads.Service, bool) {
	if !requireOwnerClient(w, r) {
		return nil, false
	}
	return s.threadsSvc(w)
}

// ListHeldAnswers 列出待送的回答与最近的结局，不含答案内容。
func (s *Server) ListHeldAnswers(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.heldAnswerSvc(w, r)
	if !ok {
		return
	}
	answers, err := svc.ListHeldAnswers(r.Context())
	if err != nil {
		writeHeldAnswerErr(w, err)
		return
	}
	if answers == nil {
		answers = []apigen.HeldAnswer{}
	}
	WriteJSON(w, http.StatusOK, apigen.HeldAnswerList{Answers: answers})
}

// HoldAnswer 暂存一次作答，重试时返回同一把 key 对应的记录。
func (s *Server) HoldAnswer(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.heldAnswerSvc(w, r)
	if !ok {
		return
	}
	// 解码错误可能含有用户写的字段名或值；不回显、不记录。作答内容由服务在幂等查询后校验。
	var req apigen.HoldAnswerRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if dec.Decode(&req) != nil || req.Key == "" || dec.Decode(new(struct{})) != io.EOF {
		WriteError(w, http.StatusBadRequest, "invalid_request", "暂存回答的请求格式不正确")
		return
	}
	answer, err := svc.HoldAnswer(r.Context(), req)
	if err != nil {
		writeHeldAnswerErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, answer)
}

// UndoHeldAnswer 返回操作后的实际状态；已经开始送出的回答也返回 200。
func (s *Server) UndoHeldAnswer(w http.ResponseWriter, r *http.Request, id apigen.HeldAnswerIDPath) {
	svc, ok := s.heldAnswerSvc(w, r)
	if !ok {
		return
	}
	answer, err := svc.UndoHeldAnswer(r.Context(), id)
	if err != nil {
		writeHeldAnswerErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, answer)
}

// writeHeldAnswerErr 保留直接作答的错误码，不透传可能带答案的 Message、Body 或底层错误。
func writeHeldAnswerErr(w http.ResponseWriter, err error) {
	var te *threads.Error
	var ce *coord.Error
	var ne *notify.Error
	var status int
	var code string
	switch {
	case errors.As(err, &te):
		status, code = threadErrStatus[te.Code], te.Code
	case errors.As(err, &ce):
		status, code = coordErrStatus[ce.Code], ce.Code
	case errors.As(err, &ne):
		status, code = ne.Status, ne.Code
	default:
		status, code, msg := fault.Public(err)
		slog.Error("api: 暂存回答请求失败", "code", code)
		if code == fault.CodeBusy {
			w.Header().Set("Retry-After", "1")
		}
		WriteError(w, status, code, msg)
		return
	}
	switch code {
	case "not_answerable", "not_undoable":
		WriteError(w, http.StatusUnprocessableEntity, "not_undoable", "这条回答不能暂存，请直接作答")
		return
	case "answer_held", "input_expired", "input_resolved":
		status = http.StatusConflict
	}
	if status == 0 {
		status = http.StatusBadRequest
	}
	WriteError(w, status, code, "暂存回答请求失败")
}
