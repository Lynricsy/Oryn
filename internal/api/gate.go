package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 守门人的设置、工具表、审查记录与统计（M42 S6）。只有主人能用：对助手的 oryn 工具全部关闭（apipolicy opDeny）。

// GetAssistantGate 对应 `GET assistant/gate`。
func (s *Server) GetAssistantGate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.GateSettings(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutAssistantGate 对应 `PUT assistant/gate`：整体替换，不合法 → 400 invalid_request（消息以字段路径开头）；
// 写入后广播 assistant.gate.changed。
func (s *Server) PutAssistantGate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.AssistantGateSettings
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.PutGateSettings(r.Context(), in)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PatchAssistantGate 对应 `PATCH assistant/gate`：只改出现的字段（列表整个替换），校验与广播同 PUT。
func (s *Server) PatchAssistantGate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	edit, ok := decodeSettingsPatch[apigen.AssistantGateSettings](w, r)
	if !ok {
		return
	}
	out, err := svc.EditGateSettings(r.Context(), edit)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListAssistantGateTools 对应 `GET assistant/gate/tools`：各 MCP 服务器的工具、当前覆盖与判定预览。
func (s *Server) ListAssistantGateTools(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.GateTools(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListAssistantGateReviews 对应 `GET assistant/gate/reviews`：从新到旧分页，可按面、结果与对话筛选。
func (s *Server) ListAssistantGateReviews(w http.ResponseWriter, r *http.Request, params apigen.ListAssistantGateReviewsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.GateReviews(r.Context(), params)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetAssistantGateStats 对应 `GET assistant/gate/stats`：近 7 天的统计与按天分桶。
func (s *Server) GetAssistantGateStats(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.GateStats(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
