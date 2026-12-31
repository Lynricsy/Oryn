package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workstate"
)

// MaxSampledCommits 是每线程采样的提交上限。
const MaxSampledCommits = 200

// maxGitBody 是 orbd git 应答的读取上限。
const maxGitBody = 8 << 20

// commitShaRe 是合法的提交 sha：SHA-1（40 位）或 SHA-256（64 位）小写十六进制。
var commitShaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// 提交时间的可信范围：[线程创建 − commitTsBefore, 现在 + commitTsAfter]。作者时间可以早于线程（分支上已有的提交），
// 但不会早一年以上，也不会在未来。
const (
	commitTsBefore = 365 * 24 * time.Hour
	commitTsAfter  = 24 * time.Hour
)

var _ threads.Observer = (*Service)(nil)

// StateChanged 实现 threads.Observer：线程由 working / awaiting_input 转入 idle 时按线程去抖 SampleDelay 后采样提交。
// 回调在持有线程锁时调用：这里只登记计时器，采样在 Run 的循环里做。
func (s *Service) StateChanged(ev threads.StateEvent) {
	if ev.State != threads.StateIdle || (ev.Prev != threads.StateWorking && ev.Prev != threads.StateAwaitingInput) {
		return
	}
	id := ev.ThreadID
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.pending[id]; ok {
		old.stop()
	}
	s.gen++
	gen := s.gen
	stop := s.cfg.AfterFunc(s.cfg.SampleDelay, func() {
		s.mu.Lock()
		// 已被更晚的一次去抖取代：这次作废
		if p, ok := s.pending[id]; !ok || p.gen != gen {
			s.mu.Unlock()
			return
		}
		delete(s.pending, id)
		s.ready[id] = true
		s.mu.Unlock()
		s.signal()
	})
	s.pending[id] = pendingSample{gen: gen, stop: stop}
}

// InputRequested 实现 threads.Observer（不关心）。
func (s *Service) InputRequested(threads.InputEvent) {}

// InputResolved 实现 threads.Observer（不关心）。
func (s *Service) InputResolved(string, string) {}

// Seen 实现 threads.Observer（不关心）。
func (s *Service) Seen(string) {}

// TurnEnded 实现 threads.Observer（不关心）。
func (s *Service) TurnEnded(threads.TurnEvent) {}

// EntriesAppended 实现 threads.Observer（不关心）。
func (s *Service) EntriesAppended(string) {}

// drainSamples 逐个采样去抖到期的线程，直到没有可取的为止。正在采样的线程不会被另一个 worker 同时取走。
func (s *Service) drainSamples(ctx context.Context) {
	for ctx.Err() == nil {
		id, ok := s.popReady()
		if !ok {
			return
		}
		if err := s.SampleCommits(ctx, id); err != nil {
			slog.Debug("提交采样失败", "thread", id, "err", err)
		}
		s.mu.Lock()
		delete(s.sampling, id)
		again := s.ready[id] // 采样期间又到期了一次：留给下一轮
		s.mu.Unlock()
		if again {
			s.signal()
		}
	}
}

// popReady 取出一个到期且不在采样中的线程并标记为采样中；取完后还有剩余时唤醒另一个 worker，
// 使一个卡住的 orb 只占住一个 worker。
func (s *Service) popReady() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id string
	for t := range s.ready {
		if !s.sampling[t] {
			id = t
			break
		}
	}
	if id == "" {
		return "", false
	}
	delete(s.ready, id)
	s.sampling[id] = true
	for t := range s.ready {
		if !s.sampling[t] {
			s.signal()
			break
		}
	}
	return id, true
}

// signal 非阻塞地唤醒一个采样 worker。
func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// SampleCommits 读线程所在 orb 的 git 状态并整体替换 thread_commits 中该线程的行。线程须为工作线程、有 orb、
// 所属项目有仓库；orb 不可用时什么都不做（不唤醒、不计交互）。解析不出基线（或不是仓库）时只清空该线程的提交行，
// 绝不取 /git/commits——没有基线时它退化为整段 HEAD 历史。主仓库之后对 orb 上每个就绪的关联仓库（M53）再采一次，
// 只用于推送状态（不写 thread_commits）；关联仓库采样失败只记日志。
func (s *Service) SampleCommits(ctx context.Context, threadID string) error {
	if s.orbs == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	t, err := s.st.Q.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	if t.Kind != threads.KindWork || t.OrbID == nil || t.ProjectID == nil {
		return nil
	}
	p, err := s.st.Q.GetProject(ctx, *t.ProjectID)
	if err != nil {
		return err
	}
	if (p.RepoUrl == nil || *p.RepoUrl == "") && !p.Hosted {
		return nil
	}
	orbID := *t.OrbID
	if err := s.orbs.EnsureUsable(ctx, orbID, "git", false, 0); err != nil {
		return err
	}
	if err := s.sampleMain(ctx, t, deref(p.BaseBranch)); err != nil {
		return err
	}
	s.sampleLinked(ctx, threadID, orbID)
	return nil
}

// sampleMain 采样线程的主仓库：替换 thread_commits，并上报主项目的推送状态。
func (s *Service) sampleMain(ctx context.Context, t db.Thread, base string) error {
	threadID, projectID := t.ID, *t.ProjectID
	st, list, at, err := s.sampleRepo(ctx, *t.OrbID, t.Cwd, "", base)
	if err != nil {
		return err
	}
	if !st.Repo {
		if err := s.clearWork(ctx, threadID, projectID); err != nil {
			return err
		}
		return s.st.Tx(ctx, func(q *db.Queries) error { return q.DeleteThreadCommits(ctx, threadID) })
	}
	if list == nil {
		if err := s.st.Tx(ctx, func(q *db.Queries) error { return q.DeleteThreadCommits(ctx, threadID) }); err != nil {
			return err
		}
		return s.recordWork(ctx, threadID, projectID, workSample(st, nil, at))
	}
	// orbd 的应答不可信：sha 格式或时间不合法的行丢弃
	minTs := t.CreatedAt - commitTsBefore.Milliseconds()
	maxTs := s.Now() + commitTsAfter.Milliseconds()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteThreadCommits(ctx, threadID); err != nil {
			return err
		}
		dropped := 0
		for i, c := range list.Commits {
			if i == MaxSampledCommits {
				break
			}
			if !commitShaRe.MatchString(c.Sha) || c.TS < minTs || c.TS > maxTs {
				dropped++
				continue
			}
			if err := q.InsertThreadCommit(ctx, db.InsertThreadCommitParams{ThreadID: threadID, Sha: c.Sha, Ts: c.TS}); err != nil {
				return err
			}
		}
		if dropped > 0 {
			slog.Warn("丢弃不合法的提交采样", "thread", threadID, "orb", *t.OrbID, "dropped", dropped)
		}
		return nil
	})
	if err != nil {
		return err
	}
	work := workSample(st, list, at)
	if s.cfg.CommitsSampled != nil {
		s.cfg.CommitsSampled(threadID, work.Head)
	}
	return s.recordWork(ctx, threadID, projectID, work)
}

// sampleLinked 对 orb 上每个就绪、关联项目未归档的关联仓库带 mount 采样，按该项目的基线上报推送状态（M53）。
func (s *Service) sampleLinked(ctx context.Context, threadID, orbID string) {
	rows, err := s.st.Q.ListOrbRepos(ctx, orbID)
	if err != nil {
		slog.Warn("读取 orb 的关联仓库失败", "thread", threadID, "orb", orbID, "err", err)
		return
	}
	for _, r := range rows {
		if r.State != "ready" || r.ArchivedAt != nil {
			continue
		}
		st, list, at, err := s.sampleRepo(ctx, orbID, nil, r.MountName, deref(r.BaseBranch))
		if err == nil {
			if st.Repo {
				err = s.recordWork(ctx, threadID, r.ProjectID, workSample(st, list, at))
			} else {
				err = s.clearWork(ctx, threadID, r.ProjectID)
			}
		}
		if err != nil {
			slog.Warn("采样关联仓库失败", "thread", threadID, "orb", orbID, "mount", r.MountName, "err", err)
		}
	}
}

// sampleRepo 读一个仓库的 git 状态，有基线时再读基线以来的提交（list 为 nil 表示没有基线或不是仓库）；at 是读到
// 状态时的采样时间。mount 为空是主仓库（cwd 非空时是 runner 线程的工作目录，M11b），否则是关联仓库
// $HOME/workspace/linked/<mount>。
func (s *Service) sampleRepo(ctx context.Context, orbID string, cwd *string, mount, base string) (st apigen.GitStatus, list *apigen.GitCommitList, at int64, err error) {
	withRepo := func(q url.Values) url.Values {
		if base != "" {
			q.Set("base", base)
		}
		if mount != "" {
			q.Set("mount", mount)
		}
		return q
	}
	if err := s.gitGet(ctx, orbID, cwd, "/git/status", withRepo(url.Values{"scope": {"uncommitted"}}), &st); err != nil {
		return st, nil, 0, err
	}
	at = s.Now()
	if !st.Repo || st.Base == nil {
		return st, nil, at, nil
	}
	list = &apigen.GitCommitList{}
	if err := s.gitGet(ctx, orbID, cwd, "/git/commits", withRepo(url.Values{"limit": {fmt.Sprint(MaxSampledCommits)}}), list); err != nil {
		return st, nil, at, err
	}
	return st, list, at, nil
}

// workSample 由一个仓库的 git 状态、提交列表（nil = 没有基线）与采样时间得出推送状态的采样。提交数要「基线以来的全部提交」：
// 近似基线（浅克隆、无共同祖先）不算边界；时间不合法的提交照样算，那只是统计口径的过滤。sha 不合法的丢弃并按截断
// 处理（列表不完整）。
func workSample(st apigen.GitStatus, list *apigen.GitCommitList, at int64) workstate.Sample {
	work := workstate.Sample{
		Head: deref(st.Head), Branch: deref(st.Branch), Uncommitted: len(st.Files), UncommittedTruncated: st.Truncated, SampledAt: at,
	}
	if list == nil {
		return work
	}
	if !st.Base.Approximate {
		work.Boundary = st.Base.MergeBase
	}
	work.CommitsTruncated = list.Truncated || len(list.Commits) > MaxSampledCommits
	for i, c := range list.Commits {
		if i == MaxSampledCommits {
			break
		}
		if !commitShaRe.MatchString(c.Sha) {
			work.CommitsTruncated = true
			continue
		}
		work.Commits = append(work.Commits, c.Sha)
	}
	return work
}

// recordWork 把推送状态的采样交给 workstate（未配置时跳过）。
func (s *Service) recordWork(ctx context.Context, threadID, projectID string, w workstate.Sample) error {
	if s.cfg.Work == nil {
		return nil
	}
	return s.cfg.Work.Record(ctx, threadID, projectID, w)
}

// clearWork 清掉线程在项目 projectID 仓库上的推送状态（对应目录不是仓库；未配置时跳过）。
func (s *Service) clearWork(ctx context.Context, threadID, projectID string) error {
	if s.cfg.Work == nil {
		return nil
	}
	return s.cfg.Work.Clear(ctx, threadID, projectID)
}

// gitGet 经 orb 的 fs 流 GET orbd 的 git 接口并解析 JSON 应答；cwd 非空时带 X-Oryn-Workdir。
func (s *Service) gitGet(ctx context.Context, orbID string, cwd *string, path string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://orb"+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	orbs.SetWorkdir(req.Header, cwd)
	resp, err := s.orbs.Do(ctx, orbID, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGitBody))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("orbd %s: HTTP %d: %s", path, resp.StatusCode, body)
	}
	return json.Unmarshal(body, out)
}
