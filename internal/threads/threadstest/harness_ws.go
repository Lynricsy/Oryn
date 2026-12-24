package threadstest

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M39：工作区归档的 orbd 替身（wsarchive.Orbs）。导出把 orb $HOME 下各线程的会话目录、消息附件、关联仓库与 ~/workspace 的其余部分打成
// tar（threads/<id>/**、attachments/**、linked/<挂载名>/**、repo/**，末尾 manifest.json），导入把它们解回目标 orb 的 $HOME（关联仓库目录整体
// 替换）。只为线程服务的恢复与跨 provider 热换测试；真实的收放在 internal/fsarchive。

// WorkspaceExport 实现 wsarchive.Orbs：orb 须有 link（同真实封装：没有 link → orbs.ErrOrbNotReady，不唤醒）；FailExport
// 设置的错误非 nil 时返回它。
func (o *Orbs) WorkspaceExport(_ context.Context, orbID string, threads []string) (*http.Response, error) {
	if _, ok := o.Ctl(orbID); !ok {
		return nil, fmt.Errorf("%w: orb %s has no link", orbs.ErrOrbNotReady, orbID)
	}
	o.mu.Lock()
	o.exports = append(o.exports, orbID)
	exportErr, version, hook := o.exportErr, cmp.Or(o.exportVersion, fsarchive.Version), o.onWorkspace
	o.mu.Unlock()
	if hook != nil {
		hook("export", orbID)
	}
	if exportErr != nil {
		return nil, exportErr
	}
	home := o.Home(orbID)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(src, prefix string, skip string) error {
		return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && skip != "" && p == skip {
				return filepath.SkipDir
			}
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(src, p)
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: prefix + "/" + filepath.ToSlash(rel), Mode: 0o644, Size: int64(len(b))}); err != nil {
				return err
			}
			_, err = tw.Write(b)
			return err
		})
	}
	man := map[string]any{"version": fsarchive.Version, "issues": []string{}, "threads": []string{}}
	if version != fsarchive.Version { // 旧格式没有 issues
		man = map[string]any{"version": version}
	}
	sorted := append([]string(nil), threads...)
	sort.Strings(sorted)
	for _, id := range sorted {
		dir := filepath.Join(home, ".oryn", "threads", id)
		if _, err := os.Stat(dir); err != nil {
			return nil, &orbs.OrbdError{Status: http.StatusBadRequest, Code: "session_missing", Message: id}
		}
		if err := add(dir, "threads/"+id, ""); err != nil {
			return nil, err
		}
	}
	man["threads"] = append([]string{}, sorted...)
	if err := add(filepath.Join(home, ".oryn", "attachments"), "attachments", ""); err != nil {
		return nil, err
	}
	linkedDir := filepath.Join(home, "workspace", "linked")
	if err := add(linkedDir, "linked", ""); err != nil {
		return nil, err
	}
	if err := add(filepath.Join(home, "workspace"), "repo", linkedDir); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(man)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "manifest.json", Mode: 0o644, Size: int64(len(body))}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(body); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/x-tar"}},
		Body: io.NopCloser(&buf)}
	return resp, nil
}

// WorkspaceImport 实现 wsarchive.Orbs：把 tar 读完后解进目标 orb 的 $HOME（会话目录整体替换）；FailImport 设置的错误非 nil
// 时读完流再返回它（目标不变）。
func (o *Orbs) WorkspaceHostDisk(context.Context, string) (orbs.HostDisk, error) {
	return orbs.HostDisk{Free: -1}, nil
}

func (o *Orbs) WorkspaceImport(_ context.Context, orbID string, _ orbs.ImportOptions, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	if _, ok := o.Ctl(orbID); !ok {
		return res, fmt.Errorf("%w: orb %s has no link", orbs.ErrOrbNotReady, orbID)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return res, err
	}
	o.mu.Lock()
	o.imports = append(o.imports, orbID)
	importErr, changed, hook := o.importErr, o.setupChanged, o.onWorkspace
	o.mu.Unlock()
	if hook != nil {
		hook("import", orbID)
	}
	if importErr != nil {
		return res, importErr
	}
	home := o.Home(orbID)
	tr := tar.NewReader(bytes.NewReader(raw))
	replaced := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, &orbs.OrbdError{Status: http.StatusBadRequest, Code: "invalid", Message: err.Error()}
		}
		var dst string
		switch {
		case h.Name == "manifest.json":
			continue
		case strings.HasPrefix(h.Name, "threads/"):
			rest := strings.TrimPrefix(h.Name, "threads/")
			id, _, _ := strings.Cut(rest, "/")
			if !replaced[id] {
				replaced[id] = true
				_ = os.RemoveAll(filepath.Join(home, ".oryn", "threads", id))
			}
			dst = filepath.Join(home, ".oryn", "threads", filepath.FromSlash(rest))
		case strings.HasPrefix(h.Name, "attachments/"):
			dst = filepath.Join(home, ".oryn", filepath.FromSlash(h.Name))
		case strings.HasPrefix(h.Name, "repo/"):
			dst = filepath.Join(home, "workspace", filepath.FromSlash(strings.TrimPrefix(h.Name, "repo/")))
		case strings.HasPrefix(h.Name, "linked/"):
			rest := strings.TrimPrefix(h.Name, "linked/")
			m, _, _ := strings.Cut(rest, "/")
			if !replaced["linked/"+m] {
				replaced["linked/"+m] = true
				_ = os.RemoveAll(filepath.Join(home, "workspace", "linked", m))
			}
			dst = filepath.Join(home, "workspace", "linked", filepath.FromSlash(rest))
		default:
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return res, err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return res, err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return res, err
		}
		res.Files++
		res.Bytes += int64(len(b))
	}
	res.SetupInputsChanged = changed
	o.mu.Lock()
	defer o.mu.Unlock()
	res.MissingBlobs = o.missingBlobs
	return res, nil
}

// MissingBlobs 让之后的导入报告这些会话图片不在 orb 上（线程 id → sha256）。
func (o *Orbs) MissingBlobs(m map[string][]string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.missingBlobs = m
}

// PutBlob 实现 threads.Orbs：写进 orb 的 ~/.omp/agent/blobs。
func (o *Orbs) PutBlob(_ context.Context, orbID, sha string, body io.Reader) error {
	if _, ok := o.Ctl(orbID); !ok {
		return fmt.Errorf("%w: orb %s has no link", orbs.ErrOrbNotReady, orbID)
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	dst := filepath.Join(o.Home(orbID), ".omp", "agent", "blobs", sha)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

// WorkspaceExportFailure 实现 wsarchive.Orbs：没有记下失败。
func (o *Orbs) WorkspaceExportFailure(context.Context, string) (failure, err error) { return nil, nil }

// WorkspaceUnchanged 实现 wsarchive.Orbs；FailUnchanged 设置的错误非 nil 时返回它。
func (o *Orbs) WorkspaceUnchanged(_ context.Context, orbID string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.changedErr
}

// FailUnchanged 让之后的 WorkspaceUnchanged 返回 err（nil 恢复成功）。
func (o *Orbs) FailUnchanged(err error) {
	o.mu.Lock()
	o.changedErr = err
	o.mu.Unlock()
}

// ExportVersion 让之后的导出带这个版本的 manifest（1 = 旧格式）；0 恢复为当前版本。
func (o *Orbs) ExportVersion(v int) {
	o.mu.Lock()
	o.exportVersion = v
	o.mu.Unlock()
}

// ReadyForArchive 实现 threads.Orbs 与 wsarchive.ReclaimOrbs；FailReady 设置的错误非 nil 时返回它。
func (o *Orbs) ReadyForArchive(_ context.Context, orbID string) error {
	if _, ok := o.Ctl(orbID); !ok {
		return fmt.Errorf("%w: orb %s has no link", orbs.ErrOrbNotReady, orbID)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.readyErr
}

// FailReady 让之后的 ReadyForArchive 返回 err（nil 恢复成功）。
func (o *Orbs) FailReady(err error) {
	o.mu.Lock()
	o.readyErr = err
	o.mu.Unlock()
}

// OnWorkspace 让每次导出 / 导入开始时调用 fn（op 为 export / import）。
func (o *Orbs) OnWorkspace(fn func(op, orbID string)) {
	o.mu.Lock()
	o.onWorkspace = fn
	o.mu.Unlock()
}

// FailImport 让之后的 WorkspaceImport 返回 err（nil 恢复成功）。
func (o *Orbs) FailImport(err error) {
	o.mu.Lock()
	o.importErr = err
	o.mu.Unlock()
}

// FailExport 让之后的 WorkspaceExport 返回 err（nil 恢复成功）。
func (o *Orbs) FailExport(err error) {
	o.mu.Lock()
	o.exportErr = err
	o.mu.Unlock()
}

// SetupChanged 设置之后导入结果的 setupInputsChanged。
func (o *Orbs) SetupChanged(on bool) {
	o.mu.Lock()
	o.setupChanged = on
	o.mu.Unlock()
}

// Exports / Imports 返回工作区导出、导入过的 orb（按调用顺序）。
func (o *Orbs) Exports() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.exports...)
}

func (o *Orbs) Imports() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.imports...)
}

// RestoreSessions 同 orbd 的 PUT /workspace/sessions：整个流收完后替换各线程的会话目录，主会话末尾追加一条说明。
func (o *Orbs) RestoreSessions(_ context.Context, orbID string, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	o.mu.Lock()
	fail := o.restoreErr
	o.mu.Unlock()
	if fail != nil {
		return res, fail
	}
	files := map[string][]byte{}
	tr := tar.NewReader(body)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, err
		}
		if files[h.Name], err = io.ReadAll(tr); err != nil {
			return res, err
		}
	}
	main := map[string]string{}
	for name := range files {
		id, rel, _ := strings.Cut(name, "/")
		if err := os.RemoveAll(filepath.Join(o.Home(orbID), ".oryn", "threads", id)); err != nil {
			return res, err
		}
		if !strings.Contains(rel, "/") {
			main[id] = max(main[id], name)
		}
	}
	for _, name := range main {
		files[name] = append(files[name], RenewedLine+"\n"...)
	}
	for name, b := range files {
		p := filepath.Join(o.Home(orbID), ".oryn", "threads", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return res, err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return res, err
		}
	}
	return res, nil
}

// RenewedLine 是写回会话后追加的说明（内容从简）。
const RenewedLine = `{"type":"custom_message","id":"renewed1","parentId":null,"timestamp":"2026-12-01T00:00:00.000Z","customType":"oryn-environment-renewed","content":"new environment","display":true}`

// FailRestoreSessions 让 RestoreSessions 失败（nil 撤销）。
func (o *Orbs) FailRestoreSessions(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.restoreErr = err
}

// Lose 让 orb 的机器不见：link 断开，failed 且 lost_at 非空。
func (o *Orbs) Lose(orbID, reason string) {
	o.unplug(orbID)
	at := time.Now().UnixMilli()
	_ = o.st.Q.MarkOrbLost(context.Background(), db.MarkOrbLostParams{LostAt: &at, LostReason: &reason, ID: orbID})
	o.Fail(orbID)
}

// GiveUp 同 orbs.Service.GiveUp。
func (o *Orbs) GiveUp(ctx context.Context, orbID string) error {
	orb, err := o.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return err
	}
	m, err := orbs.Missing(ctx, o.st.Q, orb)
	if err != nil {
		return err
	}
	if m == nil {
		return orbs.ErrNotMissing
	}
	if orb.State != orbs.StateFailed {
		o.Lose(orbID, m.Reason+": "+m.Detail)
	}
	return nil
}
