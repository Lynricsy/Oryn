package orbdrt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// 每轮的快照把改过的文件写成 git 对象。换下来的旧对象要等用户自己的 git gc（缺省两周）才清：没有忽略、每轮都变的大文件（数据库、
// 日志）会让环境的磁盘一直涨。所以记下换下来的大对象，攒多了就清。

const (
	// keepStaleFile 在 git 目录里，每行一个换下来的对象：<记下的时刻> <对象> <占用字节>。
	keepStaleFile = "oryn-keep-stale"
	// keepStaleMin 以下的对象不值得记；keepStaleMax 是攒到多少才清一次：清之前 git 要走一遍整个历史。
	keepStaleMin = 256 << 10
	keepStaleMax = 64 << 20
	// keepStaleAge 之内的不动：用户可能正把同样的内容加进暂存区。git 重写已有的对象时会更新它的时间，prune 按这个时间放过它。
	keepStaleAge = time.Hour
)

// keepReplaced 记下快照从 old 换到 cur 之后不再用到的大对象，并在攒多了时清理。只影响磁盘占用，出错只记日志。
func (r *Runtime) keepReplaced(ctx context.Context, top, gitDir, old, cur string, now time.Time) {
	if err := r.noteStale(ctx, top, gitDir, old, cur, now); err != nil {
		r.log.Debug("could not note replaced snapshot objects", "repo", top, "err", err)
		return
	}
	if err := r.dropStale(ctx, top, gitDir, now); err != nil {
		r.log.Debug("could not drop replaced snapshot objects", "repo", top, "err", err)
	}
}

func (r *Runtime) noteStale(ctx context.Context, top, gitDir, old, cur string, now time.Time) error {
	if old == "" {
		return nil
	}
	res, err := r.gitLong(ctx, top, nil, nil, "diff-tree", "-r", "-z", "--no-renames", "--raw", "--diff-filter=MDT", old, cur)
	if err != nil {
		return err
	}
	var ids bytes.Buffer
	f := gitdiff.NULFields(res.out)
	for i := 0; i+1 < len(f); i += 2 {
		if e := strings.Fields(f[i]); len(e) == 5 && e[0] != ":160000" { // :旧模式 新模式 旧对象 新对象 状态
			ids.WriteString(e[2] + "\n")
		}
	}
	if ids.Len() == 0 {
		return nil
	}
	res, err = r.gitLong(ctx, top, nil, ids.Bytes(), "cat-file", "--batch-check=%(objectname) %(objectsize:disk)")
	if err != nil {
		return err
	}
	var add strings.Builder
	for line := range strings.Lines(string(res.out)) {
		e := strings.Fields(line)
		if len(e) != 2 {
			continue
		}
		if n, err := strconv.ParseInt(e[1], 10, 64); err == nil && n >= keepStaleMin {
			add.WriteString(strconv.FormatInt(now.Unix(), 10) + " " + e[0] + " " + e[1] + "\n")
		}
	}
	if add.Len() == 0 {
		return nil
	}
	w, err := os.OpenFile(filepath.Join(gitDir, keepStaleFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = w.WriteString(add.String())
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return err
}

// dropStale 只删自己记下的、git 也认为没有任何引用、reflog 与暂存区用到的松散对象；用户自己留下的无引用对象不碰。
func (r *Runtime) dropStale(ctx context.Context, top, gitDir string, now time.Time) error {
	p := filepath.Join(gitDir, keepStaleFile)
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	old := map[string]bool{}
	var size int64
	var rest strings.Builder
	for line := range strings.Lines(string(b)) {
		e := strings.Fields(line)
		if len(e) != 3 || !shaRE.MatchString(e[1]) {
			continue
		}
		at, _ := strconv.ParseInt(e[0], 10, 64)
		if now.Sub(time.Unix(at, 0)) < keepStaleAge {
			rest.WriteString(line)
			continue
		}
		if n, _ := strconv.ParseInt(e[2], 10, 64); !old[e[1]] {
			old[e[1]], size = true, size+n
		}
	}
	if size < keepStaleMax {
		return nil
	}
	res, err := r.gitLong(ctx, top, nil, nil, "prune", "-n", "--expire="+strconv.FormatInt(now.Add(-keepStaleAge).Unix(), 10))
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(res.out)) {
		id, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		if !old[id] {
			continue
		}
		if err := os.Remove(filepath.Join(gitDir, "objects", id[:2], id[2:])); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	// 还用着的（提交过、又被加进暂存区）不再记：之后没人用了由 git gc 清
	return os.WriteFile(p, []byte(rest.String()), 0o644)
}
