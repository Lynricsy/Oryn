// Package jobs 是控制面侧的 provider 任务队列（计划 C1）：入队、长轮询认领、完成上报、
// 认领租约过期重排（attempt 上限 3）与 provider 单实例租约，并提供 /provider/v1/* 的 HTTP 处理器。
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 任务操作（与 apigen.JobOp 取值一致）。
const (
	OpSpawn          = "spawn"
	OpPause          = "pause"
	OpSnapshot       = "snapshot"
	OpDelete         = "delete"
	OpDeleteSnapshot = "delete_snapshot"
	OpSetNetwork     = "set_network"
	OpResize         = "resize"
)

// 任务状态。
const (
	StateQueued    = "queued"
	StateClaimed   = "claimed"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
)

const (
	// ProviderLease 是 provider 实例租约时长（hello / claim 时续租）。
	ProviderLease = 45 * time.Second
	// DefaultClaimLease 是任务认领租约：超过即视为本次尝试失败并重排。
	DefaultClaimLease = 6 * time.Minute
	// DefaultMaxAttempts 是单个任务的最大尝试次数。
	DefaultMaxAttempts = 3
	// DefaultRetryDelay 是第一次失败之后隔多久再试，之后每次是上一次的 4 倍：马上连试三次，供应端几秒的抖动就会把次数用完。
	DefaultRetryDelay = 2 * time.Second
	// MaxOutputBytes 是保存的任务输出尾部上限。
	MaxOutputBytes = 64 << 10
	// MaxClaimWait 是单次长轮询的最长等待。
	MaxClaimWait  = 60 * time.Second
	sweepInterval = 15 * time.Second
	// DefaultRetention 是终态任务的保留时长：之后分批回收（Prune），认领与启动对账不再随历史无限增长。
	DefaultRetention = 7 * 24 * time.Hour
	// pruneInterval 是终态回收的周期；pruneBatch 是一条 DELETE 的行数，pruneMaxBatches 是一轮的批数上限
	// （一轮至多 5,000 行；批间归还 SQLite 唯一连接，积压由后续几轮消化）。
	pruneInterval   = 10 * time.Minute
	pruneBatch      = 200
	pruneMaxBatches = 25
)

// ErrNotFound 表示任务不存在或不属于该 provider。
var ErrNotFound = errors.New("jobs: not found")

// ErrNotClaimed 表示任务当前不处于 claimed 状态（已被重排或已完成）。
var ErrNotClaimed = errors.New("jobs: job is not claimed")

// Hooks 是任务生命周期回调。均在状态写库成功后同步调用，实现方应尽快返回。
type Hooks struct {
	// OnClaimed 在任务被 provider 认领后调用（每次尝试一次；应答没有到达、同一次认领再给一遍时也会再调用）。
	OnClaimed func(ctx context.Context, job db.Job)
	// OnPutOff 在暂时查不到机器、任务放回去稍后再试时调用。
	OnPutOff func(ctx context.Context, job db.Job)
	// MakeRoom 在 provider 没有名额启动 orb 时调用：腾出名额（或已经在腾）时返回 true，任务稍后再试；返回 false 时任务失败。
	MakeRoom func(ctx context.Context, job db.Job) bool
	// OnFinished 在任务进入终态（succeeded / failed）后调用一次。
	OnFinished func(ctx context.Context, job db.Job, ok bool)
}

// Queue 是任务队列。
type Queue struct {
	st     *store.Store
	leases leaseBook

	// Now 返回当前时间（测试可替换）。
	Now func() time.Time
	// ClaimLease 是认领租约时长。
	ClaimLease time.Duration
	// MaxAttempts 是最大尝试次数；RetryDelay 见 DefaultRetryDelay。
	MaxAttempts int
	RetryDelay  time.Duration
	// Retention 是终态任务的保留时长（Prune）。
	Retention time.Duration

	hooksMu sync.RWMutex
	hooks   Hooks

	// MinFreeBytes 返回 provider 的磁盘至少留出的空间，随 spawn 任务下发（nil = 由 provider 取缺省值）。
	MinFreeBytes func() int64

	// hookAfterAuth（仅测试）在 /provider/v1/hello 与 claim 完成鉴权、尚未处理租约时调用。
	hookAfterAuth func()

	mu      sync.Mutex
	signals map[string]chan struct{} // providerID → 有新任务时关闭并替换
	waiters map[string][]chan db.Job // jobID → 等待终态的调用方

	// fs 是停机 orb 的只读文件中继（纯内存，与任务表无关）。
	fs *FSRelay

	// stopping 在 StopWaiting 之后结束。
	stopping context.Context
	stop     context.CancelFunc
}

// New 创建队列。回调用 SetHooks 设置（orbs 服务构造时注册）。
func New(st *store.Store) *Queue {
	stopping, stop := context.WithCancel(context.Background())
	return &Queue{
		stopping:    stopping,
		stop:        stop,
		st:          st,
		Now:         time.Now,
		ClaimLease:  DefaultClaimLease,
		MaxAttempts: DefaultMaxAttempts,
		RetryDelay:  DefaultRetryDelay,
		Retention:   DefaultRetention,
		signals:     map[string]chan struct{}{},
		waiters:     map[string][]chan db.Job{},
		fs:          NewFSRelay(),
	}
}

// StopWaiting 让正在等任务的长轮询立刻以「没有任务」返回：控制面停机要等请求处理完，不必陪着它们等满 30 秒。
func (q *Queue) StopWaiting() { q.stop() }

// SetHooks 设置回调。
func (q *Queue) SetHooks(h Hooks) {
	q.hooksMu.Lock()
	q.hooks = h
	q.hooksMu.Unlock()
}

func (q *Queue) getHooks() Hooks {
	q.hooksMu.RLock()
	defer q.hooksMu.RUnlock()
	return q.hooks
}

func (q *Queue) nowMs() int64 { return q.Now().UnixMilli() }

// Enqueue 为 provider 入队一个任务；params 序列化为 JSON 对象（nil = {}）。
func (q *Queue) Enqueue(ctx context.Context, providerID, orbID, op string, params any) (db.Job, error) {
	job, err := q.EnqueueTx(ctx, q.st.Q, q.nowMs(), providerID, orbID, op, params)
	if err != nil {
		return db.Job{}, err
	}
	q.Signal(providerID)
	return job, nil
}

// EnqueueTx 在调用方的事务 tx 中入队（created_at = now），用于把状态变化与它需要的任务一起提交。
// 事务提交后调用方须调用 Signal(providerID) 唤醒长轮询。
func (q *Queue) EnqueueTx(ctx context.Context, tx *db.Queries, now int64, providerID, orbID, op string, params any) (db.Job, error) {
	raw := []byte("{}")
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return db.Job{}, fmt.Errorf("jobs: encode params: %w", err)
		}
		raw = b
	}
	var orbRef *string
	if orbID != "" {
		orbRef = &orbID
	}
	id := ids.New("job")
	if err := tx.CreateJob(ctx, db.CreateJobParams{
		ID: id, ProviderID: providerID, OrbID: orbRef, Op: op, Params: string(raw), CreatedAt: now,
	}); err != nil {
		return db.Job{}, fmt.Errorf("jobs: enqueue %s: %w", op, err)
	}
	job, err := tx.GetJob(ctx, id)
	if err != nil {
		return db.Job{}, err
	}
	slog.Debug("任务入队", "job", id, "op", op, "orb", orbID, "provider", providerID)
	return job, nil
}

// Wait 阻塞到任务进入终态并返回最终记录。
func (q *Queue) Wait(ctx context.Context, jobID string) (db.Job, error) {
	ch := make(chan db.Job, 1)
	q.mu.Lock()
	q.waiters[jobID] = append(q.waiters[jobID], ch)
	q.mu.Unlock()
	defer q.removeWaiter(jobID, ch)

	job, err := q.st.Q.GetJob(ctx, jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Job{}, ErrNotFound
	}
	if err != nil {
		return db.Job{}, err
	}
	if terminal(job.State) {
		return job, nil
	}
	select {
	case job := <-ch:
		return job, nil
	case <-ctx.Done():
		return db.Job{}, ctx.Err()
	}
}

func (q *Queue) removeWaiter(jobID string, ch chan db.Job) {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.waiters[jobID]
	for i, c := range list {
		if c == ch {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(q.waiters, jobID)
	} else {
		q.waiters[jobID] = list
	}
}

func terminal(state string) bool { return state == StateSucceeded || state == StateFailed }

// Signal 唤醒该 provider 的长轮询。
func (q *Queue) Signal(providerID string) {
	q.mu.Lock()
	if ch, ok := q.signals[providerID]; ok {
		close(ch)
		delete(q.signals, providerID)
	}
	q.mu.Unlock()
}

// signalChan 返回该 provider 当前的唤醒通道。
func (q *Queue) signalChan(providerID string) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	ch, ok := q.signals[providerID]
	if !ok {
		ch = make(chan struct{})
		q.signals[providerID] = ch
	}
	return ch
}

// claimOne 认领该 provider 最早的可执行任务（同一 orb 的任务串行、按入队顺序）；没有时返回 (_, false, nil)。
// 带 key 的请求先看这个 key 是否已经认领过：应答没有到达 provider（控制面中途退出、连接断了），把同一次认领再给它一遍。
func (q *Queue) claimOne(ctx context.Context, providerID, key string) (db.Job, bool, error) {
	now := q.nowMs()
	lease := now + q.ClaimLease.Milliseconds()
	job, err := db.Job{}, sql.ErrNoRows
	if key != "" {
		job, err = q.st.Q.RepeatClaim(ctx, db.RepeatClaimParams{LeaseUntil: &lease, ProviderID: providerID, ClaimKey: key})
	}
	if errors.Is(err, sql.ErrNoRows) {
		var p db.Provider
		if p, err = q.st.Q.GetProvider(ctx, providerID); err != nil {
			return db.Job{}, false, err
		}
		job, err = q.st.Q.ClaimNextJobSerial(ctx, db.ClaimNextJobSerialParams{ClaimedAt: &now, LeaseUntil: &lease, ProviderID: providerID, ClaimKey: key,
			MustExist: ReportsMissing(p)})
		if err == nil && key != "" {
			q.Signal(providerID) // 认领到的可能是一条已经断开的旧请求：同一个 key 的新请求正等着，让它立即拿到
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return db.Job{}, false, nil
	}
	if err != nil {
		return db.Job{}, false, err
	}
	return job, true, nil
}

// Claim 长轮询认领：最多等待 wait（上限 MaxClaimWait）；超时返回 (_, false, nil)。key 是这次请求的标识（见 claimOne），可为空。
func (q *Queue) Claim(ctx context.Context, providerID, key string, wait time.Duration) (db.Job, bool, error) {
	return q.claim(ctx, providerID, key, wait, claimPoll{})
}

func (q *Queue) claim(ctx context.Context, providerID, key string, wait time.Duration, poll claimPoll) (db.Job, bool, error) {
	if wait > MaxClaimWait {
		wait = MaxClaimWait
	}
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		if !poll.enter() {
			return db.Job{}, false, errInstanceExited
		}
		ch := q.signalChan(providerID)
		job, ok, err := q.claimOne(ctx, providerID, key)
		poll.leave()
		if ok {
			slog.Info("任务已认领", "job", job.ID, "op", job.Op, "orb", deref(job.OrbID), "attempt", job.Attempt, "claimGen", job.ClaimGen)
			if h := q.getHooks().OnClaimed; h != nil {
				h(ctx, job)
			}
		}
		if err != nil || ok {
			return job, ok, err
		}
		select {
		case <-poll.stop:
			return db.Job{}, false, errInstanceExited
		case <-ch:
		case <-timer.C:
			return db.Job{}, false, nil
		case <-q.stopping.Done():
			return db.Job{}, false, nil
		case <-ctx.Done():
			return db.Job{}, false, ctx.Err()
		}
	}
}

// Result 是一次尝试的结果。
type Result struct {
	OK         bool
	Output     string
	Error      string
	DurationMs int64
	// Data 是驱动上报的结构化结果（snapshot 任务的 snapshotBytes 等；M11a）：成功进入终态时写入 jobs.result。
	Data *apigen.JobResult
}

// Complete 记录 provider 对第 claimGen 次认领上报的结果：成功即终态；失败且未达上限则隔一会儿重排，否则终态 failed。
// 删除 orb 与快照的任务没有上限：放弃了就再没有人清理，一直占着机器的磁盘。
// 任务已不处于该次认领（租约过期被重排 / 已被巡检判失败 / 已被更新的认领取代）时返回 ErrNotClaimed。
func (q *Queue) Complete(ctx context.Context, providerID, jobID string, claimGen int64, res Result) error {
	job, err := q.st.Q.GetJob(ctx, jobID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && job.ProviderID != providerID) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if job.State != StateClaimed || job.ClaimGen != claimGen {
		return ErrNotClaimed
	}
	return q.finishAttempt(ctx, job, res)
}

// finishAttempt 以 job.ClaimGen 为条件结束这一次认领（比较并交换）：认领已被重排或取代时返回 ErrNotClaimed。
func (q *Queue) finishAttempt(ctx context.Context, job db.Job, res Result) error {
	out := TailOutput(res.Output)
	var errPtr *string
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = "failed"
		}
		errPtr = &msg
	}
	full := !res.OK && job.Op == OpSpawn && strings.HasPrefix(res.Error, CapacityPrefix)
	later := !res.OK && (isDelete(job) || strings.HasPrefix(res.Error, UnavailablePrefix))
	if h := q.getHooks().MakeRoom; full && h != nil {
		later = h(ctx, job)
	}
	if later {
		if later, err := q.retryLater(ctx, job, out, res.Error); later || err != nil {
			return err
		}
	}
	lost := strings.HasPrefix(res.Error, LostPrefix)
	// resize_ 开头的是 provider 看过现状后的明确拒绝，什么都没变：重试只会得到同样的答案，还反复打扰 orb 里的程序。名额不够同理
	refused := full || job.Op == OpResize && strings.HasPrefix(res.Error, "resize_")
	if !res.OK && !refused && !lost && int(job.Attempt) < q.MaxAttempts {
		wait := q.RetryDelay << (2 * max(job.Attempt-1, 0))
		at := q.nowMs() + wait.Milliseconds()
		n, err := q.st.Q.RequeueFailedJob(ctx, db.RequeueFailedJobParams{NotBefore: &at, Output: out, Error: errPtr, ID: job.ID, ClaimGen: job.ClaimGen})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotClaimed
		}
		slog.Warn("任务失败，重排", "job", job.ID, "op", job.Op, "orb", deref(job.OrbID), "attempt", job.Attempt, "wait", wait, "err", deref(errPtr))
		q.signalAfter(job.ProviderID, wait)
		return nil
	}
	state := StateSucceeded
	if !res.OK {
		state = StateFailed
	}
	now := q.nowMs()
	var result *string
	if res.OK && res.Data != nil {
		if b, err := json.Marshal(res.Data); err == nil {
			s := string(b)
			result = &s
		}
	}
	// 写入时一并取回终态行：提交之后不能再有会失败的读取，否则完成回调不会触发，任务也不会再上报。
	final, err := q.st.Q.FinishJob(ctx, db.FinishJobParams{State: state, FinishedAt: &now, Output: out, Error: errPtr, ID: job.ID, ClaimGen: job.ClaimGen, Result: result})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotClaimed
	}
	if err != nil {
		return err
	}
	if job.Op == OpSpawn {
		final.Params = q.scrubToken(ctx, final)
	}
	if res.OK {
		slog.Info("任务成功", "job", job.ID, "op", job.Op, "orb", deref(job.OrbID), "durationMs", res.DurationMs)
	} else {
		slog.Warn("任务失败（已达尝试上限）", "job", job.ID, "op", job.Op, "orb", deref(job.OrbID), "err", deref(errPtr))
	}
	q.mu.Lock()
	ws := q.waiters[job.ID]
	delete(q.waiters, job.ID)
	q.mu.Unlock()
	for _, ch := range ws {
		ch <- final
	}
	// 同一 orb 的后续任务此前被串行规则挡住，现在可以认领。
	q.Signal(job.ProviderID)
	if h := q.getHooks().OnFinished; h != nil {
		h(ctx, final, res.OK)
	}
	return nil
}

// provider 报告机器不见了时错误文本的开头（apigen.JobErrorCode）。
const (
	UnavailablePrefix = string(apigen.OrbUnavailable) + ": "
	LostPrefix        = string(apigen.OrbLost) + ": "
)

// CapacityPrefix 是 Firecracker 驱动没有名额启动 VM 时错误文本的开头。
const CapacityPrefix = "capacity: "

func isDelete(job db.Job) bool { return job.Op == OpDelete || job.Op == OpDeleteSnapshot }

// signalAfter 在 wait 之后（任务到了可以再认领的时间）唤醒该 provider 的长轮询。
func (q *Queue) signalAfter(providerID string, wait time.Duration) {
	time.AfterFunc(wait, func() { q.Signal(providerID) })
}

// ReportsMissing 报告 provider 找不到机器时会不会报告出来。不会的旧版本找不到就新建一台空的，不能把就绪过的 orb 的 spawn 交给它。
// dispatch 由用户的脚本决定，新建了空机器由 orbd 的 freshHome 认出来；其余驱动不经外部 provider。
func ReportsMissing(p db.Provider) bool {
	switch apigen.ProviderDriver(p.Driver) {
	case apigen.Docker, apigen.Firecracker, apigen.Process:
	default:
		return true
	}
	var caps apigen.ProviderCapabilities
	return json.Unmarshal([]byte(p.Capabilities), &caps) == nil && caps.MustExist != nil && *caps.MustExist
}

// 暂时做不了时，隔多久再试：等得越久隔得越长，恢复之后最多再等 retryMax；没人在等的删除最多 retryDeleteMax。
const (
	retryMin       = 2 * time.Second
	retryMax       = time.Minute
	retryDeleteMax = 10 * time.Minute
)

// retryLater 把任务放回队列，过一会儿再认领，不算一次失败。主人已经要删除这台 orb 时不再等（返回 false）：找不到就按失败结束，
// 让排在后面的删除轮到。
func (q *Queue) retryLater(ctx context.Context, job db.Job, output, msg string) (bool, error) {
	if job.OrbID != nil && !isDelete(job) {
		orb, err := q.st.Q.GetOrb(ctx, *job.OrbID)
		if err != nil {
			return false, err
		}
		if orb.State == "deleting" {
			return false, nil
		}
	}
	limit := retryMax
	if isDelete(job) {
		limit = retryDeleteMax
	}
	wait := min(max(q.Now().Sub(time.UnixMilli(job.CreatedAt))/4, retryMin), limit)
	at := q.nowMs() + wait.Milliseconds()
	n, err := q.st.Q.RetryJobLater(ctx, db.RetryJobLaterParams{NotBefore: &at, Output: output, Error: &msg, ID: job.ID, ClaimGen: job.ClaimGen})
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, ErrNotClaimed
	}
	slog.Warn("任务暂时做不了，稍后再试", "job", job.ID, "op", job.Op, "orb", deref(job.OrbID), "wait", wait, "err", msg)
	q.signalAfter(job.ProviderID, wait)
	if h := q.getHooks().OnPutOff; h != nil {
		h(ctx, job)
	}
	return true, nil
}

// RetryNow 让 orb 正在等下一次的任务马上再试。
func (q *Queue) RetryNow(ctx context.Context, providerID, orbID string) error {
	if _, err := q.st.Q.RetryOrbJobsNow(ctx, &orbID); err != nil {
		return err
	}
	q.Signal(providerID)
	return nil
}

// abandon 结束一次没有回报的认领。就绪过的 orb 的 spawn 只是被打断，数据没有动过：当作暂时查不到，恢复后接着来。
func (q *Queue) abandon(ctx context.Context, job db.Job, msg string) error {
	if job.Op == OpSpawn && job.OrbID != nil {
		ready, err := q.st.Q.OrbMustExist(ctx, *job.OrbID)
		if err != nil {
			return err
		}
		if ready {
			msg = UnavailablePrefix + "interrupted: " + msg
		}
	}
	return q.finishAttempt(ctx, job, Result{OK: false, Error: msg, Output: job.Output})
}

// scrubToken 在 spawn 任务终结后从库中抹掉 orb 令牌明文（令牌只在任务在途期间存在于 params 中），返回抹掉之后的 params。
func (q *Queue) scrubToken(ctx context.Context, job db.Job) string {
	var p map[string]any
	if err := json.Unmarshal([]byte(job.Params), &p); err != nil {
		return job.Params
	}
	env, ok := p["env"].(map[string]any)
	if !ok {
		return job.Params
	}
	if _, ok := env["ORYN_ORB_TOKEN"]; !ok {
		return job.Params
	}
	env["ORYN_ORB_TOKEN"] = ""
	b, _ := json.Marshal(p)
	if err := q.st.Q.SetJobParams(ctx, db.SetJobParamsParams{Params: string(b), ID: job.ID}); err != nil {
		slog.Warn("抹除任务令牌失败", "job", job.ID, "err", err)
	}
	return string(b)
}

// ReleaseClaims 立即重排（或判失败）认领者确定已经不在的任务，不等认领租约到期。instance 为空时是该 provider 的全部认领。
// 调用方须能证明认领者的进程已经结束；此后它的迟到回报因 claim_gen 或状态不符被拒绝。
func (q *Queue) ReleaseClaims(ctx context.Context, providerID, instance string) error {
	prefix := ""
	if instance != "" {
		prefix = claimKeyOf(instance, "")
	}
	lost, err := q.st.Q.ListClaimedJobsByKeyPrefix(ctx, db.ListClaimedJobsByKeyPrefixParams{ProviderID: providerID, Prefix: prefix})
	if err != nil {
		return err
	}
	for _, job := range lost {
		err := q.abandon(ctx, job, "provider restarted while the job was running")
		if err != nil && !errors.Is(err, ErrNotClaimed) {
			return err
		}
	}
	return nil
}

// claimKeyOf 把 provider 给的认领标识与它的实例连在一起存：实例没了时按前缀找出它手里的任务。
func claimKeyOf(instance, key string) string { return instance + "/" + key }

// Sweep 处理认领租约已过期的任务（视为一次失败尝试）。每条按读到的 claim_gen 比较并交换：
// 读取之后该认领已完成、已重排或已被新认领取代时什么也不做。
func (q *Queue) Sweep(ctx context.Context) error {
	now := q.nowMs()
	expired, err := q.st.Q.ListExpiredClaimedJobs(ctx, &now)
	if err != nil {
		return err
	}
	for _, job := range expired {
		err := q.abandon(ctx, job, "claim lease expired")
		if err != nil && !errors.Is(err, ErrNotClaimed) {
			slog.Warn("处理过期任务失败", "job", job.ID, "err", err)
		}
	}
	return nil
}

// Prune 分批删除完成早于保留期的终态任务（输出尾部每条可达 64 KiB）。恢复与快照回收仍会读的任务不删：
// 项目快照登记的回收任务、处于过渡状态的 orb 的任务（启动对账要重放本状态的任务）、fork 续作仍在等待的快照任务。
// 返回删除的行数。
func (q *Queue) Prune(ctx context.Context) (int64, error) {
	before := q.nowMs() - q.Retention.Milliseconds()
	var total int64
	for range pruneMaxBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := q.st.Q.PruneFinishedJobs(ctx, db.PruneFinishedJobsParams{Before: &before, Batch: pruneBatch})
		total += n
		if err != nil {
			return total, err
		}
		if n < pruneBatch {
			break
		}
	}
	return total, nil
}

// Run 周期性执行 Sweep（每 15 秒）与 Prune（每 10 分钟），直到 ctx 结束。两者在同一协程里串行，不会重叠。
func (q *Queue) Run(ctx context.Context) {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	var lastPrune time.Time
	for {
		if err := q.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("任务租约巡检失败", "err", err)
		}
		if now := q.Now(); now.Sub(lastPrune) >= pruneInterval {
			lastPrune = now
			q.leases.mu.Lock()
			q.leases.pruneLocked(now)
			q.leases.mu.Unlock()
			if n, err := q.Prune(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("回收终态任务失败", "err", err)
			} else if n > 0 {
				slog.Info("已回收终态任务", "count", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// TailOutput 截取输出尾部至 MaxOutputBytes（按 UTF-8 边界）。
func TailOutput(s string) string {
	if len(s) <= MaxOutputBytes {
		return s
	}
	s = s[len(s)-MaxOutputBytes:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ResultOf 解析任务行的 jobs.result（驱动上报的结构化结果）；没有或无法解析时返回零值。
func ResultOf(job db.Job) apigen.JobResult {
	var r apigen.JobResult
	if job.Result != nil {
		_ = json.Unmarshal([]byte(*job.Result), &r)
	}
	return r
}
