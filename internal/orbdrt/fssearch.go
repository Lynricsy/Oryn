package orbdrt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/contentsearch"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

func (r *Runtime) handleFsSearch(w http.ResponseWriter, req *http.Request) {
	ctx, cancel := context.WithTimeout(req.Context(), contentsearch.Timeout)
	defer cancel()
	q := req.URL.Query()
	opt, err := contentsearch.Parse(q)
	if err != nil {
		writeErr(w, badRequest("%s", err))
		return
	}
	scope, workdir, err := r.scope(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	dir, err := r.searchDir(scope, workdir, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer dir.Close()
	result, err := r.searchFiles(ctx, dir, opt)
	switch {
	case ctx.Err() == context.Canceled:
		return
	case ctx.Err() == context.DeadlineExceeded:
		writeErr(w, errf(http.StatusServiceUnavailable, "search_timeout", "搜索超时，请缩小搜索范围"))
	case err != nil:
		writeErr(w, err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

// searchDir 与 git 接口使用同样的工作区选择规则，但不要求存在 Git 仓库。
func (r *Runtime) searchDir(scope, workdir string, q url.Values) (*os.File, error) {
	root := q.Get("root")
	if mount := q.Get("mount"); mount != "" {
		if root != "" {
			return nil, badRequest("root and mount are mutually exclusive")
		}
		root = r.linkedMountDir(mount)
		if root == "" {
			return nil, badRequest("invalid mount")
		}
	}
	if root == "" {
		root = workdir
	}
	_, real, err := r.userPath(scope, root, true)
	if err != nil {
		return nil, err
	}
	rel, _ := relTo(scope, real) // userPath 已检查范围
	base, err := os.OpenRoot(scope)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	workspace, err := base.OpenRoot(rel)
	if err != nil {
		return nil, err
	}
	defer workspace.Close()
	subdir := q.Get("path")
	if subdir == "" {
		subdir = "."
	} else if !validRelPath(subdir) || !filepath.IsLocal(subdir) || strings.Contains(subdir, `\`) {
		return nil, badPath("invalid search directory")
	}
	// 逐段按目录句柄解析，不能经符号链接离开选定的根，也不会阻塞在 FIFO 上。
	target, err := workspace.OpenRoot(subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		return nil, badPath("invalid search directory")
	}
	defer target.Close()
	return target.Open(".")
}

func (r *Runtime) searchFiles(ctx context.Context, dir *os.File, opt contentsearch.Options) (apigen.ContentSearchResult, error) {
	args := []string{"--no-config", "--json", "--no-require-git", "--threads=1"}
	if !opt.Regex {
		args = append(args, "--fixed-strings")
	}
	if !opt.Case {
		args = append(args, "--ignore-case")
	}
	args = append(args, "-e", opt.Query, "--", ".")
	cmd := r.bins.command(ctx, "rg", args...)
	cmd.WaitDelay = gitWaitDelay
	if cmd.Err != nil {
		return apigen.ContentSearchResult{}, errf(http.StatusNotImplemented, "rg_unavailable", "未安装 ripgrep")
	}
	cmd.Dir = dir.Name()
	if runtime.GOOS == "linux" {
		// 子进程在 exec 前切换到已打开的目录，避免按路径再次解析时被换成链接。
		cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
	}
	cmd.Env = envList(r.baseEnv())
	var stderr tailBuffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return apigen.ContentSearchResult{}, err
	}
	group, err := procgroup.Start(cmd)
	if err != nil {
		return apigen.ContentSearchResult{}, err
	}
	result, readErr := readSearchMatches(pipe, opt)
	if result.Truncated || readErr != nil {
		_ = group.Kill()
	}
	err = group.WaitKeepDescendants(cmd)
	if readErr != nil || result.Truncated {
		return result, readErr
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 1 { // 无命中
			return result, nil
		}
		if exit.ExitCode() == 2 && opt.Regex {
			return result, badRequest("%s", stderr.String())
		}
	}
	if err != nil {
		return result, errf(http.StatusInternalServerError, "search_failed", "rg: %s", stderr.String())
	}
	return result, nil
}

// rg 的非 UTF-8 内容用 base64 包装，由 encoding/json 解到 Bytes。
type rgText struct {
	Text  string `json:"text"`
	Bytes []byte `json:"bytes"`
}

func (s rgText) value() string {
	if s.Bytes != nil {
		return string(s.Bytes)
	}
	return s.Text
}

func readSearchMatches(src io.Reader, opt contentsearch.Options) (apigen.ContentSearchResult, error) {
	out := contentsearch.New(opt.Limit)
	scanner := bufio.NewScanner(src)
	scanner.Buffer(nil, 16<<20) // 限制单条 JSON 记录，避免极长行耗尽内存
	for scanner.Scan() {
		var event struct {
			Type string `json:"type"`
			Data struct {
				Path       rgText                 `json:"path"`
				Lines      rgText                 `json:"lines"`
				LineNumber int                    `json:"line_number"`
				Submatches [1]struct{ Start int } `json:"submatches"` // 只取首个匹配
			} `json:"data"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return apigen.ContentSearchResult{}, err
		}
		if event.Type != "match" {
			continue
		}
		m := event.Data
		path := wirePath(filepath.Join(opt.Path, m.Path.value()))
		if !out.Add(path, m.LineNumber, m.Submatches[0].Start+1, m.Lines.value()) {
			break
		}
	}
	if errors.Is(scanner.Err(), bufio.ErrTooLong) {
		return apigen.ContentSearchResult{}, errf(http.StatusRequestEntityTooLarge, "too_large", "单行匹配结果过大")
	}
	return out.Result(), scanner.Err()
}
