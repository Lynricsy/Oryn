package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots/importer"
)

// Bot 模板与导入导出（M47）：主人粘贴或上传 `oryn.bot` v1 包，预览后按选择导入；按 Bot 导出同格式 JSON；内置模板与给旧助手的
// 导出提示词。只有主人能用（助手经 oryn 调用一律拒绝，见 coord 的 apiPolicy）。

// maxImportBody 是导入请求体的上限：包本身 ≤2 MiB，另给选择留余量。
const maxImportBody = importer.MaxPackageBytes + 256<<10

// importerSvc 取导入服务；未启用时已写出 501。
func (s *Server) importerSvc(w http.ResponseWriter) (*importer.Service, bool) {
	if s.Bots == nil || s.Bots.Import == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Bot 导入服务未启用")
		return nil, false
	}
	return s.Bots.Import, true
}

// readImportBody 读出请求体（上限 limit）；超出写 413，读失败写 400。
func readImportBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "Bot 包超过 2 MiB")
		} else {
			WriteError(w, http.StatusBadRequest, "invalid_request", "读取请求体失败: "+err.Error())
		}
		return nil, false
	}
	return raw, true
}

// writeImportErr 把导入的错误映射为对应的状态与错误码，其余同 writeBotErr。
func writeImportErr(w http.ResponseWriter, r *http.Request, err error) {
	var ie *importer.Error
	if errors.As(err, &ie) {
		WriteError(w, ie.Status, ie.Code, ie.Message)
		return
	}
	writeBotErr(w, r, err)
}

// PreviewBotImport 对应 `POST bots/import/preview`：请求体就是包，只归一化与判断去向，不写库。
func (s *Server) PreviewBotImport(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.importerSvc(w)
	if !ok {
		return
	}
	raw, ok := readImportBody(w, r, importer.MaxPackageBytes+1)
	if !ok {
		return
	}
	out, err := svc.Preview(r.Context(), raw)
	if err != nil {
		writeImportErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ImportBots 对应 `POST bots/import {package, selection}`：包在服务端重新归一化后按选择写入，返回导入报告。
func (s *Server) ImportBots(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.importerSvc(w)
	if !ok {
		return
	}
	raw, ok := readImportBody(w, r, maxImportBody)
	if !ok {
		return
	}
	var req struct {
		Package   json.RawMessage           `json:"package"`
		Selection apigen.BotImportSelection `json:"selection"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是有效 JSON: "+err.Error())
		return
	}
	if len(req.Package) == 0 || req.Selection.Bots == nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "需要 package 与 selection.bots")
		return
	}
	out, err := svc.Import(r.Context(), req.Package, req.Selection)
	if err != nil {
		writeImportErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ExportBot 对应 `GET bots/{id}/export?memory=`。
func (s *Server) ExportBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, params apigen.ExportBotParams) {
	svc, ok := s.importerSvc(w)
	if !ok {
		return
	}
	withMemory := params.Memory != nil && *params.Memory == apigen.ExportBotMemoryOn
	out, err := svc.Export(r.Context(), id, withMemory)
	if err != nil {
		writeImportErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListBotTemplates 对应 `GET bots/templates`。
func (s *Server) ListBotTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := importer.Templates()
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.BotTemplateList{Templates: list})
}

// GetBotImportPrompt 对应 `GET bots/import/prompt?lang=`：缺省中文。
func (s *Server) GetBotImportPrompt(w http.ResponseWriter, r *http.Request, params apigen.GetBotImportPromptParams) {
	lang := apigen.BotImportPromptZh
	if params.Lang != nil && *params.Lang == apigen.BotImportPromptLangParamEn {
		lang = apigen.BotImportPromptEn
	}
	WriteJSON(w, http.StatusOK, apigen.BotImportPrompt{Lang: lang, Text: importer.Prompt(string(lang))})
}
