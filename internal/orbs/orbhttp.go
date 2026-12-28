package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orb HTTP 通道（M3）：控制面在 orb link 上主动开 `fs` 流，流上跑 HTTP/1.1（一条流一个请求），
// orbd 以 http.Server 服务 /fs/*、/git/*、/attachments/*。与 egress 对称、方向相反。

var (
	// ErrOrbNotReady 表示 orb 当前不可用（未运行、link 未就绪、唤醒超时或已 failed）。
	ErrOrbNotReady = errors.New("orbs: orb not ready")
	// ErrOrbGone 表示 orb 已删除或正在删除。
	ErrOrbGone = errors.New("orbs: orb deleted")
	// ErrOrbdOutdated 表示 orbd 的 hello 未声明所需特性（M3 之前创建的 orb）。
	ErrOrbdOutdated = errors.New("orbs: orbd does not support this feature")
)

// 本通道上的 orbd 特性名（hello.features）。
const (
	FeatureFS          = "fs"
	FeatureGit         = "git"
	FeatureAttachments = "attachments"
	// FeatureTurnUndo = orbd 能撤回一轮的文件改动（/git/turns、/git/turn-undo*）；runner 没有。
	FeatureTurnUndo = "turn-undo"
	// FeatureTurnShip = orbd 能说出交付一轮会带什么、实际提交了什么（/git/turn-ship、/git/turn-shipped）。
	FeatureTurnShip = "turn-ship"
	// FeatureSync：/sync/prepare 与 /sync/bundle（M5 `oryn sync`）。
	FeatureSync = "sync"
	// FeatureBox：/box/*（M23 box 的 app 运行时：release 上传、激活、回滚、重启、下线、exec）。
	FeatureBox = "box"
	// FeatureSandbox：orbd 以 agent 沙箱的精简模式运行（M30：/sandbox/*）。
	FeatureSandbox = "sandbox"
	// FeatureFSTar：/fs/tar 的目录 / 文件流式传输（M30 sandbox cp）。
	FeatureFSTar = "fs-tar"
)

// usableState 报告 orb 处于 state 时 orbd 是否在跑、可服务 fs 流。
func usableState(state string) bool {
	return state == StateReady || state == StateSettingUp || state == StateResuming
}

// Transport 返回经 orb link 开 fs 流的 RoundTripper：URL 的 host = orbID，每个请求一条新流（DisableKeepAlives）。
// 它不检查 orb 状态（调用方先 EnsureUsable）；没有已 hello 的 link 时拨号返回 ErrOrbNotReady。
func (s *Service) Transport() http.RoundTripper {
	s.httpOnce.Do(func() {
		s.httpTr = &http.Transport{
			DialContext:        s.dialFS,
			DisableKeepAlives:  true,
			DisableCompression: true, // 透明代理：不擅自加 Accept-Encoding、不解压
			// 不设 ResponseHeaderTimeout：512MiB 上传在请求体传完后才有响应头；由请求 ctx 取消
			MaxResponseHeaderBytes: 64 << 10,
		}
	})
	return s.httpTr
}

// dialFS 在 orb 当前 link 上打开一条 fs 流；addr 的主机名即 orbID。
func (s *Service) dialFS(ctx context.Context, _, addr string) (net.Conn, error) {
	orbID, _, err := net.SplitHostPort(addr)
	if err != nil {
		orbID = addr
	}
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l == nil || !l.helloSeen() {
		return nil, fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureFS) {
		return nil, ErrOrbdOutdated
	}
	st, err := l.sess.Open(ctx, link.StreamHeader{T: link.StreamFS})
	if err != nil {
		return nil, err
	}
	return st, nil
}

// Do 把 req 发到 orb 的 orbd 本机 API：只取 req.URL 的 Path 与 RawQuery，其余（方法、头、体）原样。
// 不跟随重定向；调用方负责关闭响应体。
func (s *Service) Do(ctx context.Context, orbID string, req *http.Request) (*http.Response, error) {
	out := req.Clone(ctx)
	out.URL = &url.URL{Scheme: "http", Host: orbID, Path: req.URL.Path, RawPath: req.URL.RawPath, RawQuery: req.URL.RawQuery}
	out.Host = orbID
	out.RequestURI = ""
	return s.Transport().RoundTrip(out)
}

// EnsureUsable 确认 orb 可经 fs 流服务 feature：有已 hello 的 link、hello.features 含 feature、
// 状态 ∈ {ready, setting_up, resuming}。
//
// wake=false（后台轮询，bg=1）：不计用户交互、不唤醒，不可用即返回 ErrOrbNotReady。
// wake=true：先记一次用户交互，再判定可用性并按需唤醒，然后复查至多 wait（wait ≤ 0 时只发起唤醒、立即返回 ErrOrbNotReady）；
// 进入 failed 立即返回 ErrOrbNotReady。复查间隔从 100ms 起翻倍、封顶 1s：每个等待者各自读 orb 行，
// 固定 100ms 会让并发等待者把控制面唯一的 SQLite 连接占满（portal 已改为每 orb 单飞并按事件复查，不走这里的循环）。
// 交互必须先于判定写入：空闲冻结在事务内复核交互时间，因此冻结要么先于交互提交（此处看到 freezing / frozen 而唤醒），
// 要么因看到新交互而放弃；先判定后记交互会让中间提交的冻结被一个过期的「可用」掩盖。
// 已 failed 的 orb 不会因文件请求被重试（重试走 threads/{id}/wake）。
func (s *Service) EnsureUsable(ctx context.Context, orbID, feature string, wake bool, wait time.Duration) error {
	if !wake {
		orb, ok, err := s.usable(ctx, orbID, feature)
		if err != nil || ok {
			return err
		}
		return fmt.Errorf("%w: orb %s is %s", ErrOrbNotReady, orbID, orb.State)
	}
	if hookAfterTouch != nil || (feature != FeatureFS && feature != FeatureGit) {
		s.TouchUser(ctx, orbID)
		if hookAfterTouch != nil {
			hookAfterTouch(orbID)
		}
	} else {
		// 合并突发 /fs/* 与 /git/* 代理请求的用户交互写库（保持同步持久化语义，不破坏空闲冻结竞态）。
		s.TouchUserCoalesced(ctx, orbID)
	}
	orb, ok, err := s.usable(ctx, orbID, feature)
	if err != nil || ok {
		return err
	}
	if orb.State == StateFailed {
		return failedErr(orb)
	}
	// 需要唤醒（冻结/停止等不可用态）时无条件推进用户交互时间，保证唤醒请求刷新 last_user_interaction_at。
	s.TouchUser(ctx, orbID)
	return s.wakeUntilUsable(ctx, orbID, feature, wait, nil)
}

// EnsureUsableForAgent 是 agent 代读（Space 协调者看线程的产出）时的 EnsureUsable(wake=true)：记 agent 活动而不是用户
// 交互——足以让读取期间不被空闲冻结，又不会当成主人在用。确要由这次调用唤醒时先调 admit，它返回错误就不唤醒并原样
// 返回该错误；orb 已可用、已在唤醒中或已有人登记唤醒时不调。
func (s *Service) EnsureUsableForAgent(ctx context.Context, orbID, feature string, wait time.Duration, admit func() error) error {
	// 先记活动再判定可用性，理由同 EnsureUsable
	s.TouchAgent(ctx, orbID)
	orb, ok, err := s.usable(ctx, orbID, feature)
	if err != nil || ok {
		return err
	}
	if orb.State == StateFailed {
		return failedErr(orb)
	}
	return s.wakeUntilUsable(ctx, orbID, feature, wait, admit)
}

// wakeUntilUsable 唤醒 orb（admit 见 wake）并复查可用性至多 wait。
func (s *Service) wakeUntilUsable(ctx context.Context, orbID, feature string, wait time.Duration, admit func() error) error {
	wake := func() error {
		var in func(*txn) error
		if admit != nil {
			in = func(*txn) error { return admit() }
		}
		err := s.wake(ctx, orbID, in)
		if errors.Is(err, ErrInvalidState) {
			return ErrOrbGone
		}
		return err
	}
	if err := wake(); err != nil {
		return err
	}
	if wait <= 0 {
		return fmt.Errorf("%w: orb %s is waking", ErrOrbNotReady, orbID)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	poll := usablePollMin
	tick := time.NewTimer(poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%w: orb %s did not become ready within %s", ErrOrbNotReady, orbID, wait)
		case <-tick.C:
		}
		orb, ok, err := s.usable(ctx, orbID, feature)
		if err != nil || ok {
			return err
		}
		if orb.State == StateFailed {
			return failedErr(orb)
		}
		if admit != nil && (orb.State == StateFrozen || orb.State == StateStopped) {
			// 来时正在暂停，现在停稳了：这才是由这次调用引起的唤醒
			if err := wake(); err != nil {
				return err
			}
		}
		poll = min(poll*2, usablePollMax)
		tick.Reset(poll)
	}
}

// failedErr 是 failed 的 orb 不可用的错误：机器已经不在时是 ErrOrbLost。
func failedErr(orb db.Orb) error {
	if orb.LostAt != nil {
		return fmt.Errorf("%w: orb %s", ErrOrbLost, orb.ID)
	}
	return fmt.Errorf("%w: orb %s failed", ErrOrbNotReady, orb.ID)
}

// EnsureUsable 等待唤醒时复查可用性的退避区间。
const (
	usablePollMin = 100 * time.Millisecond
	usablePollMax = time.Second
)

// hookAfterTouch 仅供测试：前台 EnsureUsable 记下用户交互之后立即调用（在此提交并发的冻结）。
var hookAfterTouch func(orbID string)

// usable 读取 orb 并判定可用性。已删除 → ErrOrbGone；有已 hello 的 link 但缺少 feature → ErrOrbdOutdated
// （即使 orb 已冻结也据此提前判定，避免为旧版 orbd 白白唤醒）。
func (s *Service) usable(ctx context.Context, orbID, feature string) (db.Orb, bool, error) {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return orb, false, err
	}
	if orb.State == StateDeleting || orb.State == StateDeleted {
		return orb, false, ErrOrbGone
	}
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l == nil || !l.helloSeen() {
		return orb, false, nil
	}
	if !slices.Contains(l.hello.Features, feature) {
		return orb, false, ErrOrbdOutdated
	}
	return orb, usableState(orb.State), nil
}

// portal 流（M4 §3.3）：控制面在 orb link 上开 `portal` 流（流头带端口），orbd 先回一行 LinkPortalReply，
// ok=true 之后流上是与 orb 内 127.0.0.1:<port> 之间的原始字节。控制面不解析其上的 HTTP。

const (
	// portalReplyMax 是 portal 应答行的字节上限。
	portalReplyMax = 4096
	// portalConfigureTimeout 是 portal.configure 的应答超时。
	portalConfigureTimeout = 10 * time.Second
)

// portalDialTimeout 是开 portal 流加读到应答行的上限（变量仅为测试可缩短；生产代码不修改）。
var portalDialTimeout = 10 * time.Second

// PortalDialError 是 orbd 对 portal 流的拒绝；Code ∈ not_exposed | forbidden_port | connection_refused | timeout | failed。
// 应答行在 portalDialTimeout 内未到达同样以 Code=timeout 报告。
type PortalDialError struct{ Code, Message string }

func (e *PortalDialError) Error() string {
	if e.Message == "" {
		return "orbs: portal dial rejected: " + e.Code
	}
	return "orbs: portal dial rejected: " + e.Code + ": " + e.Message
}

// DialPortal 在 orb 当前 link 上打开一条到 port 的 portal 流，读出 orbd 的应答行后返回该流（之后是原始字节）。
// 无已 hello 的 link → ErrOrbNotReady；hello 未声明 portal → ErrOrbdOutdated；orbd 拒绝或应答超时 → *PortalDialError。
// 不检查 orb 状态（调用方先 EnsureUsable）。
func (s *Service) DialPortal(ctx context.Context, orbID string, port int) (net.Conn, error) {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l == nil || !l.helloSeen() {
		return nil, fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeaturePortal) {
		return nil, ErrOrbdOutdated
	}
	deadline := time.Now().Add(portalDialTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	octx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	st, err := l.sess.Open(octx, link.StreamHeader{T: link.StreamPortal, Port: port})
	if err != nil {
		if ctx.Err() == nil && octx.Err() != nil {
			return nil, &PortalDialError{Code: "timeout", Message: "opening the portal stream timed out"}
		}
		return nil, err
	}
	_ = st.SetReadDeadline(deadline)
	// 调用方取消：立即解除阻塞的读
	stop := context.AfterFunc(ctx, func() { _ = st.SetReadDeadline(time.Now()) })
	line, err := st.ReadLine(portalReplyMax)
	if !stop() {
		_ = st.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		_ = st.Close()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, &PortalDialError{Code: "timeout", Message: "orbd did not answer the portal stream in time"}
		}
		return nil, fmt.Errorf("orbs: read portal reply: %w", err)
	}
	var rep apigen.LinkPortalReply
	if err := json.Unmarshal(line, &rep); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("orbs: invalid portal reply: %w", err)
	}
	if !rep.Ok {
		_ = st.Close()
		e := &PortalDialError{Code: "failed"}
		if rep.Code != nil && *rep.Code != "" {
			e.Code = *rep.Code
		}
		if rep.Message != nil {
			e.Message = *rep.Message
		}
		return nil, e
	}
	_ = st.SetReadDeadline(time.Time{})
	return st, nil
}

// userTouch 是一个 orb 的交互合并状态（由 Service.mu 保护）。
type userTouch struct {
	// last 是最近一次成功写库的交互时间；ok=false 表示还没有成功写过。
	last time.Time
	ok   bool
	// inflight 非 nil 时有一次写库正在进行，完成（无论成败）时关闭。
	inflight chan struct{}
}

// TouchUserCoalesced 记一次用户交互；同一 orb 在 min(1s, user_idle/2) 内至多写库一次（写库是同步的）。
// portal 数据面每个已授权请求都调用它，合并后不会让每个子资源请求都写一次库。
//
// 返回即保证「窗口内的某次交互已持久化」：合并时间只在写库成功后发布；有写入在途时，后来者先等它完成
// （此后才去判定可用性，空闲冻结因此能看到这次交互），在途写入失败则由等待者之一重新写；ctx 结束时不再等。
// 不同 orb 的写入互不阻塞。
func (s *Service) TouchUserCoalesced(ctx context.Context, orbID string) {
	window := time.Second
	if half := s.idleCfg().UserIdle.D() / 2; half < window {
		window = half
	}
	for {
		now := s.now()
		s.mu.Lock()
		ut := s.userTouched[orbID]
		if ut == nil {
			ut = &userTouch{}
			s.userTouched[orbID] = ut
		}
		if ch := ut.inflight; ch != nil {
			s.mu.Unlock()
			if s.hookTouchWait != nil {
				s.hookTouchWait(orbID)
			}
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return
			}
		}
		if ut.ok && now.Sub(ut.last) < window && !now.Before(ut.last) {
			s.mu.Unlock()
			return
		}
		ch := make(chan struct{})
		ut.inflight = ch
		s.mu.Unlock()

		if s.hookTouchWrite != nil {
			s.hookTouchWrite(ctx, orbID)
		}
		err := s.touchUser(ctx, orbID, now)
		s.mu.Lock()
		if err == nil {
			ut.last, ut.ok = now, true
		}
		ut.inflight = nil
		close(ch)
		s.mu.Unlock()
		return
	}
}
