package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// reasonGate 是闸门判定本次不必运行时运行记录的 error。
const reasonGate = "gate"

// SSHGate 是经 SSH 网关执行闸门的能力（*sshgw.Service 实现）：projectID 为空 = 只看全局主机；automation 为真时主机须
// 允许全自动线程使用。err 非空表示命令没有正常结束（此时 exitCode 无意义）；非 0 退出不算 err。
type SSHGate interface {
	CheckGateHost(ctx context.Context, projectID string, automation bool, host string) error
	RunGate(ctx context.Context, projectID string, automation bool, host, command, label string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
}

// LocalGate 是在控制面本机沙箱里执行闸门的能力（*localgate.Runner 实现）；返回值同 SSHGate.RunGate。
type LocalGate interface {
	Available() error
	Run(ctx context.Context, command, label string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
}

// gateDone 是一次运行前闸门的结果（经 evGate 回到事件循环）。
type gateDone struct {
	fp             fireParams
	stdout, stderr string
	exitCode       int
	err            error
}

// 闸门的准入额度：本机闸门每次复制一份 gates/（≤16 MiB）并起一个沙箱 shell（最长 600 秒），同时到期的多个定时或
// 恢复后的集中补跑若各起一个，会同时占满宿主的进程、磁盘与 CPU。固定并发执行，其余有界排队，满了直接按闸门执行失败处理。
// SSH 闸门在远端执行，但每个都占一条 SSH 连接与本进程的 goroutine，另设一份较宽的额度。
const (
	localGateWorkers = 2
	localGateQueue   = 16
	sshGateWorkers   = 8
	sshGateQueue     = 64
)

// errGateBusy 是闸门排队已满时的结果（与执行失败同样处理：照常运行，原因交给 agent）。
var errGateBusy = errors.New("too many pre-run gates queued; gate not run")

// gateLimiter 是闸门的有界准入：同时执行不超过 workers 个，算上排队的总数不超过 workers + queue 个。
// 准入（reserve）在调用方同步完成，满时立即拒绝，不为排不上的闸门起 goroutine。
type gateLimiter struct {
	slots chan struct{}
	mu    sync.Mutex
	n     int // 已准入（执行中 + 排队）
	max   int
}

func newGateLimiter(workers, queue int) *gateLimiter {
	return &gateLimiter{slots: make(chan struct{}, workers), max: workers + queue}
}

// reserve 占一个准入名额；已满返回 false。成功后必须调用一次 run。
func (l *gateLimiter) reserve() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n >= l.max {
		return false
	}
	l.n++
	return true
}

// run 等到执行槽位后执行 fn（准备与执行都在槽位内），结束后归还名额。ctx 在排队期间结束时不执行 fn，返回 ctx 的错误。
func (l *gateLimiter) run(ctx context.Context, fn func()) error {
	defer func() {
		l.mu.Lock()
		l.n--
		l.mu.Unlock()
	}()
	select {
	case l.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-l.slots }()
	if err := ctx.Err(); err != nil {
		return err // 排队期间已停机：拿到槽位也不再执行
	}
	fn()
	return nil
}

// runGate 在后台执行运行前闸门（没有 host 在本机沙箱，否则经 SSH 网关）；运行保持 pending（占着重叠判定），
// 结果入队为 evGate。调用方持有 loopMu。闸门的 ctx 不随调用方取消（RunNow 的请求结束不应打断它），
// 而是随服务生命期（Run 返回时取消）；执行上限由闸门自己的超时保证，并发与排队由 gateLimiter 限制。
func (s *Service) runGate(ctx context.Context, fp fireParams) {
	sc := fp.sc
	g := gateOf(sc)
	done := func(stdout, stderr string, code int, err error) {
		s.enqueue(event{kind: evGate, runID: fp.runID, gate: &gateDone{fp: fp, stdout: stdout, stderr: stderr, exitCode: code, err: err}})
	}
	gctx := s.life
	timeout := time.Duration(*g.TimeoutSeconds) * time.Second
	label := fmt.Sprintf("schedule %s run #%d gate", sc.ID, fp.run)
	submit := func(l *gateLimiter, exec func() (string, string, int, error)) {
		if !l.reserve() {
			slog.Warn("schedule: 闸门排队已满，按执行失败处理", "schedule", sc.ID, "run", fp.runID)
			done("", "", 0, errGateBusy)
			return
		}
		s.cfg.Go(func() {
			if err := l.run(gctx, func() { done(exec()) }); err != nil {
				done("", "", 0, fmt.Errorf("gate canceled before it ran: %w", err))
			}
		})
	}
	if g.Host == nil {
		local := s.cfg.LocalGate
		if local == nil {
			done("", "", 0, errors.New("local pre-run gates are unavailable"))
			return
		}
		submit(s.localGates, func() (string, string, int, error) { return local.Run(gctx, g.Command, label, timeout) })
		return
	}
	pid, auto, err := gateScope(ctx, s.st.Q, sc.Mode, deref(sc.ThreadID), deref(sc.ProjectID))
	switch {
	case err != nil:
		done("", "", 0, fmt.Errorf("resolve gate scope: %w", err))
		return
	case s.cfg.SSHGate == nil:
		done("", "", 0, errors.New("SSH pre-run gates are unavailable (no SSH gateway)"))
		return
	}
	ssh := s.cfg.SSHGate
	submit(s.sshGates, func() (string, string, int, error) {
		return ssh.RunGate(gctx, pid, auto, *g.Host, g.Command, label, timeout)
	})
}

// onGate 按闸门结果跳过或继续一次运行。运行已不是 pending（定时被删、运行被清理）时丢弃结果。调用方持有 loopMu。
func (s *Service) onGate(ctx context.Context, runID string, g *gateDone) {
	run, err := s.st.Q.GetScheduleRun(ctx, runID)
	if err != nil || run.Status != runPending {
		return
	}
	if g.err == nil && g.exitCode == 0 && !wakeAgent(g.stdout) {
		s.finishRun(ctx, run.ScheduleID, runID, runSkipped, reasonGate)
		return
	}
	if g.err != nil {
		slog.Info("schedule: 闸门未能正常执行，照常运行", "schedule", run.ScheduleID, "run", runID, "err", g.err)
	}
	s.launch(ctx, g.fp, gateBlock(*gateOf(g.fp.sc), g))
}

// wakeAgent 判定闸门输出是否要唤醒 agent（同 Hermes 的约定）：只有最后一个非空行是 JSON 对象且其 wakeAgent 为 false 时不唤醒；
// 其它输出（含空输出、非 JSON、没有该键）一律唤醒。
func wakeAgent(stdout string) bool {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	var v map[string]any
	if json.Unmarshal([]byte(last), &v) != nil {
		return true
	}
	wake, ok := v["wakeAgent"].(bool)
	return !ok || wake
}

// gateBlock 是附在提示词前的闸门结果：一行说明（执行位置、退出码或失败原因），再接命令与 stdout / stderr 的代码块（空的省略）。
func gateBlock(g apigen.ScheduleGate, r *gateDone) string {
	where := "locally"
	if g.Host != nil {
		where = "on " + *g.Host
	}
	var b strings.Builder
	if r.err != nil {
		fmt.Fprintf(&b, "[Pre-run check %s failed: %v]", where, r.err)
	} else {
		fmt.Fprintf(&b, "[Pre-run check %s exited with code %d]", where, r.exitCode)
	}
	fmt.Fprintf(&b, "\nCommand:\n%s", fenced(g.Command))
	if strings.TrimSpace(r.stdout) != "" {
		fmt.Fprintf(&b, "\nStdout:\n%s", fenced(r.stdout))
	}
	if strings.TrimSpace(r.stderr) != "" {
		fmt.Fprintf(&b, "\nStderr:\n%s", fenced(r.stderr))
	}
	return b.String()
}

// fenced 用比内容里最长的连续反引号多一个（至少 3 个）的围栏包住 text。
func fenced(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "\n" + strings.TrimRight(text, "\n") + "\n" + fence
}
