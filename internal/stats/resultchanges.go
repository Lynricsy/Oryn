package stats

import (
	"context"
	"net/url"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ResultChanges 比较一次活动的首尾快照。取不全时返回 nil, nil；没改文件时返回零合计和空列表。
func (s *Service) ResultChanges(ctx context.Context, threadID, from, to string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile) {
	if s.orbs == nil || from == "" || to == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reader := s.st.Reader()
	t, err := reader.GetThread(ctx, threadID)
	if err != nil || t.OrbID == nil {
		return nil, nil
	}
	orbID := *t.OrbID
	if err := s.orbs.EnsureUsable(ctx, orbID, "git", false, 0); err != nil {
		return nil, nil
	}
	q := url.Values{"turn": {to}}
	if from != to {
		q.Set("from", from)
	}
	var sample resultSample
	if !sample.add(s.resultDiff(ctx, orbID, t.Cwd, q), nil) {
		return nil, nil
	}
	repos, err := reader.ListOrbRepos(ctx, orbID)
	if err != nil {
		return nil, nil
	}
	for _, repo := range repos {
		if repo.State != "ready" || repo.ArchivedAt != nil {
			continue
		}
		q.Set("mount", repo.MountName)
		if !sample.add(s.resultDiff(ctx, orbID, nil, q), new(repo.MountName)) {
			return nil, nil
		}
	}
	if sample.files == nil || ctx.Err() != nil {
		return nil, nil
	}
	return &sample.changes, sample.files
}

// 只等尚未确认的收拍；重连后也要防止旧 orbd 忽略 from、只返回最后一轮。
func (s *Service) resultDiff(ctx context.Context, orbID string, cwd *string, q url.Values) *apigen.GitSnapshotDiff {
	for delay := time.Second; ctx.Err() == nil; delay *= 2 {
		if q.Has("from") {
			features, ok := s.orbs.(interface{ HasFeature(string, string) bool })
			if !ok || !features.HasFeature(orbID, "snapshot-range") {
				return nil
			}
		}
		var diff apigen.GitSnapshotDiff
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.gitGet(reqCtx, orbID, cwd, "/git/snapshot-diff", q, &diff)
		failed := err != nil || reqCtx.Err() != nil
		cancel()
		if failed {
			return nil
		}
		if diff.Reason == nil || *diff.Reason != apigen.GitSnapshotIncomplete || delay > 4*time.Second {
			return &diff
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
	return nil
}

type resultSample struct {
	changes apigen.ThreadResultChanges
	files   []apigen.ThreadResultFile // nil 表示还没有可比较的仓库
}

func (s *resultSample) add(diff *apigen.GitSnapshotDiff, mount *string) bool {
	if diff == nil {
		return false
	}
	if !diff.Available {
		// 主目录可以不是仓库；就绪挂载缺快照则不能给出合计。
		return mount == nil && diff.Reason != nil && *diff.Reason == apigen.GitSnapshotMissing
	}
	if diff.Files == nil {
		return false
	}
	const limit = 500
	if s.files == nil {
		s.files = make([]apigen.ThreadResultFile, 0, min(limit, len(*diff.Files)))
	}
	if diff.Truncated != nil && *diff.Truncated {
		s.changes.AtLeast = diff.Truncated
	}
	// orbd 已按路径排序；只截文件明细，合计仍计入后面的文件和仓库。
	s.changes.Files += len(*diff.Files)
	for _, f := range *diff.Files {
		status := apigen.ThreadResultFileStatus(f.Status)
		if f.Path == "" || !status.Valid() {
			return false
		}
		if f.Binary {
			f.Additions, f.Deletions = nil, nil
		}
		if f.Additions != nil {
			s.changes.Additions += *f.Additions
		}
		if f.Deletions != nil {
			s.changes.Deletions += *f.Deletions
		}
		if len(s.files) < limit {
			s.files = append(s.files, apigen.ThreadResultFile{
				Mount: mount, Path: f.Path, OldPath: f.OldPath, Status: status,
				Binary: f.Binary, Additions: f.Additions, Deletions: f.Deletions,
			})
		}
	}
	return true
}
