package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// PR 的 CI 现状按（槽位、仓库、编号）共享：github_ci_wait 每 45 秒重开一次长轮询，若每次调用都现查，一个等待者每小时要发
// 上千个请求，几个线程同时等就会用完账号 5000 次/小时的核心额度。这里把最近一次现状与下次兜底现查的时刻留在各次调用之间，
// 多个等待者共用；只有收到 CI / PR 事件、到了兜底时刻，或调用方要求最新结果时才请求 GitHub，且请求都带 ETag（304 不计额度）。

const (
	// ciPollInterval 是没有事件时的兜底现查间隔（每次 4 个请求：PR、检查运行、提交状态、Actions 运行）。
	ciPollInterval = 120 * time.Second
	// ciRecheckInterval 是事件触发的现查之后、以及还没有任何检查时的现查间隔：check_suite 事件到达时 Actions 运行列表
	// 可能还没更新；检查刚建立时则没有事件（仓库 webhook 只收得到 check_suite 的 completed）。
	ciRecheckInterval = 20 * time.Second
	// ciSharedTTL 是没有调用在用的现状保留多久。
	ciSharedTTL = 10 * time.Minute
)

// codeRateLimited 是 GitHub 额度用尽时 CI 工具的错误码，错误另带恢复时刻（Error.RetryAt）。
const codeRateLimited = "github_rate_limited"

type ciSharedKey struct {
	slot   string
	repoID int64
	number int64
}

// ciShared 是一个 PR 的共享现状。sem 与 etags 之外的字段受 Service.mu 保护。
type ciShared struct {
	// sem 串行化对 GitHub 的现查（容量 1），持有者独占 etags。
	sem   chan struct{}
	etags map[string]ciCached

	refs int
	used time.Time

	snap    ciSnapshot
	started uint64 // 已开始的现查次数
	snapSeq uint64 // snap 出自第几次现查；0 = 还没有
	next    time.Time

	// events 是收到的事件数，seen 是 snap 已反映的事件数；wake 在事件到达时关闭并换新。
	events, seen uint64
	wake         chan struct{}
}

// ciCached 是一个接口上次的 ETag 与解码后的响应（只读，各次现状共用）。
type ciCached struct {
	etag string
	val  any
}

// ciEtags 是一次现查的 ETag 读写集：prev 是上次的，next 收集这次用到的（换了头提交的旧路径随之丢弃）。
type ciEtags struct{ prev, next map[string]ciCached }

// ciGet 以槽位 slot 的令牌 GET path 并解码；c 非 nil 时带上次的 ETag，回 304 则返回上次的结果。
func ciGet[T any](ctx context.Context, s *Service, slot, path string, c *ciEtags) (T, error) {
	var out T
	req, err := s.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return out, err
	}
	var prev ciCached
	if c != nil {
		if prev = c.prev[path]; prev.etag != "" {
			req.Header.Set("If-None-Match", prev.etag)
		}
	}
	h, err := s.send(slot, req, &out)
	if prev.etag != "" && isStatus(err, http.StatusNotModified) {
		c.next[path] = prev
		return prev.val.(T), nil
	}
	if err != nil {
		return out, err
	}
	if etag := h.Get("ETag"); c != nil && etag != "" {
		c.next[path] = ciCached{etag: etag, val: out}
	}
	return out, nil
}

// acquireCI 取得（没有时建立）tgt 的共享现状；用完须 releaseCI。顺带清掉久未使用的。
func (s *Service) acquireCI(tgt ciTarget) *ciShared {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, e := range s.ciShared {
		if e.refs == 0 && now.Sub(e.used) > ciSharedTTL {
			delete(s.ciShared, k)
		}
	}
	key := ciSharedKey{tgt.slot, tgt.repoID, tgt.number}
	e := s.ciShared[key]
	if e == nil {
		if s.ciShared == nil {
			s.ciShared = map[ciSharedKey]*ciShared{}
		}
		e = &ciShared{sem: make(chan struct{}, 1), wake: make(chan struct{})}
		s.ciShared[key] = e
	}
	e.refs++
	return e
}

func (s *Service) releaseCI(e *ciShared) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.refs--
	e.used = s.now()
}

// notifyCI 标记仓库 repoID 上 match 命中的共享现状已过时，并唤醒等它的长轮询。没有调用在用时也标记，下一次调用会现查。
func (s *Service) notifyCI(repoID int64, match func(number int64, sha string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.ciShared {
		if k.repoID == repoID && match(k.number, e.snap.d.HeadSHA) {
			e.events++
			close(e.wake)
			e.wake = make(chan struct{})
		}
	}
}

// notifyCICommit 在提交 sha 的 CI 有变化（check_suite / status 事件）时调用；还不知道头提交的现状一并标记。
func (s *Service) notifyCICommit(repoID int64, sha string) {
	s.notifyCI(repoID, func(_ int64, head string) bool { return head == "" || head == sha })
}

// notifyCIPull 在 PR 本身有变化（推送、关闭、合并等 pull_request 事件）时调用。
func (s *Service) notifyCIPull(repoID, number int64) {
	s.notifyCI(repoID, func(n int64, _ string) bool { return n == number })
}

// refreshCI 返回共享现状，过时时先现查。fresh 为真时只接受本次调用之后才开始的现查；否则没有新事件、
// 也没到兜底时刻就直接用现有的。next 是下次兜底现查的时刻。
func (s *Service) refreshCI(ctx context.Context, e *ciShared, tgt ciTarget, fresh bool) (snap ciSnapshot, next time.Time, err error) {
	s.mu.Lock()
	asked := e.started
	s.mu.Unlock()
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		return snap, next, ctx.Err()
	}
	defer func() { <-e.sem }()

	s.mu.Lock()
	now := s.now()
	if e.snapSeq > 0 && (e.snapSeq > asked || !fresh && e.events == e.seen && now.Before(e.next)) {
		defer s.mu.Unlock()
		return e.snap, e.next, nil
	}
	if until := s.quotaUntil[tgt.slot]; now.Before(until) {
		s.mu.Unlock()
		return snap, next, &ghError{Kind: kindRateLimited, Status: http.StatusForbidden, Msg: "API rate limit exceeded", RetryAt: until}
	}
	e.started++
	seq, events := e.started, e.events
	byEvent := e.snapSeq > 0 && events != e.seen
	s.mu.Unlock()

	c := &ciEtags{prev: e.etags, next: map[string]ciCached{}}
	if snap, err = s.fetchCI(ctx, tgt, c); err != nil {
		return snap, next, err
	}
	e.etags = c.next

	every := ciPollInterval
	if byEvent || snap.d.Counts.Total == 0 {
		every = ciRecheckInterval
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e.snap, e.snapSeq, e.seen, e.next = snap, seq, events, s.now().Add(every)
	return snap, e.next, nil
}

// ciSnapshot 现查 PR 的 CI 现状（经共享现状，带 ETag；与同时进行的其它现查合并）。
func (s *Service) ciSnapshot(ctx context.Context, tgt ciTarget) (ciSnapshot, error) {
	e := s.acquireCI(tgt)
	defer s.releaseCI(e)
	snap, _, err := s.refreshCI(ctx, e, tgt, true)
	return snap, err
}

// ciWait 取一次现状；since 等于它的 version、PR 仍打开且 CI 还没结束时等到有变化、wait 用完或 ctx 取消。
// 没给 since 时总是现查；给了时先用共享现状，因此重开长轮询本身不产生请求。
func (s *Service) ciWait(ctx context.Context, tgt ciTarget, since string, wait time.Duration) (ciSnapshot, error) {
	if since == "" {
		return s.ciSnapshot(ctx, tgt)
	}
	e := s.acquireCI(tgt)
	defer s.releaseCI(e)
	deadline := s.now().Add(wait)
	for {
		// 先取唤醒通道再看现状：之后到达的事件一定能唤醒它
		s.mu.Lock()
		wake := e.wake
		s.mu.Unlock()
		snap, next, err := s.refreshCI(ctx, e, tgt, false)
		if err != nil {
			return snap, err
		}
		now := s.now()
		left := deadline.Sub(now)
		if snap.d.Version != since || snap.d.PRState != "open" || !snap.running() || left <= 0 {
			return snap, nil
		}
		tick := make(chan struct{}, 1)
		stop := s.cfg.AfterFunc(min(next.Sub(now), left), func() { tick <- struct{}{} })
		select {
		case <-wake:
		case <-tick:
		case <-ctx.Done():
			stop()
			return snap, ctx.Err()
		}
		stop()
	}
}

// noteQuota 按一次响应更新槽位的核心额度闸门：限流时记下恢复时刻，请求成功即解除（额度已重置或换了账号）。
func (s *Service) noteQuota(slot string, h http.Header, ge *ghError) {
	if r := h.Get("X-RateLimit-Resource"); r != "" && r != "core" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case ge == nil:
		delete(s.quotaUntil, slot)
	case ge.Kind == kindRateLimited:
		if s.quotaUntil == nil {
			s.quotaUntil = map[string]time.Time{}
		}
		s.quotaUntil[slot] = ge.RetryAt
	}
}

// ciToolErr 把限流错误换成带恢复时刻的领域错误，github_ci_wait 据此等到那时再继续；其余原样返回。
func ciToolErr(err error) error {
	var ge *ghError
	if errors.As(err, &ge) && ge.Kind == kindRateLimited {
		return &Error{
			Code: codeRateLimited, RetryAt: ge.RetryAt.UnixMilli(),
			Message: fmt.Sprintf("the GitHub API quota of the connected account is used up; it is available again at %s", ge.RetryAt.UTC().Format(time.RFC3339)),
		}
	}
	return err
}
