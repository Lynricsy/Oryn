package orbdrt

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 快照的拍摄和回看共用上限，普通 /git/status 仍使用 maxGitFiles。
// 变量仅为测试可缩小；生产代码不修改。
var maxSnapshotFiles = 5000

// handleGitSnapshotDiff 只比较已确认的首尾两棵树，不解析 HEAD、项目基线或当前暂存状态。
func (r *Runtime) handleGitSnapshotDiff(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	turn := q.Get("turn")
	if len(q["turn"]) != 1 || !validSnapshotTurn(turn) {
		writeErr(w, badRequest("invalid turn"))
		return
	}
	from := q.Get("from")
	if q.Has("from") && (len(q["from"]) != 1 || !validSnapshotTurn(from)) {
		writeErr(w, badRequest("invalid from"))
		return
	}
	opts, err := parseDiffOptions(q, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	scopeRoot, wd, err := r.scope(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	unavailable := func(reason apigen.GitSnapshotReason) {
		writeJSON(w, http.StatusOK, apigen.GitSnapshotDiff{Reason: &reason})
	}
	ctx := req.Context()
	loc, err := r.locateRepo(ctx, scopeRoot, wd, q.Get("root"), q.Get("mount"))
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound {
			unavailable(apigen.GitSnapshotMissing)
		} else {
			writeErr(w, err)
		}
		return
	}
	if loc.top == "" {
		unavailable(apigen.GitSnapshotMissing)
		return
	}
	// 先后顺序、两端引用和写入归属都以同一份索引为准。
	idx, err := r.readSnapshotIndex(ctx, loc.top)
	if err != nil {
		unavailable(apigen.GitSnapshotReason(snapshotError(ctx)))
		return
	}
	last := idx.position(turn)
	first := last
	if from != "" && from != turn {
		first = idx.position(from)
	}
	if first < 0 || last < 0 {
		unavailable(apigen.GitSnapshotMissing)
		return
	}
	if first > last {
		writeErr(w, badRequest("from is after turn"))
		return
	}
	rng, reason := r.checkedSnapshot(ctx, loc.top, &idx.turns[first])
	if reason == "" && first != last {
		var end gitRange
		end, reason = r.checkedSnapshot(ctx, loc.top, &idx.turns[last])
		rng.to = end.to
	}
	if reason != "" {
		unavailable(apigen.GitSnapshotReason(reason))
		return
	}
	if opts.path == "" {
		files, truncated, err := r.changedFiles(ctx, loc.top, rng, false, maxSnapshotFiles)
		if err != nil {
			unavailable(apigen.GitSnapshotGitError)
			return
		}
		res := apigen.GitSnapshotDiff{Available: true, Files: &files, Truncated: &truncated}
		if len(files) > 0 {
			turns := make([]*snapshotTurn, last-first+1)
			for i := range turns {
				turns[i] = &idx.turns[first+i]
			}
			wrote := r.agentWrote(loc.top, turns...)
			for _, f := range files {
				for _, paths := range wrote {
					if paths[f.Path] || (f.OldPath != nil && paths[*f.OldPath]) {
						res.ByAgent = append(res.ByAgent, f.Path)
						break
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	diff, err := r.fileDiff(ctx, loc.top, repoState{rng: rng}, opts)
	if err != nil {
		unavailable(apigen.GitSnapshotGitError)
		return
	}
	writeJSON(w, http.StatusOK, apigen.GitSnapshotDiff{Available: true, Diff: &diff})
}
