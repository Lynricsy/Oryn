package repos

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Reach 是线程 HEAD 在项目仓库里的推送情况（线程推送状态的核对，见 internal/workstate）。
type Reach struct {
	// ReadAt 是判断所依据的仓库读数时间（毫秒）：托管仓库为核对时刻，镜像为最近一次成功同步。
	ReadAt int64
	// Pushed 报告 head 能否从某个分支或标签到达。
	Pushed bool
	// Unpushed 是精确的未推送提交数：Pushed 时为 0，算不出时为 -1。
	Unpushed int
}

// reachLimit 是 rev-list 输出的上限：边界已到达时输出不超过采样的提交数（≤ 几百行）。
const reachLimit = 64 << 10

// HeadReach 用项目的托管仓库或镜像核对线程 HEAD 是否已推送：只认 refs/heads 与 refs/tags，托管仓库留存的
// refs/oryn/saved/* 不算。boundary 与 commits 是 orb 采样的基线 merge-base 与 boundary..HEAD 的全部提交；
// complete 为假（没有可靠基线或列表被截断）时不算提交数。boundary 自身也能从分支或标签到达时，commits 里
// 到达不了的就是全部未推送的提交，数目精确；否则 Unpushed 为 -1。控制面没有可读的项目仓库（项目没有仓库、
// git 不可用、镜像不存在或从未同步成功）或 head 不是合法的提交哈希时 ok=false、err=nil。
func (s *Service) HeadReach(ctx context.Context, projectID, head, boundary string, commits []string, complete bool) (r Reach, ok bool, err error) {
	if !shaRe.MatchString(head) || s.reason != "" {
		return Reach{}, false, nil
	}
	prj, err := s.project(ctx, projectID)
	if errors.Is(err, errNotFound) {
		return Reach{}, false, nil
	}
	if err != nil {
		return Reach{}, false, err
	}
	if !prj.Hosted && !hasRepo(prj) {
		return Reach{}, false, nil
	}
	row, err := s.repoRow(ctx, projectID)
	if err != nil {
		return Reach{}, false, err
	}
	// 读数时间在读 ref 之前取，与 BaselineSHA 一致：判断「新鲜」不会偏乐观
	readAt, ok, err := s.repoReadAt(prj, row)
	if err != nil || !ok {
		return Reach{}, false, err
	}
	dir := s.dir(projectID)
	r = Reach{ReadAt: readAt, Unpushed: -1}
	pushed, err := s.reachable(ctx, dir, head)
	if err != nil {
		return Reach{}, false, err
	}
	if pushed {
		r.Pushed, r.Unpushed = true, 0
		return r, true, nil
	}
	if !complete || !shaRe.MatchString(boundary) {
		return r, true, nil
	}
	if ok, err := s.reachable(ctx, dir, boundary); err != nil || !ok {
		return r, true, err
	}
	n, err := s.unreachable(ctx, dir, commits)
	if err != nil {
		return Reach{}, false, err
	}
	// head 到达不了却一个都没数到：列表与 head 对不上（采样不一致），不给数
	if n > 0 {
		r.Unpushed = n
	}
	return r, true, nil
}

// WarmMirror 让推送核对用的镜像就位：外部仓库的未归档项目按 Status 的规则在后台克隆或拉取（没有镜像时克隆、
// 过期时拉取，首次克隆失败后不自动重试，等手动同步或推送事件）。返回之后是否会有一次拉取结束（进行中或刚开始；
// 结束时经 Config.Changed 通知）。托管项目、没有仓库或已归档的项目与 git 不可用时返回 false。
func (s *Service) WarmMirror(ctx context.Context, projectID string) (bool, error) {
	if s.reason != "" {
		return false, nil
	}
	prj, err := s.project(ctx, projectID)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if prj.Hosted || !hasRepo(prj) || prj.ArchivedAt != nil {
		return false, nil
	}
	if _, err := s.ensure(ctx, prj, true); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flights[projectID] != nil, nil
}

// repoReadAt 返回读项目仓库时可依据的时间（毫秒）：托管仓库为当前时间（权威），镜像为最近一次成功同步；
// 托管仓库不存在、镜像不存在或从未同步成功时 ok=false。
func (s *Service) repoReadAt(prj db.Project, row *db.ProjectRepo) (int64, bool, error) {
	if prj.Hosted {
		switch _, err := s.hostedDir(prj.ID); {
		case errors.Is(err, errHostedMissing), errors.Is(err, ErrRepoExists):
			return 0, false, nil
		case err != nil:
			return 0, false, err
		}
		return s.cfg.Now().UnixMilli(), true, nil
	}
	if row == nil || row.SyncedAt == nil || !exists(s.dir(prj.ID)) {
		return 0, false, nil
	}
	if row.GithubRepoID != nil && prj.GithubRepoID != nil && *row.GithubRepoID != *prj.GithubRepoID {
		return 0, false, nil
	}
	return *row.SyncedAt, true, nil
}

// reachable 报告提交 sha 是否在仓库里且能从某个分支或标签到达。对象缺失时 for-each-ref 以非零退出，按到达不了处理。
func (s *Service) reachable(ctx context.Context, dir, sha string) (bool, error) {
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: 512},
		"for-each-ref", "--count=1", "--format=%(refname)", "--contains", sha, "refs/heads/", "refs/tags/")
	if err != nil {
		return false, err
	}
	return res.code == 0 && len(bytes.TrimSpace(res.out)) > 0, nil
}

// unreachable 数 commits 里不在仓库、或在仓库里但从任何分支或标签都到达不了的提交（去重，忽略不合法的哈希）。
// 输出超出上限时返回 -1（调用方按算不出处理）。
func (s *Service) unreachable(ctx context.Context, dir string, commits []string) (int, error) {
	seen := make(map[string]bool, len(commits))
	var in bytes.Buffer
	for _, c := range commits {
		if shaRe.MatchString(c) && !seen[c] {
			seen[c] = true
			in.WriteString(c)
			in.WriteByte('\n')
		}
	}
	if len(seen) == 0 {
		return 0, nil
	}
	// 先分出仓库里有的提交：rev-list 遇到缺失的对象会整体失败
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: reachLimit, stdin: &in},
		"cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return 0, err
	}
	if res.code != 0 || res.truncated {
		return -1, nil
	}
	missing := len(seen)
	var present []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(res.out)), "\n") {
		sha, typ, _ := strings.Cut(line, " ")
		if typ == "commit" && seen[sha] {
			present = append(present, sha)
			missing--
		}
	}
	if len(present) == 0 {
		return missing, nil
	}
	// 从这些提交出发、排除全部分支与标签可达的提交，剩下的就是到达不了的
	args := append([]string{"rev-list"}, present...)
	args = append(args, "--not", "--branches", "--tags")
	res, err = s.git(ctx, gitRun{dir: dir, read: true, limit: reachLimit}, args...)
	if err != nil {
		return 0, err
	}
	if res.code != 0 || res.truncated {
		return -1, nil
	}
	n := missing
	for line := range strings.SplitSeq(strings.TrimSpace(string(res.out)), "\n") {
		if seen[line] {
			n++
		}
	}
	return n, nil
}
