package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 回合屏障只走本机 socket。目录由线程和已就绪的挂载决定，客户端不能指定路径或 tree。
type snapshotRequest struct {
	ThreadID string `json:"threadId"`
	Turn     string `json:"turn"`
	Phase    string `json:"phase"`
	Token    string `json:"token"`
	Reason   string `json:"reason,omitempty"`
	Segment  string `json:"segment,omitempty"`
	Previous string `json:"previous,omitempty"`
}

type capturedTurnTree struct {
	top, tree, reason string
	head              *headMark
}

// 每线程至多一个待确认边界。采集期间工具若已执行，确认时只保存失败原因；
// 连接中断、进程退出或旧请求迟到都不能把未确认的 tree 变成可读的快照。
type pendingSnapshot struct {
	mu      sync.Mutex
	request snapshotRequest
	trees   []capturedTurnTree
}

func (r *Runtime) snapshotCall(ctx context.Context, method string, params json.RawMessage) (any, error) {
	var p snapshotRequest
	if err := decodeSock(params, &p); err != nil {
		return nil, err
	}
	if !validSnapshotTurn(p.Turn) || (p.Phase != "start" && p.Phase != "resume" && p.Phase != "end") || !validSnapshotTurn(p.Token) ||
		(p.Segment != "" && !validSnapshotTurn(p.Segment)) || (p.Previous != "" && !validSnapshotTurn(p.Previous)) ||
		(p.Reason != "" && p.Reason != "timeout" && p.Reason != "misaligned" && p.Reason != "git_error") {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "invalid snapshot boundary")
	}
	t := r.lookupThread(p.ThreadID)
	if t == nil {
		return nil, orbsock.Errorf(orbsock.CodeNotReady, "unknown snapshot thread")
	}
	cwd := t.cwd()
	if cwd == "" {
		return nil, orbsock.Errorf(orbsock.CodeNotReady, "unknown snapshot workdir")
	}
	pending := &t.snapshot
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if method == orbsock.MethodSnapshotCapture {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		// 正在撤回文件改动时等它写完：工具要等起拍回执才执行，不会和它抢同一批文件
		if p.Phase != "end" {
			r.lockTurnStart()
			r.turns.begin(p.ThreadID) // 从拍摄之前算起：拍完到确认之间主人也可能存文件
		} else {
			r.undoMu.RLock()
		}
		defer r.undoMu.RUnlock()
		// 旧扩展不会换段号。即使重开时 Git 锁着，也不能继续信任此前由新扩展写下的段号。
		if p.Phase != "end" && p.Segment == "" && r.runner == nil && validSnapshotTurn(p.ThreadID) {
			if err := os.Remove(r.segmentPath(p.ThreadID, p.Turn)); err != nil && !errors.Is(err, os.ErrNotExist) {
				r.log.Warn("could not invalidate the previous turn segment", "err", err)
			}
		}
		pending.request = p
		pending.trees = r.snapshotRepos(ctx, cwd)
		if p.Phase == "resume" {
			r.snapshotSaveMu.Lock()
			for i := range pending.trees {
				repo := &pending.trees[i]
				if err := r.reopenSnapshot(ctx, repo.top, p.Turn); err != nil {
					r.log.Warn("could not reopen the turn snapshot", "repo", repo.top, "err", err)
					repo.reason = snapshotError(ctx)
				}
			}
			r.snapshotSaveMu.Unlock()
		}
		r.captureRepos(ctx, pending.trees)
		return struct{}{}, nil
	}
	reason := p.Reason
	p.Reason = ""
	var trees []capturedTurnTree
	captured := pending.request == p
	if captured {
		trees = pending.trees
		pending.request, pending.trees = snapshotRequest{}, nil
	} else if reason == "" {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "stale snapshot confirmation")
	}
	// 超时后仍须在独立的短预算内记下原因，不再补拍工作区。
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if len(trees) == 0 && reason != "" {
		trees = r.snapshotRepos(ctx, cwd)
	}
	r.snapshotSaveMu.Lock()
	defer r.snapshotSaveMu.Unlock()
	var others turnOthers
	switch {
	case p.Phase == "end":
		others = r.turns.end(p.ThreadID)
	case !captured:
		r.turns.begin(p.ThreadID)
	}
	var errs []error
	for _, repo := range trees {
		if reason != "" {
			repo.tree, repo.reason = "", reason
		}
		note := turnNote{head: repo.head, others: others, thread: p.ThreadID, segment: p.Segment, previous: p.Previous}
		if err := r.saveSnapshot(ctx, repo.top, p.Turn, p.Phase, repo.tree, repo.reason, note); err != nil {
			errs = append(errs, err)
			// 例如净改动计数超时，不能让一次失败永远显示为“等待收拍”。
			if repo.reason == "" {
				record, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				errs = append(errs, r.saveSnapshot(record, repo.top, p.Turn, p.Phase, "", snapshotError(ctx), turnNote{}))
				stop()
			}
		}
	}
	return struct{}{}, errors.Join(errs...)
}

func (r *Runtime) snapshotRepos(ctx context.Context, cwd string) []capturedTurnTree {
	var root string
	dirs := []string{cwd}
	if r.runner != nil {
		real, ok := r.allowed(cwd)
		if !ok {
			return nil
		}
		root = real
	} else {
		home, err := filepath.EvalSymlinks(r.home)
		if err != nil {
			return nil
		}
		root = home
		for _, m := range r.readyLinkedMounts() {
			dirs = append(dirs, m.Path)
		}
	}
	var repos []capturedTurnTree
	seen := make(map[string]bool)
	for _, dir := range dirs {
		loc, err := r.locateRepo(ctx, root, dir, "", "")
		if err == nil && loc.top != "" && !seen[loc.top] {
			seen[loc.top] = true
			repos = append(repos, capturedTurnTree{top: loc.top})
		}
	}
	return repos
}

// captureRepos 拍下还没有失败原因的各仓库。
func (r *Runtime) captureRepos(ctx context.Context, repos []capturedTurnTree) {
	var g errgroup.Group
	g.SetLimit(maxStatusRuns)
	for i := range repos {
		repo := &repos[i]
		if repo.reason != "" {
			continue
		}
		g.Go(func() error {
			if repo.tree, repo.reason = r.captureTree(ctx, repo.top); repo.reason == "" {
				var err error
				if repo.head, err = r.headMark(ctx, repo.top); err != nil {
					repo.head = nil // 仍能回看，只是说不清能不能撤
					r.log.Warn("could not note where HEAD is", "repo", repo.top, "err", err)
				}
			}
			return nil
		})
	}
	_ = g.Wait() // 各仓的失败独立记录，不取消其他仓库。
}
