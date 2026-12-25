package api

import (
	"bufio"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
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
	writeKeptFile(w, f, body)
}

// writeKeptFile 以附件写出一份留存；读不完整时断开连接，不让截断的内容像是完整的。
func writeKeptFile(w http.ResponseWriter, f db.KeptFile, body io.Reader) {
	br := bufio.NewReaderSize(body, sniffBytes)
	head, err := br.Peek(sniffBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		slog.Error("读取留存的会话附属文件失败", "thread", f.ThreadID, "path", f.Path, "err", err)
		WriteError(w, http.StatusInternalServerError, "unreadable", "the saved copy cannot be read")
		return
	}
	name := path.Base(f.Path)
	h := w.Header()
	h.Set("Content-Type", contentTypeOf(name, head))
	h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
	h.Set("Content-Disposition", attachments.Disposition(name))
	h.Set("ETag", `"`+f.Sha256[:32]+`"`)
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, br); err != nil {
		slog.Warn("发送留存的会话附属文件中断", "thread", f.ThreadID, "path", f.Path, "err", err)
		panic(http.ErrAbortHandler)
	}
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

// serveKeptFs 在 orb 的机器不见了、或停着机时，用留存回答对会话附属文件的 stat / read；不属于这种情况返回 false，由调用方照常处理。
// 停机的 orb 机器可能已经不在、只是还没人发现，所以有留存就不去问它；没有留存、或最后一轮没存好的才问。
func (s *Server) serveKeptFs(w http.ResponseWriter, r *http.Request, orbID, fsPath string, stat bool) bool {
	m := threadDirPath.FindStringSubmatch(fsPath)
	if m == nil || s.SessionFiles == nil {
		return false
	}
	ctx := r.Context()
	o, err := s.Store.Reader().GetOrb(ctx, orbID)
	if err != nil {
		return false
	}
	gone, err := orbs.Missing(ctx, s.Store.Reader(), o)
	if err != nil || gone == nil && (o.State != orbs.StateStopped || r.Header.Get("Range") != "") {
		return false // 留存不支持分段，停机预览支持
	}
	th, err := s.Store.Reader().GetThread(ctx, m[1])
	if err != nil || th.OrbID == nil || *th.OrbID != orbID {
		return false
	}
	if gone == nil {
		if ok, err := s.SessionFiles.UpToDate(ctx, m[1]); err != nil || !ok {
			return false
		}
	}
	f, body, err := s.SessionFiles.Open(ctx, m[1], m[2])
	if gone != nil && errors.Is(err, keep.ErrMissing) {
		writeKeptMissing(w)
		return true
	}
	if gone != nil && errors.Is(err, keep.ErrNotFound) {
		writeKeptUnsaved(w)
		return true
	}
	if err != nil {
		return false
	}
	defer body.Close()
	if !stat {
		writeKeptFile(w, f, body)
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
