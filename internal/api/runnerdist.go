package api

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/version"
)

// 内嵌 orbd 的分发（桌面 App 的本机 Agent 从所连服务器取同版本的 orbd）。

// GetRunnerDist 实现 GET /api/v1/runner-dist。
func (s *Server) GetRunnerDist(w http.ResponseWriter, _ *http.Request) {
	out := apigen.RunnerDist{Version: version.Version, Platforms: []apigen.RunnerDistPlatform{}}
	if s.RunnerDist != nil {
		for _, p := range s.RunnerDist.Platforms() {
			out.Platforms = append(out.Platforms, apigen.RunnerDistPlatform{Platform: p.Platform, Sha256: p.SHA256, Size: p.Size})
		}
	}
	WriteJSON(w, http.StatusOK, out)
}

// DownloadRunnerDist 实现 GET /api/v1/runner-dist/{platform}：解压后的可执行文件字节，X-Oryn-Sha256 为其摘要。
func (s *Server) DownloadRunnerDist(w http.ResponseWriter, _ *http.Request, platform string) {
	if s.RunnerDist == nil {
		WriteError(w, http.StatusNotFound, "not_found", "服务器没有内嵌 orbd")
		return
	}
	rc, p, err := s.RunnerDist.Open(platform)
	if errors.Is(err, fs.ErrNotExist) {
		WriteError(w, http.StatusNotFound, "not_found", "服务器没有该平台的 orbd")
		return
	}
	if err != nil {
		slog.Error("打开内嵌 orbd 失败", "platform", platform, "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "读取内嵌 orbd 失败")
		return
	}
	defer rc.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(p.Size, 10))
	h.Set("X-Oryn-Sha256", p.SHA256)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		slog.Warn("发送内嵌 orbd 中断", "platform", platform, "err", err)
	}
}
