package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 关联仓库的种子：项目缺省挂载的关联仓库，由还没有线程的池 orb（预构建、预热）在 setup 脚本之前克隆，随项目快照与
// 预热池提前就位，免得每条新线程都从远端完整克隆一遍。种子只记在 ~/.oryn/linked-seeds.json，不写进 linked-repos.json，
// 不进 agent 的工作区根；线程的挂载清单到达时（applyLinkedRepos）才定下来：清单里有的移到基线最新提交后转为挂载，
// 清单里没有、也不在本次保留之列的删除。种子从不承载 agent 的工作：转为挂载之前 agent 没有在这台 orb 上运行过。

// linkedSeed 是 linked-seeds.json 的一项（键是挂载名）。
type linkedSeed struct {
	ProjectID string `json:"projectId"`
}

func (r *Runtime) linkedSeedsPath() string {
	return filepath.Join(r.home, ".oryn", "linked-seeds.json")
}

// readLinkedSeeds 读种子记录；文件不存在或读不懂时为空。
func (r *Runtime) readLinkedSeeds() map[string]linkedSeed {
	seeds := map[string]linkedSeed{}
	b, err := os.ReadFile(r.linkedSeedsPath())
	if err != nil {
		return seeds
	}
	if json.Unmarshal(b, &seeds) != nil {
		return map[string]linkedSeed{}
	}
	return seeds
}

// writeLinkedSeeds 原子写种子记录；没有种子时删除文件。
func (r *Runtime) writeLinkedSeeds(seeds map[string]linkedSeed) error {
	if len(seeds) == 0 {
		if err := os.Remove(r.linkedSeedsPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(seeds, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(r.linkedSeedsPath(), append(b, '\n'), 0o644)
}

// cloneLinked 把 it 克隆到 dir：先删掉残留（上次克隆中断，或项目已变的旧种子；git clone 不接受非空目标目录）。
// 检出时不下载 LFS 对象，由调用方随后 lfsPull。
func (r *Runtime) cloneLinked(ctx context.Context, lg *setupLogger, env map[string]string, dir string, it apigen.LinkCtlLinkedRepo) error {
	if _, err := os.Lstat(dir); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove leftover directory: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(r.linkedRoot(), 0o755); err != nil {
		return err
	}
	args := []string{"clone"}
	if it.Shallow {
		args = append(args, "--depth", "1")
	}
	if b := strOr(it.Branch); b != "" {
		args = append(args, "--branch", b)
	}
	args = append(args, "--", it.URL, dir)
	cctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	if err := lg.run(cctx, apigen.Clone, r.home, skipSmudge(env), "git", args...); err != nil {
		return fmt.Errorf("git clone: %w", err)
	}
	return nil
}

// updateLinked 把已有检出 dir 跟随 origin 改名后移到 it 的基线最新提交（与 repo.update 同一套 fetch / 快进规则），
// 再取 LFS 对象；返回 LFS 的错误。fetch 或移动失败只记日志，沿用当前检出。
func (r *Runtime) updateLinked(ctx context.Context, lg *setupLogger, env map[string]string, dir string, it apigen.LinkCtlLinkedRepo) error {
	r.followOrigin(ctx, dir, &apigen.LinkCtlSetupRepo{URL: it.URL, PreviousUrls: it.PreviousUrls})
	repo := &apigen.LinkCtlSetupRepo{URL: it.URL, Branch: it.Branch, Shallow: it.Shallow}
	label := "linked repository " + it.Mount + " update"
	if head, fetched, ff, moved := r.moveToBaseline(ctx, lg, label, dir, skipSmudge(env), repo); moved {
		lg.system(apigen.Git, fmt.Sprintf("%s: %s -> %s (fast-forward: %t)", label, shortRev(head), shortRev(fetched), ff))
	}
	return r.lfsPull(ctx, lg, dir, envList(env))
}

// seedLinkedRepos 是 setup.run 在 setup 脚本之前的种子步骤：缺的种子克隆，已有的种子在 update（repo.update）时移到
// 基线最新提交。已有、却不是种子的检出（挂载过的关联仓库）不动。失败只记日志，不让 setup 失败——没就位的种子到挂载时
// 照常克隆。这里不删除任何种子：线程的清单才决定去留（applyLinkedRepos）。调用方持有 setup 互斥。
func (r *Runtime) seedLinkedRepos(ctx context.Context, lg *setupLogger, env map[string]string, list []apigen.LinkCtlLinkedRepo, update bool) {
	if len(list) == 0 {
		return
	}
	seeds := r.readLinkedSeeds()
	changed := false
	for _, it := range list {
		dir := r.linkedMountDir(it.Mount)
		if dir == "" {
			lg.system(apigen.Clone, fmt.Sprintf("linked repository seed %q: invalid mount name", it.Mount))
			continue
		}
		s, isSeed := seeds[it.Mount]
		switch {
		case isSeed && s.ProjectID == it.ProjectID && hasCheckout(dir):
			if update {
				if err := r.updateLinked(ctx, lg, env, dir, it); err != nil {
					lg.system(apigen.Git, fmt.Sprintf("linked repository seed %s: %v", it.Mount, err))
				}
			} else {
				lg.system(apigen.Clone, fmt.Sprintf("linked repository seed %s: present at %s", it.Mount, dir))
			}
			continue
		case !isSeed && hasCheckout(dir):
			lg.system(apigen.Clone, fmt.Sprintf("linked repository seed %s: %s holds a mounted checkout; left as is", it.Mount, dir))
			continue
		}
		if err := r.cloneLinked(ctx, lg, env, dir, it); err != nil {
			lg.system(apigen.Clone, fmt.Sprintf("linked repository seed %s: %v", it.Mount, err))
			if isSeed {
				delete(seeds, it.Mount)
				changed = true
			}
			continue
		}
		if err := r.lfsPull(ctx, lg, dir, envList(env)); err != nil {
			lg.system(apigen.Git, fmt.Sprintf("linked repository seed %s: %v", it.Mount, err))
		}
		seeds[it.Mount] = linkedSeed{ProjectID: it.ProjectID}
		changed = true
	}
	if changed {
		if err := r.writeLinkedSeeds(seeds); err != nil {
			lg.system(apigen.Clone, "warning: write linked repository seeds: "+err.Error())
		}
	}
}

// dropLinkedSeeds 删除 rest 里不在 keep 之列的种子目录，并把种子记录改写为留下的那些（rest 是挂载清单没有用到的种子）。
func (r *Runtime) dropLinkedSeeds(lg *setupLogger, rest map[string]linkedSeed, keep []apigen.LinkCtlLinkedRepo) map[string]linkedSeed {
	for m, s := range rest {
		if slices.ContainsFunc(keep, func(it apigen.LinkCtlLinkedRepo) bool { return it.Mount == m && it.ProjectID == s.ProjectID }) {
			continue
		}
		delete(rest, m)
		dir := r.linkedMountDir(m)
		if dir == "" {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			lg.system(apigen.Clone, fmt.Sprintf("warning: remove unused linked repository seed %s: %v", m, err))
			continue
		}
		lg.system(apigen.Clone, fmt.Sprintf("linked repository seed %s: not mounted; removed %s", m, dir))
	}
	return rest
}

// forgetLinkedSeeds 把 mounts 从种子记录里去掉（工作区归档导入的检出取代了种子，之后不能再按种子移动或删除）。
func (r *Runtime) forgetLinkedSeeds(mounts []string) error {
	seeds := r.readLinkedSeeds()
	n := len(seeds)
	for _, m := range mounts {
		delete(seeds, m)
	}
	if len(seeds) == n {
		return nil
	}
	return r.writeLinkedSeeds(seeds)
}
