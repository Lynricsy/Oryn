package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/links/mountname"
)

// M53：关联仓库。控制面在 setup.run / resume.run / linked.apply 里下发 orb 的完整挂载清单，orbd 把每一项克隆到
// $HOME/workspace/linked/<挂载名>，并写下三样产物：~/.oryn/linked-repos.json（提示词、文件根与 git 接口读它）、
// ~/.oryn/linked-overlay.yml（工作线程 omp 的 --config 覆盖层，把成功的目录加进额外工作区根）、setup 环境里的 ORYN_LINKED_*。

// linkedEnvPrefix 是关联仓库环境变量名的前缀（见 mountname.EnvKey）。
const linkedEnvPrefix = "ORYN_LINKED_"

// linkedRecord 是 ~/.oryn/linked-repos.json 的一项（含克隆失败的项）。
type linkedRecord struct {
	Mount      string `json:"mount"`
	Path       string `json:"path"`
	ProjectID  string `json:"projectId"`
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	BaseBranch string `json:"baseBranch"`
	Note       string `json:"note"`
	Ok         bool   `json:"ok"`
	Error      string `json:"error"`
}

func (r *Runtime) linkedRoot() string { return filepath.Join(r.home, "workspace", "linked") }

func (r *Runtime) linkedReposPath() string {
	return filepath.Join(r.home, ".oryn", "linked-repos.json")
}

func (r *Runtime) linkedOverlayPath() string {
	return filepath.Join(r.home, ".oryn", "linked-overlay.yml")
}

// linkedMountDir 是挂载名对应的目录；挂载名不合规时返回空串。
func (r *Runtime) linkedMountDir(mount string) string {
	if !mountname.Valid(mount) {
		return ""
	}
	return filepath.Join(r.linkedRoot(), mount)
}

// readLinkedRecords 读 ~/.oryn/linked-repos.json；文件不存在或读不懂时为空。
func (r *Runtime) readLinkedRecords() []linkedRecord {
	b, err := os.ReadFile(r.linkedReposPath())
	if err != nil {
		return nil
	}
	var recs []linkedRecord
	if json.Unmarshal(b, &recs) != nil {
		return nil
	}
	return recs
}

// readyLinkedMounts 是克隆成功且检出仍在的关联仓库，按挂载名排序。
func (r *Runtime) readyLinkedMounts() []apigen.FsLinkedRoot {
	var out []apigen.FsLinkedRoot
	for _, rec := range r.readLinkedRecords() {
		dir := r.linkedMountDir(rec.Mount)
		if !rec.Ok || dir == "" || !hasCheckout(dir) {
			continue
		}
		out = append(out, apigen.FsLinkedRoot{MountName: rec.Mount, Path: dir})
	}
	slices.SortFunc(out, func(a, b apigen.FsLinkedRoot) int { return strings.Compare(a.MountName, b.MountName) })
	return out
}

// applyLinkedRepos 按清单逐项准备关联仓库（种子移到基线最新提交后转为挂载；其它已有检出只跟随 origin 改名，不 fetch、
// 不改检出；否则克隆），删掉清单没用到、也不在 keep（本次参数的 linkedSeeds）里的种子，然后写下三样产物。env 是本次
// 脚本的环境：成功项的 ORYN_LINKED_* 写进它，供随后的 resume 脚本使用。单项失败只记在该项结果里，不让 setup 失败。
// 调用方持有 setup 互斥。
func (r *Runtime) applyLinkedRepos(ctx context.Context, lg *setupLogger, env map[string]string, list, keep []apigen.LinkCtlLinkedRepo) []apigen.LinkCtlLinkedRepoResult {
	results := make([]apigen.LinkCtlLinkedRepoResult, 0, len(list))
	recs := make([]linkedRecord, 0, len(list))
	seeds := r.readLinkedSeeds()
	hadSeeds := len(seeds) > 0
	for _, it := range list {
		var seed *linkedSeed
		if s, ok := seeds[it.Mount]; ok {
			seed = &s
			delete(seeds, it.Mount)
		}
		res, rec := r.applyLinkedRepo(ctx, lg, env, it, seed)
		results = append(results, res)
		recs = append(recs, rec)
	}
	if hadSeeds {
		if err := r.writeLinkedSeeds(r.dropLinkedSeeds(lg, seeds, keep)); err != nil {
			lg.system(apigen.Clone, "warning: write linked repository seeds: "+err.Error())
		}
	}
	if err := r.writeLinkedArtifacts(recs); err != nil {
		lg.system(apigen.Clone, "warning: write linked repository state: "+err.Error())
		r.log.Warn("write linked repository state failed", "err", err)
	}
	r.envMu.Lock()
	if r.setupEnv == nil {
		r.setupEnv = map[string]string{}
	}
	for _, m := range []map[string]string{r.setupEnv, env} {
		maps.DeleteFunc(m, func(k, _ string) bool { return strings.HasPrefix(k, linkedEnvPrefix) })
	}
	for _, rec := range recs {
		if rec.Ok {
			k := mountname.EnvKey(rec.Mount)
			r.setupEnv[k], env[k] = rec.Path, rec.Path
		}
	}
	r.envMu.Unlock()
	return results
}

// applyLinkedRepo 准备清单里的一项（见 applyLinkedRepos）；seed 是同一挂载名上的种子（没有时为 nil）。
func (r *Runtime) applyLinkedRepo(ctx context.Context, lg *setupLogger, env map[string]string, it apigen.LinkCtlLinkedRepo, seed *linkedSeed) (apigen.LinkCtlLinkedRepoResult, linkedRecord) {
	res := apigen.LinkCtlLinkedRepoResult{Mount: it.Mount}
	rec := linkedRecord{
		Mount: it.Mount, ProjectID: it.ProjectID, Name: it.Name,
		Repo: strOr(it.Repo), BaseBranch: strOr(it.BaseBranch), Note: strOr(it.Note),
	}
	failItem := func(msg string) (apigen.LinkCtlLinkedRepoResult, linkedRecord) {
		lg.system(apigen.Clone, fmt.Sprintf("linked repository %q: %s", it.Mount, msg))
		res.Error, rec.Error = new(msg), msg
		return res, rec
	}
	dir := r.linkedMountDir(it.Mount)
	if dir == "" {
		return failItem("invalid mount name")
	}
	rec.Path = dir
	switch {
	case seed != nil && seed.ProjectID == it.ProjectID && hasCheckout(dir):
		// 种子（项目快照或预热池带来的检出，agent 从未碰过）：移到基线最新提交，省掉整个克隆。
		lg.system(apigen.Clone, fmt.Sprintf("linked repository %s: mounting the prepared checkout at %s", it.Mount, dir))
		if err := r.updateLinked(ctx, lg, env, dir, it); err != nil {
			res.LfsError = new(err.Error())
		}
	case seed == nil && hasCheckout(dir):
		// 已有检出（此前的运行或导入的工作区归档）：只跟随仓库改名，不动 agent 的工作。
		r.followOrigin(ctx, dir, &apigen.LinkCtlSetupRepo{URL: it.URL, PreviousUrls: it.PreviousUrls})
		lg.system(apigen.Clone, fmt.Sprintf("linked repository %s: checkout present at %s; skipped clone", it.Mount, dir))
	default:
		// 没有检出、上次克隆中断的残留，或换了项目的旧种子：重新克隆。
		if err := r.cloneLinked(ctx, lg, env, dir, it); err != nil {
			return failItem(err.Error())
		}
		if err := r.lfsPull(ctx, lg, dir, envList(env)); err != nil {
			res.LfsError = new(err.Error())
		}
	}
	res.Ok, rec.Ok = true, true
	if h := r.gitRev(ctx, dir, envList(env), "HEAD"); h != "" {
		res.Head = new(h)
	}
	return res, rec
}

// writeLinkedArtifacts 原子写 linked-repos.json 与覆盖层：覆盖层把成功项加进 omp 的额外工作区根，没有成功项时为 {}。
func (r *Runtime) writeLinkedArtifacts(recs []linkedRecord) error {
	b, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(r.linkedReposPath(), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return writeFileAtomic(r.linkedOverlayPath(), linkedOverlay(recs), 0o644)
}

// linkedOverlay 是 omp 覆盖层的内容。路径写成 JSON 字符串（YAML 的双引号标量），任何字符都不会改变结构。
func linkedOverlay(recs []linkedRecord) []byte {
	var sb strings.Builder
	for _, rec := range recs {
		if !rec.Ok {
			continue
		}
		if sb.Len() == 0 {
			sb.WriteString("workspace:\n  additionalDirectories:\n")
		}
		q, _ := json.Marshal(rec.Path)
		sb.WriteString("    - ")
		sb.Write(q)
		sb.WriteByte('\n')
	}
	if sb.Len() == 0 {
		return []byte("{}\n")
	}
	return []byte(sb.String())
}

// ensureLinkedOverlay 保证覆盖层文件存在（omp 对缺失的 --config 文件启动失败）；已有时不动。
func (r *Runtime) ensureLinkedOverlay() (string, error) {
	p := r.linkedOverlayPath()
	if _, err := os.Stat(p); err == nil {
		return p, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return p, writeFileAtomic(p, []byte("{}\n"), 0o644)
}

// runLinkedApply 实现 linked.apply：在 setup 互斥下写 git 出站配置（只追加，不清旧条目）后执行关联仓库步骤；
// 不跑任何脚本，不改记住的 setup 参数（工作目录、脚本、身份）。
func (r *Runtime) runLinkedApply(ctx context.Context, p apigen.LinkCtlSetupRunParams) (apigen.LinkCtlLinkedApplyResult, error) {
	if err := r.acquireSetup(ctx); err != nil {
		return apigen.LinkCtlLinkedApplyResult{}, ctlErr("failed", "%v", err)
	}
	defer r.releaseSetup()
	lg, closeLog, err := r.openLogger("setup.log", nil)
	if err != nil {
		return apigen.LinkCtlLinkedApplyResult{}, ctlErr("failed", "%v", err)
	}
	defer closeLog()
	env := r.baseEnv()
	maps.Copy(env, p.Env)
	if cerr := r.writeGitEgress(ctx, lg, env, p.GitHosts, false); cerr != nil {
		lg.system(apigen.Git, "error: "+cerr.Message)
		return apigen.LinkCtlLinkedApplyResult{}, cerr
	}
	return apigen.LinkCtlLinkedApplyResult{LinkedRepos: r.applyLinkedRepos(ctx, lg, env, p.LinkedRepos, p.LinkedSeeds)}, nil
}
