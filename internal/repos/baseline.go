package repos

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Lynricsy/Oryn/internal/setupinputs"
)

// BaselineSHA 返回控制面读到的项目基线分支提交（M35 预构建的真源）：托管项目读托管裸仓库（readAt = 当前时间，
// 权威）；外部仓库读镜像（readAt = 最近一次成功同步的时间，毫秒）。基线分支取 projects.base_branch，为空时取镜像
// 记录的默认分支（与 orbd 在 base_branch 为空时 fetch 远端 HEAD 一致）。项目不存在或没有仓库、镜像不存在 / 从没
// 同步成功、分支名不合法或不存在时 ok=false、err=nil；git 不可用、读库失败等基础设施错误才返回 err。
func (s *Service) BaselineSHA(ctx context.Context, projectID string) (sha string, readAt int64, ok bool, err error) {
	prj, err := s.project(ctx, projectID)
	if errors.Is(err, errNotFound) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if !prj.Hosted && !hasRepo(prj) {
		return "", 0, false, nil
	}
	if s.reason != "" {
		return "", 0, false, errUnavailable
	}
	row, err := s.repoRow(ctx, projectID)
	if err != nil {
		return "", 0, false, err
	}
	branch := deref(prj.BaseBranch)
	if branch == "" && row != nil {
		branch = deref(row.DefaultBranch)
	}
	if !ValidRef(branch) {
		return "", 0, false, nil
	}
	// readAt 都在读 ref 之前取：读到的提交至少反映 readAt 时的状态，拿来判断「新鲜」不会偏乐观
	dir := s.dir(projectID)
	if prj.Hosted {
		switch _, err := s.hostedDir(projectID); {
		case errors.Is(err, errHostedMissing), errors.Is(err, ErrRepoExists):
			return "", 0, false, nil
		case err != nil:
			return "", 0, false, err
		}
		readAt = s.cfg.Now().UnixMilli()
	} else {
		if row == nil || row.SyncedAt == nil || !exists(dir) {
			return "", 0, false, nil
		}
		readAt = *row.SyncedAt
	}
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: 256},
		"rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", 0, false, err
	}
	if res.code != 0 {
		return "", 0, false, nil // 分支不存在（或镜像在读的同时被删）
	}
	sha = strings.TrimSpace(string(res.out))
	if !shaRe.MatchString(sha) {
		return "", 0, false, fmt.Errorf("git rev-parse: 输出不是提交哈希：%q", sha)
	}
	return sha, readAt, true, nil
}

// BaselineCompatible 报告从 oldSHA 到 newSHA 能否在 oldSHA 的快照上增量刷新：oldSHA 是 newSHA 的祖先（含相等），且两者之间
// setupinputs.Files 没有任何差异（diff-tree 比较树条目，内容、可执行位、符号链接目标、增删都算）。托管仓库与镜像
// 同在 s.dir，两种来源一样判断。仓库不存在、提交不合法、对象缺失或判断不了时返回 (false, nil)——按不兼容处理，
// 与 orbd fastForward 判断不了时一律当作非快进一致；只有 git 无法运行（不可用、启动失败、超时、取消）才返回 err。
func (s *Service) BaselineCompatible(ctx context.Context, projectID, oldSHA, newSHA string) (bool, error) {
	if !shaRe.MatchString(oldSHA) || !shaRe.MatchString(newSHA) {
		return false, nil
	}
	if s.reason != "" {
		return false, errUnavailable
	}
	dir := s.dir(projectID)
	if !exists(dir) {
		return false, nil
	}
	// 退出码 0 = oldSHA 是 newSHA 的祖先（相等也算）；1 = 不是（回滚或分叉）；其它（对象缺失、不是提交）= 判断不了
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: 512}, "merge-base", "--is-ancestor", "--end-of-options", oldSHA, newSHA)
	if err != nil {
		return false, err
	}
	if res.code != 0 {
		return false, nil
	}
	// 退出码 0 = 没有差异；1 = 有差异；其它 = 判断不了
	args := append([]string{"diff-tree", "-r", "--quiet", "--no-renames", oldSHA, newSHA, "--"}, setupinputs.Files...)
	res, err = s.git(ctx, gitRun{dir: dir, read: true, limit: 512}, args...)
	if err != nil {
		return false, err
	}
	return res.code == 0, nil
}
