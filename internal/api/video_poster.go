package api

import (
	"net/http"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

// GetBlobPoster 与原视频共用快照登记和在途下载，不按客户端传入的路径或 MIME 读取文件。
func (s *Server) GetBlobPoster(w http.ResponseWriter, r *http.Request, sha apigen.Sha256) {
	w.Header().Set("Cache-Control", "no-store")
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if len(sha) != 64 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "sha256 must be 64 lowercase hex characters")
		return
	}
	b, path, err := svc.Blob(r.Context(), sha)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	serveVideoPoster(w, r, path, s.blobInline(r.Context(), b), true)
}

// GetPublicShareBlobPoster 每次先按当前分享范围核对原视频，命中封面缓存也不例外。
func (s *Server) GetPublicShareBlobPoster(w http.ResponseWriter, r *http.Request, slug apigen.ShareSlugPath, sha apigen.Sha256) {
	setPublicNoIndex(w)
	svc, ok := s.shareSvc(w)
	if !ok {
		return
	}
	b, f, err := svc.PublicBlob(r.Context(), slug, sha)
	if err != nil {
		writeThreadShareErr(w, err)
		return
	}
	defer f.Close()
	serveVideoPoster(w, r, f.Name(), s.blobInline(r.Context(), b), false)
}

// GetAssistantFilePoster 包括全局助手 computer_record 留在文件库的录像。
func (s *Server) GetAssistantFilePoster(w http.ResponseWriter, r *http.Request, id apigen.AssistantFileIDPath) {
	w.Header().Set("Cache-Control", "no-store")
	svc, ok := s.librarySvc(w)
	if !ok {
		return
	}
	content, file, err := svc.Open(r.Context(), id)
	if err != nil {
		writeLibraryErr(w, r, err)
		return
	}
	defer content.Close()
	mime, _, _ := embedref.MediaOfName(file.Name)
	serveVideoPoster(w, r, content.Name(), mime, false)
}

func serveVideoPoster(w http.ResponseWriter, r *http.Request, path, mime string, immutable bool) {
	f, err := videoposter.Open(r.Context(), path, mime)
	if err != nil {
		WriteError(w, http.StatusNotFound, "not_found", "video poster unavailable")
		return
	}
	defer f.Close()
	h := w.Header()
	if immutable {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	setBlobDisposition(h, "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, r, "", time.Time{}, f)
}
