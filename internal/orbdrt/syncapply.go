package orbdrt

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// featureSyncApply 是 hello 特性：认识 POST /sync/apply。
const featureSyncApply = "sync-apply"

// handleSyncApply 实现 POST /sync/apply?head=&snapshot=&mount=：把另一台 orb 的 /sync/prepare 结果放进这台新环境的仓库，
// 工作区变成和那边一模一样（没提交的仍显示为没提交）。请求体是 bundle，对象本地都有时为空。会丢掉这个仓库现有的改动，
// 所以只在还没有线程的环境上可用。
func (r *Runtime) handleSyncApply(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	top, err := r.syncApply(req.Context(), q.Get("mount"), q.Get("head"), q.Get("snapshot"), req.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apigen.OrbSyncApplied{Root: top})
}

func (r *Runtime) syncApply(ctx context.Context, mount, head, snapshot string, bundle io.Reader) (string, error) {
	if !fullShaRe.MatchString(head) || !fullShaRe.MatchString(snapshot) {
		return "", badRequest("head and snapshot must be full commit ids")
	}
	r.mu.Lock()
	used := len(r.threads) > 0
	r.mu.Unlock()
	if used {
		return "", errf(http.StatusConflict, "orb_in_use", "this environment already has a thread")
	}
	loc, err := r.locateRepo(ctx, r.home, r.currentWorkdir(), "", mount)
	if err != nil {
		return "", err
	}
	top := loc.top
	if top == "" {
		// 没有项目的环境里没有仓库：在工作目录新建一个来放
		if _, err := r.gitLong(ctx, loc.rootAbs, nil, nil, "init", "--quiet"); err != nil {
			return "", err
		}
		top = loc.rootAbs
	}

	f, err := os.CreateTemp(r.tmpDir(), "sync-*.bundle"+syncBundlePart)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	n, err := io.Copy(f, io.LimitReader(bundle, maxSyncBundle+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if n > maxSyncBundle {
		return "", errf(http.StatusRequestEntityTooLarge, "too_large", "the bundle exceeds %d bytes", int64(maxSyncBundle))
	}
	if n > 0 {
		if _, err := r.gitLong(ctx, top, nil, nil, "-c", "transfer.fsckObjects=true", "-c", "fetch.fsckObjects=true",
			"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", f.Name(), "+refs/oryn/sync/*:refs/oryn/sync/*"); err != nil {
			return "", err
		}
	}
	for _, args := range [][]string{
		{"cat-file", "-e", snapshot + "^{commit}"},
		{"checkout", "--quiet", "--force", "--detach", head},
		// setup 留下的未跟踪文件不属于这份改动；被忽略的（依赖、构建缓存）留着，测试要用
		{"clean", "-ffdq"},
		{"read-tree", "-m", "-u", head, snapshot},
		{"read-tree", head},
	} {
		// 没推送的 LFS 内容不在 bundle 里：取不到时留指针，不让整次检出失败
		if _, err := r.gitLong(ctx, top, map[string]string{"GIT_LFS_SKIP_SMUDGE": "1"}, nil, args...); err != nil {
			return "", err
		}
	}
	return top, nil
}
