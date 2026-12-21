package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
)

// ExportThread 只返回本次请求扫描过的文件，不创建分享或公开地址。
func (s *Server) ExportThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, p apigen.ExportThreadParams) {
	w.Header().Set("Cache-Control", "no-store")
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	if !p.Format.Valid() || (p.Mode != nil && !p.Mode.Valid()) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid export format or mode")
		return
	}
	var after int64
	if p.After != nil {
		after = *p.After
	}
	if after < 0 || (p.UntilSeq != nil && *p.UntilSeq < after) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "expected 0 <= after <= untilSeq")
		return
	}
	ack := p.AcknowledgeFindings != nil && *p.AcknowledgeFindings
	data, err := svc.Export(r.Context(), id, p.Format, after, p.UntilSeq, ack)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	media := "text/markdown; charset=utf-8"
	switch p.Format {
	case apigen.ThreadExportJSON:
		media = "application/json"
	case apigen.ThreadExportHTML:
		media = "text/html; charset=utf-8"
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Content-Disposition", attachments.Disposition(id+"."+string(p.Format)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
