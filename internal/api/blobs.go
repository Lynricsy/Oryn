package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// GetBlob 对应 `GET blobs/{sha256}`：内容寻址，可长期缓存；仅安全栅格图片与条目快照登记的视频、音频内联（F7、M51）。
func (s *Server) GetBlob(w http.ResponseWriter, r *http.Request, sha256 apigen.Sha256) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if len(sha256) != 64 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "sha256 must be 64 lowercase hex characters")
		return
	}
	b, path, err := svc.Blob(r.Context(), sha256)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		WriteError(w, http.StatusNotFound, "not_found", "blob file missing")
		return
	}
	defer f.Close()
	h := w.Header()
	setBlobDisposition(h, s.blobInline(r.Context(), b))
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, r, "", time.UnixMilli(b.CreatedAt), f)
}

// blobInline 返回转录 blob 可内联时的 Content-Type（空串 = 附件下载）。与公开 blob、/f 同一白名单：类型由内容探测
// （orb 提供的字节可能被探测成 text/html），只有安全栅格图片按探测类型内联；此外条目快照登记为视频、音频的按登记类型
// 内联（share.InlineMedia，M51），SVG 永不内联。登记直接查库（公开分享面不依赖线程服务）；查询失败时只记日志、按附件下载。
func (s *Server) blobInline(ctx context.Context, b db.Blob) string {
	if mt, ok := share.InlineImage(b.Mime); ok {
		return mt
	}
	embed, err := s.Store.Reader().GetEntryEmbedMediaMime(ctx, b.Sha256)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("api: 读取 blob 的快照类型失败", "sha256", b.Sha256, "err", err)
	}
	mt, _ := share.InlineMedia(b.Mime, embed)
	return mt
}

func setBlobDisposition(h http.Header, inline string) {
	if inline != "" {
		h.Set("Content-Type", inline)
		h.Set("Content-Disposition", "inline")
		return
	}
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", "attachment")
}
