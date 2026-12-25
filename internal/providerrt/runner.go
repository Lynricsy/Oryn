package providerrt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
)

// ErrUnauthorized 表示控制面拒绝了 provider 令牌（不可重试）。
var ErrUnauthorized = errors.New("providerrt: provider 令牌无效")

// errLeaseConflict 表示另一个实例持有租约。
var errLeaseConflict = errors.New("providerrt: 另一个 provider 实例持有租约")

// Runner 是 provider 运行时主循环。
type Runner struct {
	// URL 是控制面地址（provider 配置 url）。
	URL string
	// Token 是 provider 令牌 opv_…。
	Token string
	// OrbURL 覆盖 spawn 任务注入 orb 的 ORYN_URL（provider 配置 orb_url；空 = 不覆盖）。
	OrbURL string
	Driver Driver
	// Version 在 hello 中上报。
	Version string
	// AllowMultiple 声明允许多实例并存。
	AllowMultiple bool

	// Concurrency 是并发执行的任务数（默认按本机 CPU 数，至少 4）。快照与删除另由控制面限制同时两件，不会占满。
	Concurrency int
	// ClaimWait 是长轮询等待时长（默认 30s）。
	ClaimWait time.Duration
	// JobTimeout 是单个任务的超时（默认 5 分钟）。
	JobTimeout time.Duration
	// ShutdownGrace 是收到退出信号后给在途任务的宽限（默认 45s）。
	ShutdownGrace time.Duration
	// HeartbeatInterval 是重发 hello 续租的间隔（默认 15s）。
	HeartbeatInterval time.Duration
	// OrbDiskInterval 是后台采样 orb 可写盘占用的间隔（默认 60s）。
	OrbDiskInterval time.Duration
	HTTP            *http.Client
	// StateDir 存放实例锁（见 instance.go）；为空时不申报前任实例。
	StateDir string

	instanceID string
	lock       instanceLock // 由 helloMu 保护
	// helloMu 串行化 hello（租约冲突时多个 worker 同时重试）。
	helloMu     sync.Mutex
	hostSampler *hostMetricsSampler

	// orbDiskMu 保护后台单并发采样器写入的最新 orb 磁盘快照，hello 只读快照、绝不阻塞；
	// 超过 3 个采样周期未拿到新样本后视为过期，防止持续失败时永远上报陈旧盘量。
	orbDiskMu    sync.Mutex
	orbDiskValid bool
	orbDiskAt    time.Time
	orbDiskTotal int64
	orbDiskByOrb map[string]int64
}

func (r *Runner) defaults() {
	if r.Concurrency <= 0 {
		r.Concurrency = max(4, runtime.NumCPU())
	}
	if r.ClaimWait <= 0 {
		r.ClaimWait = 30 * time.Second
	}
	if r.JobTimeout <= 0 {
		r.JobTimeout = 5 * time.Minute
	}
	if r.ShutdownGrace <= 0 {
		r.ShutdownGrace = 45 * time.Second
	}
	if r.HeartbeatInterval <= 0 {
		r.HeartbeatInterval = 15 * time.Second
	}
	if r.OrbDiskInterval <= 0 {
		r.OrbDiskInterval = orbDiskDefaultInterval
	}
	if r.HTTP == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		// Provider 有 1 路心跳 + 各路任务认领 + 4 路离线文件认领 + 回传回调并发连向同一控制面，
		// 默认 MaxIdleConnsPerHost=2 会导致频繁关闭并重建 TCP/TLS 连接。
		tr.MaxIdleConnsPerHost = r.Concurrency + 28
		tr.MaxIdleConns = 2 * tr.MaxIdleConnsPerHost
		tr.IdleConnTimeout = 90 * time.Second
		tr.ForceAttemptHTTP2 = true
		r.HTTP = &http.Client{Transport: tr}
	}
	if r.instanceID == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		r.instanceID = hex.EncodeToString(b)
	}
	if r.hostSampler == nil {
		r.hostSampler = newHostMetricsSampler()
	}
}

// InstanceID 返回本实例 id（Run 之后有效）。
func (r *Runner) InstanceID() string { return r.instanceID }

// Run 运行到 ctx 结束（SIGTERM）：停止认领，等待在途任务（至多 ShutdownGrace），然后 bye。
// 任一 worker 或心跳遇到不可重试的错误（令牌被吊销）时同样停止全部循环，并返回该错误。
func (r *Runner) Run(ctx context.Context) error {
	r.defaults()
	if r.StateDir != "" {
		lock, err := openInstanceLock(r.StateDir, r.Token, r.instanceID)
		if err != nil {
			slog.Warn("provider 实例锁不可用：若被强行结束，没做完的任务要等认领租约到期才重做", "dir", r.StateDir, "err", err)
		}
		r.lock = lock
		defer r.lock.close()
	}
	rec, _ := r.Driver.(Recoverer)
	if rec != nil && r.lock.f != nil {
		rec.Recover(ctx) // 不等控制面：它不在线时也不能让 orb 一直冻着
	}
	if err := r.helloUntilOK(ctx); err != nil {
		return err
	}
	if rec != nil && r.lock.f == nil {
		rec.Recover(ctx)
	}
	// runCtx 控制认领与心跳：外部退出信号或首个终止性错误都会取消它。
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	var (
		errOnce sync.Once
		runErr  error
	)
	fail := func(err error) {
		errOnce.Do(func() { runErr = err })
		cancelRun()
	}
	// 在途任务使用的上下文：runCtx 结束后再宽限 ShutdownGrace 才取消。
	jobCtx, cancelJobs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelJobs()
	stopGrace := context.AfterFunc(runCtx, func() {
		t := time.NewTimer(r.ShutdownGrace)
		defer t.Stop()
		select {
		case <-t.C:
			cancelJobs()
		case <-jobCtx.Done():
		}
	})
	defer stopGrace()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := r.heartbeat(runCtx); err != nil {
			fail(err)
		}
	}()
	if sizer, ok := r.Driver.(OrbDiskSizer); ok {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.sampleOrbDiskLoop(runCtx, sizer)
		}()
	}
	for range r.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.worker(runCtx, jobCtx); err != nil {
				fail(err)
			}
		}()
	}
	// 驱动支持停机 orb 只读预览时，另起 fsWorkers 个 worker 长轮询只读文件请求。
	if fsd, ok := r.Driver.(OfflineFS); ok {
		for range fsWorkers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := r.fsWorker(runCtx, jobCtx, fsd); err != nil {
					fail(err)
				}
			}()
		}
	}
	wg.Wait()
	if runErr != nil {
		slog.Error("provider 停止：不可重试的错误", "err", runErr)
		return runErr
	}
	byeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.post(byeCtx, "/provider/v1/bye", map[string]string{"instanceId": r.instanceID}, nil); err != nil {
		slog.Warn("provider bye 失败", "err", err)
	} else {
		slog.Info("provider 已下线", "instance", r.instanceID)
	}
	return nil
}

func (r *Runner) hello(ctx context.Context) error {
	r.helloMu.Lock()
	defer r.helloMu.Unlock()
	info := r.Driver.Info()
	req := apigen.ProviderHelloRequest{
		InstanceID: r.instanceID, Driver: info.Driver, Version: r.Version, Capabilities: info.Capabilities,
		Types: info.Types, DefaultType: info.DefaultType, AllowMultiple: r.AllowMultiple,
		ReplacesInstanceIds: r.lock.replaces,
	}
	if info.BaseImageID != "" {
		req.BaseImageID = &info.BaseImageID
	}
	if r.hostSampler != nil {
		now := time.Now()
		hm := r.hostSampler.Sample(now, info.DiskPath, info.Limits)
		if total, byOrb, ok := r.readOrbDiskSnapshot(now); ok {
			hm.OrbDiskBytes = &total
			if len(byOrb) > 0 {
				hm.OrbDiskByOrb = byOrb
			}
		}
		req.HostMetrics = hm
	}
	var res apigen.ProviderHelloResponse
	if err := r.post(ctx, "/provider/v1/hello", req, &res); err != nil {
		return err
	}
	r.lock.settle(r.instanceID)
	return nil
}

func (r *Runner) orbDiskMaxStale() time.Duration {
	iv := r.OrbDiskInterval
	if iv <= 0 {
		iv = orbDiskDefaultInterval
	}
	return 3 * iv
}

func (r *Runner) readOrbDiskSnapshot(now time.Time) (int64, map[string]int64, bool) {
	r.orbDiskMu.Lock()
	defer r.orbDiskMu.Unlock()
	if !r.orbDiskValid || now.Sub(r.orbDiskAt) > r.orbDiskMaxStale() {
		return 0, nil, false
	}
	return r.orbDiskTotal, maps.Clone(r.orbDiskByOrb), true
}

// sampleOrbDiskLoop 以单并发在后台周期采样 orb 可写盘占用，结果写入快照缓存；
// 与 hello/heartbeat 解耦，确保慢盘或大目录不会卡住首次 hello 启动或 45s 租约续租。
// 首次失败与此后每 10 次连续失败记一条告警（带耗时、是否超时），恢复时记一条；成功但耗时超过半个周期也告警。
func (r *Runner) sampleOrbDiskLoop(ctx context.Context, sizer OrbDiskSizer) {
	failures := 0
	sampleOnce := func() {
		start := time.Now()
		sctx, cancel := context.WithTimeout(ctx, orbDiskSampleTimeout)
		total, byOrb, ok := sizer.OrbDiskUsage(sctx)
		took := time.Since(start)
		timedOut := errors.Is(sctx.Err(), context.DeadlineExceeded)
		cancel()
		if !ok {
			if ctx.Err() != nil {
				return
			}
			failures++
			if failures == 1 || failures%10 == 0 {
				slog.Warn("orb 盘量采样失败", "took", took, "timedOut", timedOut, "consecutiveFailures", failures)
			}
			return
		}
		if failures > 0 {
			slog.Info("orb 盘量采样恢复", "took", took, "afterFailures", failures)
			failures = 0
		}
		if took > r.OrbDiskInterval/2 {
			slog.Warn("orb 盘量采样耗时超过半个采样周期", "took", took, "interval", r.OrbDiskInterval, "orbs", len(byOrb))
		} else {
			slog.Debug("orb 盘量采样完成", "took", took, "orbs", len(byOrb))
		}
		trimmed := maps.Clone(trimOrbDiskMap(byOrb))
		r.orbDiskMu.Lock()
		r.orbDiskTotal = total
		r.orbDiskByOrb = trimmed
		r.orbDiskAt = time.Now()
		r.orbDiskValid = true
		r.orbDiskMu.Unlock()
	}
	sampleOnce()
	t := time.NewTicker(r.OrbDiskInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sampleOnce()
		}
	}
}

// helloUntilOK 重试 hello 直到成功；令牌无效时立即返回错误。
func (r *Runner) helloUntilOK(ctx context.Context) error {
	backoff := time.Second
	for {
		err := r.hello(ctx)
		if err == nil {
			slog.Info("provider 已连接控制面", "url", r.URL, "instance", r.instanceID, "driver", r.Driver.Info().Driver)
			return nil
		}
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		slog.Warn("provider hello 失败，稍后重试", "err", err, "retryIn", backoff)
		if !sleepCtx(ctx, backoff) {
			return ctx.Err()
		}
		backoff = min(backoff*2, 15*time.Second)
	}
}

// heartbeat 周期性重发 hello 续租，直到 ctx 结束；令牌被拒（不可重试）时返回 ErrUnauthorized。
func (r *Runner) heartbeat(ctx context.Context) error {
	t := time.NewTicker(r.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			err := r.hello(ctx)
			if errors.Is(err, ErrUnauthorized) {
				return err
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("provider 续租失败", "err", err)
			}
		}
	}
}

func (r *Runner) worker(ctx, jobCtx context.Context) error {
	backoff := time.Second
	key := newClaimKey() // 拿到任务之前不换：没收到的应答里可能有已经认领的任务
	for ctx.Err() == nil {
		job, ok, err := r.claim(ctx, key)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrUnauthorized):
			return err
		case errors.Is(err, errLeaseConflict):
			slog.Warn("租约被其他实例持有，重新 hello")
			if !sleepCtx(ctx, 5*time.Second) {
				return nil
			}
			_ = r.hello(ctx)
			continue
		case err != nil:
			slog.Warn("认领任务失败", "err", err, "retryIn", backoff)
			if !sleepCtx(ctx, backoff) {
				return nil
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		backoff = time.Second
		if !ok {
			continue
		}
		key = newClaimKey()
		r.execute(ctx, jobCtx, job)
	}
	return nil
}

func newClaimKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (r *Runner) claim(ctx context.Context, key string) (apigen.ProviderJob, bool, error) {
	var res apigen.ProviderClaimResponse
	req := apigen.ProviderClaimRequest{InstanceID: r.instanceID, WaitSeconds: int(r.ClaimWait / time.Second), ClaimKey: &key}
	c, cancel := context.WithTimeout(ctx, r.ClaimWait+15*time.Second)
	defer cancel()
	status, err := r.do(c, "/provider/v1/jobs/claim", req, &res)
	if err != nil {
		return res.Job, false, err
	}
	return res.Job, status == http.StatusOK, nil
}

// execute 执行一个任务并上报结果。连不上控制面时一直重试到认领租约到期（之后控制面会自行重排）；run 结束（正在退出）时
// 只试 5 次，由下一个实例申报后重排。
func (r *Runner) execute(run, ctx context.Context, pj apigen.ProviderJob) {
	start := time.Now()
	out := newTailBuffer(jobs.MaxOutputBytes)
	log := slog.With("job", pj.ID, "op", pj.Op, "orb", pj.OrbID, "attempt", pj.Attempt)
	log.Info("开始执行任务")
	j, err := ParseJob(pj)
	var res *apigen.JobResult
	if err == nil {
		if j.Spawn != nil && r.OrbURL != "" {
			j.Spawn.Env.OrynURL = r.OrbURL
		}
		jctx, cancel := context.WithTimeout(ctx, r.JobTimeout)
		res, err = r.Driver.Exec(jctx, j, out)
		cancel()
	}
	req := apigen.ProviderCompleteRequest{ClaimGen: pj.ClaimGen, Ok: err == nil, Output: out.String(), DurationMs: time.Since(start).Milliseconds()}
	if err != nil {
		msg := err.Error()
		req.Error = &msg
		log.Warn("任务失败", "err", err, "durationMs", req.DurationMs)
	} else {
		req.Result = res
		log.Info("任务完成", "durationMs", req.DurationMs)
	}
	for i := 0; i < 5 || (run.Err() == nil && time.Since(start) < jobs.DefaultClaimLease); i++ {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		_, cerr := r.do(cctx, "/provider/v1/jobs/"+pj.ID+"/complete", req, nil)
		cancel()
		if cerr == nil {
			return
		}
		var he *httpError
		if errors.As(cerr, &he) && he.status < 500 {
			log.Warn("控制面拒绝任务结果", "err", cerr)
			return
		}
		log.Warn("上报任务结果失败", "err", cerr, "try", i+1)
		time.Sleep(time.Duration(min(i+1, 5)) * time.Second)
	}
}

// httpError 是控制面返回的非 2xx 响应。
type httpError struct {
	status int
	body   string
}

func (e *httpError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.status, strings.TrimSpace(e.body))
}

func (r *Runner) post(ctx context.Context, path string, body, out any) error {
	_, err := r.do(ctx, path, body, out)
	return err
}

// do 发送 POST；返回 2xx 状态码。401 → ErrUnauthorized；409 provider_already_connected → errLeaseConflict。
func (r *Runner) do(ctx context.Context, path string, body, out any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.URL, "/")+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Token)
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		// json.NewDecoder 读完对象后会把控制面 json.NewEncoder 末尾写的 '\n' 留在流里；
		// 关闭前排空剩余小字节才能复用 HTTP/1.1 Keep-Alive 连接。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && resp.StatusCode == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				return resp.StatusCode, fmt.Errorf("解析 %s 应答: %w", path, err)
			}
		}
		return resp.StatusCode, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusUnauthorized {
		return resp.StatusCode, ErrUnauthorized
	}
	var e apigen.Error
	if resp.StatusCode == http.StatusConflict && json.Unmarshal(raw, &e) == nil && e.Code == "provider_already_connected" {
		return resp.StatusCode, errLeaseConflict
	}
	return resp.StatusCode, &httpError{status: resp.StatusCode, body: string(raw)}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
