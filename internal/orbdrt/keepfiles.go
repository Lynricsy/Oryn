package orbdrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 会话附属文件的留存（hello 特性 session-files）：`local://` 文件、大输出全文、旁问记录、改动日志等只在 orb 磁盘上，会话里只写着
// 引用。控制面在每轮结束后列出它们，与已经存下的比较，只取变了的；追加写的文件（改动日志）只取多出来的那一段。

const featureSessionFiles = "session-files"

const (
	// 应答头：整个文件（到 size 为止）与响应体各自的 sha256；from 是响应体的起点，前缀对不上时为 0（整份重取）。
	headerKeepSum     = "X-Oryn-Sha256"
	headerKeepPartSum = "X-Oryn-Part-Sha256"
	headerKeepFrom    = "X-Oryn-From"
	headerKeepSize    = "X-Oryn-Size"
)

// skippedArtifacts 是产物目录里不留存的条目：抓来的仓库与网页，原地址能再取一次。
var skippedArtifacts = map[string]bool{"url-search": true}

func (r *Runtime) keepRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /keep/files", r.handleKeepFiles)
	mux.HandleFunc("GET /keep/file", r.handleKeepFile)
}

// handleKeepFiles 实现 GET /keep/files?thread=：会话产物目录里除转录（entries 已经逐行同步）之外的普通文件。
// 清单没变（If-None-Match）时回 304。
func (r *Runtime) handleKeepFiles(w http.ResponseWriter, req *http.Request) {
	id := req.URL.Query().Get("thread")
	if !validThreadID(id) {
		writeErr(w, badRequest("invalid thread id"))
		return
	}
	files, err := r.keepFiles(req.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	h := sha256.New()
	for _, f := range files {
		_, _ = io.WriteString(h, f.Path+"\x00"+strconv.FormatInt(f.Size, 10)+"\x00"+strconv.FormatInt(f.MtimeMs, 10)+"\n")
	}
	tag := `"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
	w.Header().Set("ETag", tag)
	if req.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, apigen.OrbKeepFileList{Files: files})
}

func (r *Runtime) keepFiles(ctx context.Context, threadID string) ([]apigen.OrbKeepFile, error) {
	out := []apigen.OrbKeepFile{}
	dir := filepath.Join(r.threadsDir(), threadID)
	sessions, err := newTailer(&thread{r: r, id: threadID, dir: dir}).list(ctx)
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, errf(http.StatusNotFound, "not_found", "no session yet")
	}
	transcripts := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		transcripts[s] = true
	}
	for _, main := range sessions {
		if strings.Contains(main, "/") {
			continue
		}
		art := filepath.Join(dir, strings.TrimSuffix(main, ".jsonl"))
		err := walkBatched(ctx, art, func(p string, d fs.DirEntry) error {
			if d.IsDir() {
				if p != art && filepath.Dir(p) == art && skippedArtifacts[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if !d.Type().IsRegular() || transcripts[rel] {
				return nil
			}
			st, err := d.Info()
			if err != nil {
				return nil // 刚被删掉
			}
			out = append(out, apigen.OrbKeepFile{Path: rel, Size: st.Size(), MtimeMs: st.ModTime().UnixMilli()})
			return nil
		}, func(_ string, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}

// handleKeepFile 实现 GET /keep/file?thread=&path=&from=&sum=：文件此刻的内容。from / sum 是控制面已有的长度与 sha256，前缀相同时
// 只回其后的部分。先按打开时的长度算校验值再发，途中被改写由控制面按校验值发现。
func (r *Runtime) handleKeepFile(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	id, rel := q.Get("thread"), q.Get("path")
	if !validThreadID(id) || !filepath.IsLocal(filepath.FromSlash(rel)) {
		writeErr(w, badRequest("invalid path"))
		return
	}
	root, err := os.OpenRoot(filepath.Join(r.threadsDir(), id)) // 途中的符号链接指不到目录之外
	if err != nil {
		writeErr(w, fsError(err))
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		writeErr(w, fsError(err))
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, badRequest("not a regular file"))
		return
	}
	size := st.Size()
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	h := sha256.New()
	if from <= 0 || from > size || !sumMatches(h, f, from, q.Get("sum")) {
		from = 0
		h.Reset()
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			writeErr(w, fsError(err))
			return
		}
	}
	part := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(h, part), f, size-from); err != nil {
		writeErr(w, errf(http.StatusConflict, "changed", "%s changed while it was read", rel))
		return
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		writeErr(w, fsError(err))
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "application/octet-stream")
	hd.Set("Content-Length", strconv.FormatInt(size-from, 10))
	hd.Set(headerKeepSum, hex.EncodeToString(h.Sum(nil)))
	hd.Set(headerKeepPartSum, hex.EncodeToString(part.Sum(nil)))
	hd.Set(headerKeepFrom, strconv.FormatInt(from, 10))
	hd.Set(headerKeepSize, strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, f, size-from)
}

// sumMatches 把 f 开头 n 字节计入 h，报告它们的 sha256 是不是 want。
func sumMatches(h hash.Hash, f io.Reader, n int64, want string) bool {
	if _, err := io.CopyN(h, f, n); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == want
}
