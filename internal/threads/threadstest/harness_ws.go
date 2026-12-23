package threadstest

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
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

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// M39：工作区归档的 orbd 替身（wsarchive.Orbs）。导出把 orb $HOME 下各线程的会话目录（~/.oryn/threads/<id>）、
// ~/workspace/linked/<挂载名>（M53 关联仓库）与 ~/workspace 的其余部分打成 S1 布局的 tar（threads/<id>/**、linked/<挂载名>/**、
// repo/**，末尾 manifest.json，trailer 带去掉 treeEntries 的 manifest），导入把它们解回目标 orb 的 $HOME（关联仓库目录整体
// 替换）。只为线程服务的恢复与跨 provider 热换测试：不比对 git 状态（inspect 只有 mode/root 与各关联仓库的挂载名）。

// WorkspaceExport 实现 wsarchive.Orbs：orb 须有 link（同真实封装：没有 link → orbs.ErrOrbNotReady，不唤醒）；FailExport
// 设置的错误非 nil 时返回它。
func (o *Orbs) WorkspaceExport(_ context.Context, orbID string, threads []string) (*http.Response, error) {
	if _, ok := o.Ctl(orbID); !ok {
		return nil, fmt.Errorf("%w: orb %s has no link", orbs.ErrOrbNotReady, orbID)
	}
	o.mu.Lock()
	o.exports = append(o.exports, orbID)
	exportErr, hook := o.exportErr, o.onWorkspace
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
	man := apigen.WorkspaceArchiveManifest{Version: 1, Root: "workspace", Mode: "plain", Threads: []apigen.ThreadID{},
		Inspect: apigen.WorkspaceInspect{Mode: "plain", Root: "workspace", Refs: []apigen.WorkspaceRef{}, Threads: map[string]string{},
			Linked: fakeLinked(home)}}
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
		man.Threads = append(man.Threads, id)
		man.Inspect.Threads[id] = id
	}
	linkedDir := filepath.Join(home, "workspace", "linked")
	for m := range man.Inspect.Linked {
		if err := add(filepath.Join(linkedDir, m), "linked/"+m, ""); err != nil {
			return nil, err
		}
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
		Body:    io.NopCloser(&buf),
		Trailer: http.Header{orbs.WorkspaceManifestTrailer: {base64.StdEncoding.EncodeToString(body)}}}
	return resp, nil
}

// WorkspaceImport 实现 wsarchive.Orbs：把 tar 读完后解进目标 orb 的 $HOME（会话目录整体替换）；FailImport 设置的错误非 nil
// 时读完流再返回它（目标不变）。
func (o *Orbs) WorkspaceImport(_ context.Context, orbID string, body io.Reader) (apigen.WorkspaceImportResult, error) {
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
	return res, nil
}

// WorkspaceInspect 实现 wsarchive.Orbs（替身不比对：只有 mode / root 与 ~/workspace/linked 下的挂载名）。
func (o *Orbs) WorkspaceInspect(_ context.Context, orbID string, _ []string, _ bool) (apigen.WorkspaceInspect, error) {
	return apigen.WorkspaceInspect{Mode: "plain", Root: "workspace", Refs: []apigen.WorkspaceRef{}, Threads: map[string]string{},
		Linked: fakeLinked(o.Home(orbID))}, nil
}

// fakeLinked 是替身的关联仓库比对项：~/workspace/linked 下每个目录一项（tree 记挂载名）；没有时为 nil。
func fakeLinked(home string) map[string]apigen.WorkspaceLinkedInspect {
	des, err := os.ReadDir(filepath.Join(home, "workspace", "linked"))
	if err != nil {
		return nil
	}
	var out map[string]apigen.WorkspaceLinkedInspect
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		if out == nil {
			out = map[string]apigen.WorkspaceLinkedInspect{}
		}
		out[de.Name()] = apigen.WorkspaceLinkedInspect{Refs: []apigen.WorkspaceRef{}, Tree: de.Name()}
	}
	return out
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
