package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ShareDeps 是公开分享与文件发布领域的依赖（M5 步骤 2）。
type ShareDeps struct {
	Service *share.Service
}

func (s *Server) shareSvc(w http.ResponseWriter) (*share.Service, bool) {
	if s.Shares == nil || s.Shares.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "share service not configured")
		return nil, false
	}
	return s.Shares.Service, true
}

// writeThreadShareErr 写出分享服务的错误：*share.Error 按其状态码，附件服务的错误按附件领域的映射。
func writeThreadShareErr(w http.ResponseWriter, err error) {
	var conflict *share.ExportConflict
	if errors.As(err, &conflict) {
		WriteJSON(w, http.StatusConflict, conflict)
		return
	}
	var scanErr *share.ScanError
	if errors.As(err, &scanErr) {
		WriteJSON(w, http.StatusConflict, apigen.ShareScanConflict{
			Code: apigen.ShareScanConflictCodeSecretsFound, Message: "transcript contains secret-like strings", Scan: scanErr.Scan, AckToken: &scanErr.Token,
		})
		return
	}
	var se *share.Error
	if errors.As(err, &se) {
		if se.Status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "5")
		}
		WriteError(w, se.Status, se.Code, se.Message)
		return
	}
	var ae *attachments.Error
	if errors.As(err, &ae) {
		writeAttachErr(w, err)
		return
	}
	slog.Error("api: 分享请求失败", "err", err)
	WriteError(w, http.StatusInternalServerError, "internal", "internal error")
}

// ListThreadShares 对应 `GET threads/{id}/shares`。
func (s *Server) ListThreadShares(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), id)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadShareList{Shares: list})
}

// GetShareProtection 对应 `GET shares/{id}/protection`。
func (s *Server) GetShareProtection(w http.ResponseWriter, r *http.Request, id apigen.ShareIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	rep, err := svc.Protection(r.Context(), id)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

// CreateThreadShare 对应 `POST threads/{id}/shares`：密钥默认遮住；选了按原文公开且有值还没给主人看过 → 409 ShareScanConflict。
func (s *Server) CreateThreadShare(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	var req apigen.CreateThreadShareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxShareBody)).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid", "invalid request body: "+err.Error())
		return
	}
	if t, err := s.Store.Q.GetThread(r.Context(), id); err == nil && t.Kind != threads.KindWork {
		WriteError(w, http.StatusBadRequest, threads.CodeCoordinatorRestricted, "coordinator conversations cannot be shared")
		return
	}
	sh, err := svc.Create(r.Context(), id, share.CreateParams{Mode: req.Mode, Reveal: req.Reveal != nil && *req.Reveal, AckToken: req.AckToken})
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, sh)
}

// maxShareBody 放得下列满 200 项命中的确认令牌。
const maxShareBody = 256 << 10

// RevealShare 对应 `POST shares/{id}/reveal`：主人看过清单后，让已有的分享按原文公开这些密钥。
func (s *Server) RevealShare(w http.ResponseWriter, r *http.Request, id apigen.ShareIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	var req apigen.RevealShareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxShareBody)).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid", "invalid request body: "+err.Error())
		return
	}
	sh, err := svc.Reveal(r.Context(), id, req.AckToken)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, sh)
}

// RemaskShare 对应 `DELETE shares/{id}/reveal`：改回遮住全部密钥。
func (s *Server) RemaskShare(w http.ResponseWriter, r *http.Request, id apigen.ShareIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	sh, err := svc.Remask(r.Context(), id)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, sh)
}

// ListShares 对应 `GET shares`。
func (s *Server) ListShares(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	ov, err := svc.Overview(r.Context())
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, ov)
}

// RevokeShare 对应 `DELETE shares/{id}`。
func (s *Server) RevokeShare(w http.ResponseWriter, r *http.Request, id apigen.ShareIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	if err := svc.Revoke(r.Context(), id); err != nil {
		writeThreadShareErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PublishAttachment 对应 `POST attachments/{id}/publish`（幂等）。
func (s *Server) PublishAttachment(w http.ResponseWriter, r *http.Request, id apigen.AttachmentIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	pf, err := svc.Publish(r.Context(), id)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, pf)
}

// PublishOrbFile 对应 `POST orbs/{id}/fs/publish`：把 orb 文件此刻的副本存为附件并发布。
func (s *Server) PublishOrbFile(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	var req apigen.PublishOrbFileRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid", "invalid request body: "+err.Error())
		return
	}
	pf, err := svc.PublishOrbFile(r.Context(), id, req.ThreadID, req.Path)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, pf)
}

// RevokePublishedFile 对应 `DELETE published-files/{id}`。
func (s *Server) RevokePublishedFile(w http.ResponseWriter, r *http.Request, id apigen.PublishedFileIDPath) {
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	if err := svc.Unpublish(r.Context(), id); err != nil {
		writeThreadShareErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 匿名（/api/v1/public/，免鉴权；全部响应 noindex + no-store，未命中一律 404 not_found） ----

func setPublicNoIndex(w http.ResponseWriter) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "no-store")
}

// GetPublicShare 对应 `GET public/shares/{slug}`。
func (s *Server) GetPublicShare(w http.ResponseWriter, r *http.Request, slug apigen.ShareSlugPath) {
	setPublicNoIndex(w)
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	ps, err := svc.PublicShare(r.Context(), slug)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, ps)
}

// GetPublicShareIdentity 对应 `GET public/shares/{slug}/identity`：快照 = 创建时固化的身份，实时 = 按当前设置现算；
// 只含这段对话里用到且设了头像的 role。
func (s *Server) GetPublicShareIdentity(w http.ResponseWriter, r *http.Request, slug apigen.ShareSlugPath) {
	setPublicNoIndex(w)
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	id, err := svc.PublicIdentity(r.Context(), slug)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, id)
}

// ListPublicShareEntries 对应 `GET public/shares/{slug}/entries?after=&limit=`。
func (s *Server) ListPublicShareEntries(w http.ResponseWriter, r *http.Request, slug apigen.ShareSlugPath, params apigen.ListPublicShareEntriesParams) {
	setPublicNoIndex(w)
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	var after int64
	if params.After != nil {
		after = *params.After
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	page, err := svc.PublicEntries(r.Context(), slug, after, limit)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	defer page.Release() // 写完响应才归还分享读取预算
	WriteJSON(w, http.StatusOK, page)
}

// GetPublicShareBlob 对应 `GET public/shares/{slug}/blobs/{sha256}`：只放行范围内公开条目引用的图片与登记的快照。
// 与 `/f` 同一白名单（F7）：安全栅格图片按原类型内联，快照登记为视频、音频的按登记类型内联（M51，见 blobInline），
// 其余（类型由内容探测，可能是 text/html）一律附件下载。
func (s *Server) GetPublicShareBlob(w http.ResponseWriter, r *http.Request, slug apigen.ShareSlugPath, sha256 apigen.Sha256) {
	setPublicNoIndex(w)
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	b, f, err := svc.PublicBlob(r.Context(), slug, sha256)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	defer f.Close()
	h := w.Header()
	setBlobDisposition(h, s.blobInline(r.Context(), b))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, r, "", time.UnixMilli(b.CreatedAt), f)
}
