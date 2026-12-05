package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 演示模式（M47）：主人在 Bot 的屏上亲手演示并录制。只有主人能用（apipolicy 对 Bot deny）。

// StartBotComputerDemo 对应 `POST bots/{id}/computer/demo/start`：代主人接管 Bot 的屏并开始演示录制。
func (s *Server) StartBotComputerDemo(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.StartComputerDemo(r.Context(), id)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// StopBotComputerDemo 对应 `POST bots/{id}/computer/demo/stop`：结束演示录制、交还控制，视频存进文件库（`discard` 时丢弃）。
// 请求体可省略。
func (s *Server) StopBotComputerDemo(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.BotComputerDemoStopInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是有效 JSON: "+err.Error())
		return
	}
	out, err := svc.StopComputerDemo(r.Context(), id, in.Discard != nil && *in.Discard)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
