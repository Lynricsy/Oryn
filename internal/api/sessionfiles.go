package api

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/keep"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// sessionFiles 取附属文件留存服务，并确认线程存在。
func (s *Server) sessionFiles(w http.ResponseWriter, r *http.Request, id string) (*keep.Service, bool) {
	if s.SessionFiles == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "session files are not configured")
		return nil, false
	}
	if _, err := s.Store.Reader().GetThread(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return nil, false
	} else if err != nil {
		writeErr(w, r, err)
		return nil, false
	}
	return s.SessionFiles, true
}

// GetThreadSessionFiles 实现 GET /api/v1/threads/{id}/session-files。
func (s *Server) GetThreadSessionFiles(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	out, err := svc.Status(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListThreadKeptBtw 实现 GET /api/v1/threads/{id}/session-files/btw。
func (s *Server) ListThreadKeptBtw(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	recs, err := svc.Btw(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.KeptBtwHistory{Records: recs})
}

// writeKeptMissing 答复「登记还在、内容不在」：说清楚是留存丢了，不混同于没存过或环境连不上。
func writeKeptMissing(w http.ResponseWriter) {
	WriteError(w, http.StatusGone, "kept_content_missing", "this file was saved, but its content on the server is missing or damaged")
}

// writeKeptUnsaved 答复「没有存下」：环境没了之前没来得及存、放不下，或对话里从来没有这个文件。
func writeKeptUnsaved(w http.ResponseWriter) {
	WriteError(w, http.StatusNotFound, "kept_not_saved", "this file was not saved before its environment was lost")
}

// ReadThreadSessionFile 实现 GET /api/v1/threads/{id}/session-files/content。
func (s *Server) ReadThreadSessionFile(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.ReadThreadSessionFileParams) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	f, body, err := svc.Open(r.Context(), id, params.Path)
	if errors.Is(err, keep.ErrNotFound) {
		writeKeptUnsaved(w)
		return
	}
	if errors.Is(err, keep.ErrMissing) {
		writeKeptMissing(w)
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	defer body.Close()
	writeKeptFile(w, r, f, body)
}

// writeKeptFile 以附件写出一份留存，支持 Range（网页读文件开头、iOS 播放视频都要）。中途读不下去时应答长度对不上，客户端按失败处理。
func writeKeptFile(w http.ResponseWriter, r *http.Request, f db.KeptFile, body io.ReadSeeker) {
	head := make([]byte, sniffBytes)
	n, err := io.ReadFull(body, head)
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		_, err = body.Seek(0, io.SeekStart)
	}
	if err != nil {
		slog.Error("读取留存的会话附属文件失败", "thread", f.ThreadID, "path", f.Path, "err", err)
		WriteError(w, http.StatusInternalServerError, "unreadable", "the saved copy cannot be read")
		return
	}
	name := path.Base(f.Path)
	h := w.Header()
	h.Set("Content-Type", contentTypeOf(name, head[:n]))
	h.Set("Content-Disposition", attachments.Disposition(name))
	h.Set("ETag", `"`+f.Sha256[:32]+`"`)
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, r, name, time.Time{}, body)
}

const sniffBytes = 8 << 10

func contentTypeOf(name string, head []byte) string {
	if m := mime.TypeByExtension(path.Ext(name)); m != "" {
		return m
	}
	return http.DetectContentType(head)
}

// threadDirPath 匹配 orb 上线程会话目录内的路径。
var threadDirPath = regexp.MustCompile(`^(?:~|/[^\x00]*?)/\.oryn/threads/([A-Za-z0-9_-]+)/(.+)$`)

// offlineOrKept 答复停机的 orb 上的 stat / read：先读原盘，读不到（机器其实已经不在、供应端不在线）再用留存。
func (s *Server) offlineOrKept(w http.ResponseWriter, r *http.Request, orbID string, op apigen.ProviderFsRequestOp, fsPath string) bool {
	if s.SessionFiles == nil || !threadDirPath.MatchString(fsPath) {
		return s.serveOfflineFs(w, r, orbID, op, fsPath)
	}
	held := &heldError{ResponseWriter: w, header: http.Header{}}
	if !s.serveOfflineFs(held, r, orbID, op, fsPath) {
		return false
	}
	if held.status != 0 && !s.serveKeptFs(w, r, orbID, fsPath, op == apigen.Stat, false) {
		maps.Copy(w.Header(), held.header)
		w.WriteHeader(held.status)
		_, _ = w.Write(held.body.Bytes())
	}
	return true
}

// heldError 把成功的应答直接写出，出错的先留着（status 非 0），由调用方决定要不要照发。
type heldError struct {
	http.ResponseWriter
	header http.Header
	sent   bool
	status int
	body   bytes.Buffer
}

func (h *heldError) Header() http.Header { return h.header }

func (h *heldError) WriteHeader(status int) {
	if h.sent || h.status != 0 {
		return
	}
	if status >= 400 {
		h.status = status
		return
	}
	h.sent = true
	maps.Copy(h.ResponseWriter.Header(), h.header)
	h.ResponseWriter.WriteHeader(status)
}

func (h *heldError) Write(b []byte) (int, error) {
	h.WriteHeader(http.StatusOK)
	if h.status != 0 {
		return h.body.Write(b)
	}
	return h.ResponseWriter.Write(b)
}

// Unwrap 供 http.ResponseController 找到底层连接。
func (h *heldError) Unwrap() http.ResponseWriter { return h.ResponseWriter }

// serveKeptFs 用留存回答对会话附属文件的 stat / read；没有答复时返回 false，由调用方照常处理。missing 为真时只管机器已经不见了的
// orb，确认不在了却没有留存的，写明没有存下。
func (s *Server) serveKeptFs(w http.ResponseWriter, r *http.Request, orbID, fsPath string, stat, missing bool) bool {
	m := threadDirPath.FindStringSubmatch(fsPath)
	if m == nil || s.SessionFiles == nil {
		return false
	}
	ctx := r.Context()
	th, err := s.Store.Reader().GetThread(ctx, m[1])
	if err != nil || th.OrbID == nil || *th.OrbID != orbID {
		return false
	}
	lost := false
	if missing {
		o, err := s.Store.Reader().GetOrb(ctx, orbID)
		if err != nil {
			return false
		}
		gone, err := orbs.Missing(ctx, s.Store.Reader(), o)
		if err != nil || gone == nil {
			return false
		}
		lost = gone.Kind == apigen.OrbMissingKindLost
	}
	f, body, err := s.SessionFiles.Open(ctx, m[1], m[2])
	if errors.Is(err, keep.ErrMissing) {
		writeKeptMissing(w)
		return true
	}
	if lost && errors.Is(err, keep.ErrNotFound) {
		writeKeptUnsaved(w)
		return true
	}
	if err != nil {
		return false
	}
	defer body.Close()
	if !stat {
		writeKeptFile(w, r, f, body)
		return true
	}
	head := make([]byte, sniffBytes)
	n, err := io.ReadFull(body, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		writeErr(w, r, err)
		return true
	}
	head = head[:n]
	text := !strings.Contains(string(head), "\x00") && (utf8.Valid(head) || n == sniffBytes && utf8.Valid(head[:n-lastRune(head)]))
	WriteJSON(w, http.StatusOK, apigen.FsEntry{Path: fsPath, Name: path.Base(f.Path), Type: apigen.FsEntryTypeFile, Size: f.Size,
		Mtime: apigen.TimestampMs(f.MtimeMs), Mode: 0o644, Mime: new(contentTypeOf(path.Base(f.Path), head)), Text: &text})
	return true
}

// lastRune 是 b 末尾被截断的码点的字节数。
func lastRune(b []byte) int {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return i
			}
			break
		}
	}
	return 0
}
