package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// AttachmentsDeps 是消息附件领域的依赖（M3 计划 5.2）。
type AttachmentsDeps struct {
	Service *attachments.Service
}

// attachErrStatus 把附件服务的错误码映射为 HTTP 状态。
var attachErrStatus = map[string]int{
	attachments.CodeNotFound:        http.StatusNotFound,
	attachments.CodeThreadNotFound:  http.StatusNotFound,
	attachments.CodeAttachNotFound:  http.StatusNotFound,
	attachments.CodeTooLarge:        http.StatusRequestEntityTooLarge,
	attachments.CodeInvalid:         http.StatusBadRequest,
	attachments.CodeOrbNotReady:     http.StatusConflict,
	attachments.CodeOrbdOutdated:    http.StatusConflict,
	attachments.CodeOrbGone:         http.StatusGone,
	attachments.CodeOrbdUnreachable: http.StatusBadGateway,
}

func writeAttachErr(w http.ResponseWriter, err error) {
	var ae *attachments.Error
	if errors.As(err, &ae) {
		status, ok := attachErrStatus[ae.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		if ae.Code == attachments.CodeNotFound || ae.Code == attachments.CodeThreadNotFound {
			WriteError(w, status, "not_found", ae.Message)
			return
		}
		WriteError(w, status, ae.Code, ae.Message)
		return
	}
	writeInternalErr(w, "附件请求失败", err)
}

func (s *Server) attachmentsSvc(w http.ResponseWriter) (*attachments.Service, bool) {
	if s.Attachments == nil || s.Attachments.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "attachments service not configured")
		return nil, false
	}
	return s.Attachments.Service, true
}

// fillPublicURLs 为已发布的附件填 publicUrl（分享服务未装配或查询失败时省略；AP1-15 直接传已有名称避免 N+1 查表）。
func (s *Server) fillPublicURLs(ctx context.Context, list []*apigen.Attachment) {
	if s.Shares == nil || s.Shares.Service == nil || len(list) == 0 {
		return
	}
	names := make(map[string]string, len(list))
	for _, a := range list {
		names[a.ID] = a.Name
	}
	urls, err := s.Shares.Service.PublicURLsByNames(ctx, names)
	if err != nil {
		slog.Warn("api: 读取附件公开 URL 失败", "err", err)
		return
	}
	for _, a := range list {
		if u, ok := urls[a.ID]; ok {
			a.PublicURL = &u
		}
	}
}

func attachmentAPI(a db.Attachment) apigen.Attachment {
	return apigen.Attachment{ID: a.ID, ThreadID: a.ThreadID, Name: a.Name, Mime: a.Mime, Size: a.Size, Sha256: a.Sha256, CreatedAt: a.CreatedAt}
}

// uploadItemKey 取上传参数里的草稿附件条目 key（没有时为空）；格式不对时写出 400。
func uploadItemKey(w http.ResponseWriter, key *string) (string, bool) {
	if key == nil {
		return "", true
	}
	if !threads.ValidItemKey(*key) {
		WriteError(w, http.StatusBadRequest, attachments.CodeInvalid, "itemKey must be a draft item key")
		return "", false
	}
	return *key, true
}

// UploadAttachment 对应 `POST attachments?name=&threadId=`：请求体为原始字节（上限 attachments.max_mb）。
func (s *Server) UploadAttachment(w http.ResponseWriter, r *http.Request, params apigen.UploadAttachmentParams) {
	svc, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	if r.ContentLength > svc.MaxBytes() {
		WriteError(w, http.StatusRequestEntityTooLarge, attachments.CodeTooLarge, fmt.Sprintf("attachment exceeds %d bytes", svc.MaxBytes()))
		return
	}
	var threadID string
	if params.ThreadID != nil {
		threadID = *params.ThreadID
	}
	itemKey, ok := uploadItemKey(w, params.ItemKey)
	if !ok {
		return
	}
	a, err := svc.UploadItem(r.Context(), params.Name, threadID, itemKey, http.MaxBytesReader(w, r.Body, svc.MaxBytes()))
	if err != nil {
		writeAttachErr(w, err)
		return
	}
	out := attachmentAPI(a)
	s.fillPublicURLs(r.Context(), []*apigen.Attachment{&out})
	WriteJSON(w, http.StatusCreated, out)
}

// GetAttachmentLimits 对应 `GET attachments/limits`：客户端上传前预检用的上限。
func (s *Server) GetAttachmentLimits(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AttachmentLimits{MaxBytes: svc.MaxBytes()})
}

// ListThreadAttachments 对应 `GET threads/{id}/attachments`。
func (s *Server) ListThreadAttachments(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), id)
	if err != nil {
		writeAttachErr(w, err)
		return
	}
	inForks, err := svc.InForks(r.Context(), id)
	if err != nil {
		writeAttachErr(w, err)
		return
	}
	out := apigen.AttachmentList{Attachments: make([]apigen.Attachment, 0, len(list))}
	for _, a := range list {
		item := attachmentAPI(a)
		if slices.Contains(inForks, a.ID) {
			item.InForks = new(true)
		}
		out.Attachments = append(out.Attachments, item)
	}
	ptrs := make([]*apigen.Attachment, len(out.Attachments))
	for i := range out.Attachments {
		ptrs[i] = &out.Attachments[i]
	}
	s.fillPublicURLs(r.Context(), ptrs)
	WriteJSON(w, http.StatusOK, out)
}

// GetAttachmentContent 对应 `GET attachments/{id}/content?inline=`：默认附件下载；仅安全栅格图片可内联。
func (s *Server) GetAttachmentContent(w http.ResponseWriter, r *http.Request, id apigen.AttachmentIDPath, params apigen.GetAttachmentContentParams) {
	svc, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	f, a, err := svc.Open(r.Context(), id)
	if err != nil {
		writeAttachErr(w, err)
		return
	}
	defer f.Close()
	serveStoredFile(w, r, f, a.Name, a.Mime, time.UnixMilli(a.CreatedAt), params.Inline != nil && *params.Inline)
}

// serveStoredFile 输出控制面保存的文件（消息附件、助手文件库）：默认附件下载，仅安全栅格图片在 inline 时内联；
// 支持 Range，白名单内的音视频按文件名回实际类型，仍按附件下载。
func serveStoredFile(w http.ResponseWriter, r *http.Request, content io.ReadSeeker, name, mime string, modTime time.Time, inline bool) {
	h := w.Header()
	mt, img := share.InlineImage(mime)
	if inline && img {
		h.Set("Content-Type", mt)
		h.Set("Content-Disposition", "inline")
	} else {
		h.Set("Content-Type", attachments.RawContentType(name))
		h.Set("Content-Disposition", attachments.Disposition(name))
	}
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, r, "", modTime, content)
}

// DeleteAttachment 对应 `DELETE attachments/{id}`。
func (s *Server) DeleteAttachment(w http.ResponseWriter, r *http.Request, id apigen.AttachmentIDPath) {
	svc, ok := s.attachmentsSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		writeAttachErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
