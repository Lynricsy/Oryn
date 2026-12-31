// Package workstate 维护线程仓库的推送状态（侧边栏「还有改动没推送」的提醒）：stats 的提交采样在线程回到 idle 后
// 上报 orb 本地的事实（HEAD、未提交文件、基线以来的提交），这里用项目的托管仓库或镜像核对 HEAD 是否已推送，
// 结论落库并随 index.patch 推给前端。项目仓库变化（镜像同步完成、托管仓库收到推送）后按缓存的采样重新核对，
// 不需要唤醒 orb；orb 冻结或删除后仍显示最后一次采样的结论。
package workstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/repos"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 推送状态（threads_work_states.state，与 API 的 ThreadWorkState.state 一致）。
const (
	StatePushed     = "pushed"
	StateUnpushed   = "unpushed"
	StatePending    = "pending"
	StateUnverified = "unverified"
)

// checkTimeout 是一次项目重新核对的总时限。
const checkTimeout = 60 * time.Second

// Sample 是一次 orb 上的采样。
type Sample struct {
	Head                 string   // 空 = HEAD 未出生
	Branch               string   // 空 = HEAD 不在分支上
	Uncommitted          int      // 相对 HEAD 有改动的文件数（含未跟踪）
	UncommittedTruncated bool     // 文件列表达到 orbd 上限
	Boundary             string   // 基线 merge-base；空 = 没有基线或只是近似
	Commits              []string // boundary..HEAD 的提交（新的在前）
	CommitsTruncated     bool     // 提交列表被截断
	SampledAt            int64    // 毫秒
}

// Repos 是核对用到的项目仓库（*repos.Service 实现）。
type Repos interface {
	HeadReach(ctx context.Context, projectID, head, boundary string, commits []string, complete bool) (repos.Reach, bool, error)
	WarmMirror(ctx context.Context, projectID string) (bool, error)
	Kick(projectID string)
}

// Publisher 把线程的最新摘要推给前端（*threads.Service 实现）。
type Publisher interface {
	Publish(ctx context.Context, threadID string)
}

// Service 核对并保存线程仓库的推送状态。
type Service struct {
	st  *store.Store
	pub Publisher

	mu    sync.Mutex
	locks threadLocks     // 每线程的核对锁（见 check）
	repos Repos           // SetRepos 之前为 nil：只能给出 unverified
	dirty map[string]bool // 待重新核对的项目
	wake  chan struct{}
}

// New 构造服务；项目仓库服务在它之后构造，经 SetRepos 接上。
func New(st *store.Store, pub Publisher) *Service {
	return &Service{st: st, pub: pub, dirty: map[string]bool{}, wake: make(chan struct{}, 1)}
}

// SetRepos 接上项目仓库服务（须在 Run 之前调用）。
func (s *Service) SetRepos(r Repos) {
	s.mu.Lock()
	s.repos = r
	s.mu.Unlock()
}

// Run 处理 ProjectChanged 排进来的重新核对，直到 ctx 取消。
func (s *Service) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		for {
			id, ok := s.popDirty()
			if !ok {
				break
			}
			if err := s.recheckProject(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("重新核对线程推送状态", "project", id, "err", err)
			}
		}
	}
}

// ProjectChanged 在项目仓库变化（镜像同步、托管仓库推送）后调用：排队重新核对项目里有采样的线程，不阻塞。
func (s *Service) ProjectChanged(projectID string) {
	s.mu.Lock()
	s.dirty[projectID] = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) popDirty() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.dirty {
		delete(s.dirty, id)
		return id, true
	}
	return "", false
}

// Record 保存一次采样、立即核对并推送线程摘要。镜像比采样旧时请求一次同步，同步完由 ProjectChanged 再核对。
func (s *Service) Record(ctx context.Context, threadID, projectID string, smp Sample) error {
	commits, err := json.Marshal(nonNil(smp.Commits))
	if err != nil {
		return err
	}
	if err := s.st.Q.UpsertThreadWorkSample(ctx, db.UpsertThreadWorkSampleParams{
		ThreadID: threadID, ProjectID: projectID, Head: optional(smp.Head), Branch: optional(smp.Branch), Uncommitted: int64(smp.Uncommitted),
		UncommittedTruncated: boolInt(smp.UncommittedTruncated), Boundary: optional(smp.Boundary),
		Commits: string(commits), CommitsTruncated: boolInt(smp.CommitsTruncated), SampledAt: smp.SampledAt,
	}); err != nil {
		return err
	}
	if _, err := s.check(ctx, threadID, projectID, true); err != nil {
		return err
	}
	s.pub.Publish(ctx, threadID)
	return nil
}

// Clear 删掉线程在项目 projectID 仓库上的推送状态（对应的目录不是仓库）；原先有状态时推送线程摘要。
func (s *Service) Clear(ctx context.Context, threadID, projectID string) error {
	key := db.GetThreadWorkStateParams{ThreadID: threadID, ProjectID: projectID}
	if _, err := s.st.Q.GetThreadWorkState(ctx, key); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.st.Q.DeleteThreadWorkState(ctx, db.DeleteThreadWorkStateParams(key)); err != nil {
		return err
	}
	s.pub.Publish(ctx, threadID)
	return nil
}

// recheckProject 用缓存的采样重新核对项目里的线程，结论变了的推送摘要。镜像比采样旧时不再强制拉取：这正是同步
// 之后的核对（镜像缺失时仍按 WarmMirror 的规则补克隆，它自带限频与失败不重试）。
func (s *Service) recheckProject(ctx context.Context, projectID string) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	rows, err := s.st.Q.ListProjectThreadWorkStates(ctx, projectID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		changed, err := s.check(ctx, row.ThreadID, projectID, false)
		if err != nil {
			return err
		}
		if changed {
			s.pub.Publish(ctx, row.ThreadID)
		}
	}
	return nil
}

// check 读出线程最新的一行采样、核对并写回结论，返回结论（state、未推送数）是否变化；只有读数时间变了时照写、
// 不算变化，免得托管仓库每次推送都把项目里全部线程推一遍。kick 时镜像比采样旧会请求一次同步。
// 同一线程的核对经 locks 串行：拉取可能在算结论与写回之间完成并触发重新核对，串行保证较晚的结论不被较早的覆盖；
// 不同线程互不等待（核对里的 git 读可能很慢），等锁随 ctx 取消。
func (s *Service) check(ctx context.Context, threadID, projectID string, kick bool) (bool, error) {
	release, err := s.locks.lock(ctx, threadID)
	if err != nil {
		return false, err
	}
	defer release()
	row, err := s.st.Q.GetThreadWorkState(ctx, db.GetThreadWorkStateParams{ThreadID: threadID, ProjectID: projectID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state, unpushed, checkedAt, err := s.verdict(ctx, row, projectID, kick)
	if err != nil {
		return false, err
	}
	changed := state != row.State || !eqPtr(unpushed, row.Unpushed)
	if !changed && eqPtr(checkedAt, row.CheckedAt) {
		return false, nil
	}
	n, err := s.st.Q.SetThreadWorkVerdict(ctx, db.SetThreadWorkVerdictParams{
		State: state, Unpushed: unpushed, CheckedAt: checkedAt, ThreadID: row.ThreadID, ProjectID: row.ProjectID, SampledAt: row.SampledAt,
	})
	return changed && n > 0, err
}

// verdict 算出一行采样的结论：线程关联的打开 / 已合并 PR 头提交等于 HEAD 时算已推送（fork PR、squash 合并后
// 分支被删）；否则看 HEAD 能否从项目仓库的分支或标签到达，到达不了时按仓库读数是否晚于采样分出 unpushed / pending。
func (s *Service) verdict(ctx context.Context, row db.ThreadWorkState, projectID string, kick bool) (state string, unpushed, checkedAt *int64, err error) {
	head := deref(row.Head)
	if head == "" {
		return StateUnverified, nil, nil, nil
	}
	n, err := s.st.Q.ThreadPullHeadMatches(ctx, db.ThreadPullHeadMatchesParams{ThreadID: row.ThreadID, Head: head})
	if err != nil {
		return "", nil, nil, err
	}
	if n > 0 {
		// PR 的头提交在 GitHub 上：依据就是这次采样本身
		at := row.SampledAt
		return StatePushed, nil, &at, nil
	}
	s.mu.Lock()
	r := s.repos
	s.mu.Unlock()
	if r == nil {
		return StateUnverified, nil, nil, nil
	}
	var commits []string
	if err := json.Unmarshal([]byte(row.Commits), &commits); err != nil {
		return "", nil, nil, err
	}
	complete := row.Boundary != nil && row.CommitsTruncated == 0
	reach, ok, err := r.HeadReach(ctx, projectID, head, deref(row.Boundary), commits, complete)
	if err != nil {
		return "", nil, nil, err
	}
	if !ok {
		// 外部仓库的镜像是惰性建的：还没有（或过期待拉）时在这里补上，拉取完成经 ProjectChanged 再核对
		busy, err := r.WarmMirror(ctx, projectID)
		if err != nil {
			return "", nil, nil, err
		}
		if busy {
			return StatePending, nil, nil, nil
		}
		return StateUnverified, nil, nil, nil
	}
	at := reach.ReadAt
	switch {
	case reach.Pushed:
		return StatePushed, nil, &at, nil
	case reach.ReadAt >= row.SampledAt:
		if reach.Unpushed > 0 {
			c := int64(reach.Unpushed)
			return StateUnpushed, &c, &at, nil
		}
		return StateUnpushed, nil, &at, nil
	default:
		if kick {
			r.Kick(projectID)
		}
		return StatePending, nil, &at, nil
	}
}

// threadLocks 是每线程的核对锁（容量 1 的 chan，等锁能随 ctx 取消），零值可用。没人持有也没人等的线程从表里删掉。
type threadLocks struct {
	mu sync.Mutex
	m  map[string]*threadLock
}

type threadLock struct {
	ch   chan struct{}
	refs int // 持有者与等待者的数目
}

// lock 等线程的核对锁：ctx 结束返回 ctx.Err()。
func (l *threadLocks) lock(ctx context.Context, threadID string) (release func(), err error) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*threadLock{}
	}
	e := l.m[threadID]
	if e == nil {
		e = &threadLock{ch: make(chan struct{}, 1)}
		l.m[threadID] = e
	}
	e.refs++
	l.mu.Unlock()
	select {
	case e.ch <- struct{}{}:
		return func() { <-e.ch; l.leave(threadID, e) }, nil
	case <-ctx.Done():
		l.leave(threadID, e)
		return nil, ctx.Err()
	}
}

func (l *threadLocks) leave(threadID string, e *threadLock) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.refs--; e.refs == 0 {
		delete(l.m, threadID)
	}
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func eqPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
