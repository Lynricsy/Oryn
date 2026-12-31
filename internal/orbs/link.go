package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/runnerpath"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orbLink 是一条活动的 orbd link。
type orbLink struct {
	orbID string
	gen   uint64
	// pressure 是 orbd 上报的持续紧张的资源（s.mu 保护），随 link 消失。
	pressure []apigen.OrbPressureKind
	// terminals 是 orbd 上报的终端里正在运行的程序（s.mu 保护），随 link 消失。
	terminals []string
	sess      *link.Session
	ctl       *link.Ctl
	// helloCh 在收到 hello 后关闭。
	helloCh chan struct{}
	hello   apigen.LinkCtlHelloParams
	// prepared 在 onHello 完成本 link 的准备工作（portal.configure）之后关闭：任何 setup / resume
	// （onHello 自己或 spawn 完成后的 advance）都等它，保证受管服务拉起时已有 PUBLIC_URL 模板。
	prepared chan struct{}
	// runner 为真时这是 runner 的常驻 orb 的 link（M11b）。
	runner bool
	// sandbox 为真时这是 agent 沙箱的 link（M30）：默认拒绝一切控制面能力，只收 hello 与限速的 metrics.sample。
	sandbox bool
	// check 为真时这是「换人查」的检查环境：控制面能力只放行 checkRequests / checkStreams。
	check bool
	// lastSample 是沙箱 link 上次接受 metrics.sample 的时间（只在 ctl 读循环里读写）。
	lastSample time.Time
	// rejected 为真时发布后的复核没有通过（令牌已吊销 / orb 已删除等）：在关闭 published 之前写入，
	// ctl 处理器等到 published 之后读它，为真则一律不处理。
	rejected bool
	// tokenGen 是建立这条 link 时令牌所属的代数（鉴权时 orb 行的 token_gen）：快照后轮换令牌时，代数更旧的 link
	// 一律关闭（见 rotateToken），不论它是在轮换之前还是轮换事务进行中建立的。
	tokenGen int64
	// remoteIP 是 link 的来源 IP（经本机反代时是 clientip 采信的客户端地址）；协调 orb 的 socketpair 等不是 IP 的为零值。
	remoteIP netip.Addr
	// drain 记录 orbd 发起的流，退役（retireLink）时让在途的出站请求跑完。
	drain *linkDrain
	// streamCtx 是注册流处理器的 ctx，退役或会话结束时取消。
	streamCtx     context.Context
	cancelStreams context.CancelFunc
}

func (l *orbLink) helloSeen() bool {
	select {
	case <-l.helloCh:
		return true
	default:
		return false
	}
}

// HandleRequest 注册 orbd→orynd 的 ctl 请求处理器（如 entries.cursors / entries.append）。
func (s *Service) HandleRequest(method string, fn RequestFunc) {
	s.hmu.Lock()
	s.reqs[method] = fn
	s.hmu.Unlock()
}

// HandleNotify 注册 ctl 通知处理器（如 agent.status）。hello / metrics.sample / setup.log / setup.result 先由本包处理，
// 再交给同名注册处理器（若有）。
func (s *Service) HandleNotify(method string, fn NotifyFunc) {
	s.hmu.Lock()
	s.notifies[method] = fn
	s.hmu.Unlock()
}

// HandleStream 注册 orbd 发起的流处理器（如 agent / blob）；egress 由本包处理。
func (s *Service) HandleStream(t string, fn StreamFunc) {
	s.hmu.Lock()
	s.streams[t] = fn
	s.hmu.Unlock()
}

type linkCtxKey struct{}

// WithLink 给 ctx 记上通知或流来自哪条 link。
func WithLink(ctx context.Context, gen uint64) context.Context {
	return context.WithValue(ctx, linkCtxKey{}, gen)
}

// LinkFrom 返回通知、流处理器的 ctx 所属 link 的代号；0 = 未知。代号全局递增，同一台 orb 上大的更新。
func LinkFrom(ctx context.Context) uint64 {
	gen, _ := ctx.Value(linkCtxKey{}).(uint64)
	return gen
}

// LinkGen 返回 orb 最近一条发布的 link 的代号，它可能已经断开；0 = 本进程里还没连上过。
func (s *Service) LinkGen(orbID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.linkUps[orbID]
}

// Ctl 返回 orb 当前活动 link 的 ctl。
func (s *Service) Ctl(orbID string) (*link.Ctl, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.links[orbID]
	if l == nil {
		return nil, false
	}
	return l.ctl, true
}

// Connected 报告 orb 是否有已完成 hello 的活动 link。
func (s *Service) Connected(orbID string) bool {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	return l != nil && l.helloSeen()
}

// HasFeature 报告 orb 当前有已 hello 的 link，且其 hello 的 features 含 feature（判定同 usable）。
func (s *Service) HasFeature(orbID, feature string) bool {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	return l != nil && l.helloSeen() && slices.Contains(l.hello.Features, feature)
}

// Kick 立即关闭 orb 的活动 link 与正在退役、等在途请求结束的 link（越权、orb 删除或令牌轮换时）。
func (s *Service) Kick(orbID, reason string) {
	s.mu.Lock()
	ls := make([]*orbLink, 0, 1)
	if l := s.links[orbID]; l != nil {
		ls = append(ls, l)
	}
	for l := range s.draining {
		if l.orbID == orbID {
			ls = append(ls, l)
		}
	}
	s.mu.Unlock()
	for _, l := range ls {
		slog.Warn("关闭 orb link", "orb", orbID, "reason", reason)
		_ = l.sess.Close()
	}
}

// waitLink 返回已 hello 的活动 link；没有时至多等待 wait。
func (s *Service) waitLink(ctx context.Context, orbID string, wait time.Duration) *orbLink {
	deadline := time.Now().Add(wait)
	for {
		s.mu.Lock()
		l := s.links[orbID]
		s.mu.Unlock()
		if l != nil && l.helloSeen() {
			return l
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// linkAcceptable 报告 orb 处于 state 时是否接受 link。frozen / stopped / failed / deleting / deleted 一律拒绝：
// 唤醒只由 provider 的 spawn 驱动（spawn 同时轮换令牌），hello 不再能把 orb 拉回来。stopping 也接受，
// 因为从 frozen 停机要先解冻、等 orbd 用新令牌重连后发 shutdown。
func linkAcceptable(state string) bool {
	switch state {
	case StateSpawning, StateConnecting, StateSettingUp, StateResuming, StateReady, StateWaking, StateStopping:
		return true
	}
	return false
}

// LinkHandler 返回 GET /orb/v1/link 的处理器（WebSocket + yamux，Bearer oot_… | ort_…）。
func (s *Service) LinkHandler() http.Handler {
	return http.HandlerFunc(s.serveLink)
}

func (s *Service) serveLink(w http.ResponseWriter, r *http.Request) {
	var orb db.Orb
	var token string
	sess, err := link.Accept(w, r, func(r *http.Request, tok string) error {
		o, err := s.orbForToken(r.Context(), tok)
		if err != nil {
			return err
		}
		if !orbLinkAcceptable(o) {
			return fmt.Errorf("%w: orb %s is %s", link.ErrUnauthorized, o.ID, o.State)
		}
		orb, token = o, tok
		return nil
	})
	if err != nil {
		if errors.Is(err, link.ErrUnauthorized) {
			slog.Debug("orb link 拒绝", "err", err)
		} else {
			slog.Warn("orb link 未建立", "err", err)
		}
		return
	}
	defer sess.Close()
	if IsRunner(orb) {
		// runner 接入即上线：stopped → connecting，hello 之后 → ready
		s.runnerConnecting(r.Context(), orb.ID)
	}
	s.attach(orb, sess, r.RemoteAddr, func(ctx context.Context) error { return s.recheckToken(ctx, orb.ID, token) })
}

// recheckToken 是 WebSocket link 发布后的复核：令牌仍映射到同一台 orb（ort_ 的 provider 未停用、令牌未被换掉；
// oot_ 未被轮换），且 orb 仍接受 link（未删除）。
func (s *Service) recheckToken(ctx context.Context, orbID, token string) error {
	o, err := s.orbForToken(ctx, token)
	if err != nil {
		return err
	}
	if o.ID != orbID {
		return fmt.Errorf("token now belongs to orb %s", o.ID)
	}
	if o.DeletedAt != nil || !orbLinkAcceptable(o) {
		return fmt.Errorf("orb %s is %s", o.ID, o.State)
	}
	return nil
}

// ServeConn 在已建立的字节流上服务协调 orb 的 link（M9 协调宿主分册 H6）：conn 是 orynd 与它拉起的
// `orynd coordinator-host` 之间的 socketpair，对端身份由创建它的进程保证，不再鉴权。orb 须存在、是协调 orb
// 且处于接受 link 的状态，否则关闭 conn 并返回错误。阻塞到 link 断开。
func (s *Service) ServeConn(ctx context.Context, orbID string, conn net.Conn) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		_ = conn.Close()
		return err
	}
	if !orb.Coordinator {
		_ = conn.Close()
		return fmt.Errorf("%w: orb %s is not a coordinator orb", ErrInvalidState, orbID)
	}
	if !linkAcceptable(orb.State) {
		_ = conn.Close()
		return fmt.Errorf("%w: orb %s is %s", ErrInvalidState, orbID, orb.State)
	}
	sess, err := link.NewConnSession(conn, false)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer sess.Close()
	s.attach(orb, sess, "coordinator-host", func(ctx context.Context) error {
		o, err := s.Get(ctx, orbID)
		if err != nil {
			return err
		}
		if !o.Coordinator || !linkAcceptable(o.State) {
			return fmt.Errorf("orb %s is %s", orbID, o.State)
		}
		return nil
	})
	return nil
}

// attach 是 link 建立之后的通用逻辑（WebSocket link 与协调宿主的 socketpair 共用）：等首条 ctl 流、发布 link、
// 复核准入、分派后续流，直到会话结束。
//
// 准入只在升级前鉴权过一次，之后最长 30 秒在等首条 ctl 流，期间吊销 / 删除的 Kick 看不到这条会话。所以先发布
// （此后 Kick 一定能找到它），再用 recheck 复核令牌与 orb 状态；复核通过之前不分派任何 ctl 消息，不通过则关闭。
// 吊销事务提交在复核之前，复核就会失败；提交在复核之后，吊销之后的 Kick 就能在 links 里看到它，没有空窗。
func (s *Service) attach(orb db.Orb, sess *link.Session, remote string, recheck func(context.Context) error) {
	hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	first, err := sess.AcceptStream(hctx)
	cancel()
	if err != nil || first.Header.T != link.StreamCtl {
		slog.Warn("orb link 首条流不是 ctl", "orb", orb.ID, "err", err)
		return
	}
	// ctl 端点先完整构造、link 先发布并通过复核，之后才处理其消息：任何人从 links 里拿到的都是 ctl 已就绪的 link，
	// hello 等回调也不会在发布与复核之前运行。
	published := make(chan struct{})
	l := &orbLink{orbID: orb.ID, sess: sess, helloCh: make(chan struct{}), prepared: make(chan struct{}), runner: IsRunner(orb), sandbox: IsSandbox(orb), check: orb.CheckOnly, tokenGen: orb.TokenGen,
		drain: newLinkDrain()}
	l.streamCtx, l.cancelStreams = context.WithCancel(context.Background())
	defer l.cancelStreams()
	if ap, err := netip.ParseAddrPort(remote); err == nil {
		l.remoteIP = ap.Addr().Unmap()
	}
	l.ctl = link.NewCtl(first, link.CtlHandlers{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			<-published
			if l.rejected {
				return nil, &link.CtlError{Code: "unauthorized", Message: "link rejected"}
			}
			if l.sandbox {
				// 沙箱里跑的是不可信代码：控制面的任何能力都不对它开放
				slog.Warn("沙箱发来 ctl 请求，拒绝", "orb", orb.ID, "method", method)
				return nil, &link.CtlError{Code: CodeSandboxUnsupported, Message: method + " is not available to a sandbox"}
			}
			if l.runner && !runnerRequestAllowed(method) {
				// runner 不可信：只放行它正常流程会发的请求（控制面的密钥不去 runner）
				slog.Warn("runner 发来不允许的 ctl 请求", "orb", orb.ID, "method", method)
				return nil, &link.CtlError{Code: CodeRunnerUnsupported, Message: method + " is not available to a runner"}
			}
			if l.check && !checkRequests[method] {
				slog.Warn("检查环境发来不允许的 ctl 请求", "orb", orb.ID, "method", method)
				return nil, &link.CtlError{Code: CodeCheckRestricted, Message: method + " is not available while checking someone else's work"}
			}
			s.hmu.RLock()
			fn := s.reqs[method]
			s.hmu.RUnlock()
			if fn == nil {
				return nil, link.ErrMethodNotFound
			}
			return fn(ctx, orb.ID, params)
		},
		OnNotify: func(ctx context.Context, method string, params json.RawMessage) {
			<-published
			if l.rejected {
				return
			}
			if l.sandbox && !l.sandboxNotifyAllowed(method) {
				return
			}
			if l.runner && !runnerNotifyAllowed(method) {
				slog.Warn("runner 发来不允许的 ctl 通知，忽略", "orb", orb.ID, "method", method)
				return
			}
			s.onNotify(ctx, l, method, params)
		},
	})
	s.mu.Lock()
	s.linkGen++
	l.gen = s.linkGen
	l.streamCtx = WithLink(l.streamCtx, l.gen)
	s.linkUps[orb.ID] = l.gen
	delete(s.linkDown, orb.ID)
	delete(s.respawning, orb.ID)
	old := s.links[orb.ID]
	s.links[orb.ID] = l
	var firing *runnerTimer
	if l.runner {
		// 新 link 到来：取消上一条 link 断开时起的离线定时器。与发布同在 s.mu 下：定时器回调要么看到本 link
		// 而放弃，要么已在提交离线（firing），本 link 等它提交完再处理 hello（hello 会把 stopped 拉回来）。
		firing = s.cancelRunnerOfflineLocked(orb.ID)
	}
	s.mu.Unlock()
	if s.hookLinkPublished != nil {
		s.hookLinkPublished(orb.ID)
	}
	if firing != nil {
		if hookRunnerLinkAwaitsOffline != nil {
			hookRunnerLinkAwaitsOffline(orb.ID)
		}
		<-firing.done
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := recheck(rctx); err != nil {
		slog.Warn("orb link 发布后复核未通过，关闭", "orb", orb.ID, "err", err)
		l.rejected = true
	}
	rcancel()
	close(published)
	if old != nil {
		slog.Info("orb link 被新连接替换", "orb", orb.ID)
		s.retireLink(old, "replaced")
	}
	if l.rejected {
		// 先从 links 撤下再关会话：对端一看到会话关闭，控制面就已不再把这条被拒的 link 当作在线（Ctl / Connected）。
		s.onLinkDown(l)
		_ = sess.Close()
		return
	}
	slog.Info("orb link 已连接", "orb", orb.ID, "remote", remote)

	// orbd 关闭 ctl（重拨）时只让 link 退役：它可能还留着这条会话等在途的出站请求跑完
	go func() {
		<-l.ctl.Done()
		s.retireLink(l, "ctl closed")
	}()
	for {
		// 退役期间照常接收（新流随即被关闭）：不接收的流在 yamux 里超时会关掉整个会话
		st, err := sess.AcceptStream(context.Background())
		if err != nil {
			var he *link.HeaderError
			if errors.As(err, &he) && !sess.IsClosed() {
				slog.Warn("orb 流头无效", "orb", orb.ID, "err", err)
				continue
			}
			break
		}
		if l.sandbox {
			// 沙箱不发起任何流（含 egress）：它没有凭据可借，也不该经控制面出站
			slog.Warn("沙箱发起流，关闭", "orb", orb.ID, "t", st.Header.T)
			_ = st.Close()
			continue
		}
		switch st.Header.T {
		case link.StreamEgress:
			// runner 只有记忆专用通道（M16）：控制面的模型与 git 密钥不去 runner，其余出站路径一律 403
			s.serveEgress(orb.ID, st, l.runner, l.drain)
		case link.StreamCtl:
			slog.Warn("重复的 ctl 流，关闭 link", "orb", orb.ID)
			_ = st.Close()
			_ = sess.Close()
		default:
			if l.check && !checkStreams[st.Header.T] {
				slog.Warn("检查环境发起不允许的流，关闭", "orb", orb.ID, "t", st.Header.T)
				_ = st.Close()
				continue
			}
			s.hmu.RLock()
			fn := s.streams[st.Header.T]
			s.hmu.RUnlock()
			if fn == nil {
				slog.Warn("未知流类型", "orb", orb.ID, "t", st.Header.T)
				_ = st.Close()
				continue
			}
			if !l.drain.addOther(st) {
				_ = st.Close()
				continue
			}
			go func() {
				fn(l.streamCtx, orb.ID, st.Header, st)
				_ = st.Close()
				if l.drain.doneOther(st) {
					discardAfterRetire(st)
				}
			}()
		}
	}
	s.onLinkDown(l)
}

func (s *Service) onNotify(ctx context.Context, l *orbLink, method string, params json.RawMessage) {
	switch method {
	case string(apigen.MethodHello):
		var h apigen.LinkCtlHelloParams
		if err := json.Unmarshal(params, &h); err != nil {
			slog.Warn("hello 参数无效", "orb", l.orbID, "err", err)
			return
		}
		if l.helloSeen() {
			slog.Warn("重复的 hello，忽略", "orb", l.orbID)
			return
		}
		// S4：hello 的字段会落库并推给所有客户端，先按上限收紧（之后各处只用收紧后的值）
		l.hello = sanitizeHello(l.orbID, h)
		h = l.hello
		// 只做保存的临时 orbd（keeper.go）不改记下的版本：orb 平时跑的还是原来那个
		if ov, av := h.OrbdVersion, h.AgentVersion; !slices.Contains(h.Features, FeatureArchiveKeeper) {
			if err := s.st.Q.SetOrbHello(ctx, db.SetOrbHelloParams{OrbdVersion: &ov, AgentVersion: &av, ID: l.orbID}); err != nil {
				slog.Warn("记录 orb 版本失败", "orb", l.orbID, "err", err)
			}
		}
		close(l.helloCh)
		slog.Info("orbd hello", "orb", l.orbID, "orbd", h.OrbdVersion, "agent", h.AgentVersion, "threads", len(h.Threads))
		s.goAdvance(l.orbID, func() { s.onHello(l) })
	case string(apigen.MethodMetricsSample):
		var m apigen.OrbMetricSample
		if err := json.Unmarshal(params, &m); err != nil {
			slog.Warn("metrics.sample 参数无效", "orb", l.orbID, "err", err)
			return
		}
		f64 := func(p *float32) float64 { // 旧 orbd 不报：记 0（未知）
			if p == nil {
				return 0
			}
			return float64(*p)
		}
		if err := s.st.Q.InsertOrbSample(ctx, db.InsertOrbSampleParams{
			OrbID: l.orbID, Ts: m.TS, CpuPct: float64(m.CPUPct), MemUsedMb: int64(m.MemUsedMB), MemLimitMb: int64(m.MemLimitMB),
			DiskUsedMb: int64(m.DiskUsedMB), NetRxBytes: m.NetRxBytes, NetTxBytes: m.NetTxBytes,
			CpuLimitCores: f64(m.CPULimitCores), MemCacheMb: f64(m.MemCacheMB),
		}); err != nil {
			slog.Warn("写入 orb 采样失败", "orb", l.orbID, "err", err)
		}
		s.setPressure(ctx, l, m.Pressure)
		s.setTerminals(ctx, l, m.Terminals)
	case string(apigen.MethodSetupLog):
		s.onSetupLog(l.orbID, params)
	case string(apigen.MethodSetupResult):
		s.onSetupResult(ctx, l.orbID, params)
	case string(apigen.MethodServicesState):
		s.onServicesState(ctx, l.orbID, params)
	case string(apigen.MethodDesktopState):
		s.onDesktopState(ctx, l.orbID, params)
	}
	s.hmu.RLock()
	fn := s.notifies[method]
	s.hmu.RUnlock()
	switch {
	case fn != nil:
		fn(WithLink(ctx, l.gen), l.orbID, params)
	case method == string(apigen.MethodHello), method == string(apigen.MethodMetricsSample),
		method == string(apigen.MethodSetupLog), method == string(apigen.MethodSetupResult),
		method == string(apigen.MethodServicesState), method == string(apigen.MethodDesktopState):
	default:
		slog.Debug("未处理的 ctl 通知", "orb", l.orbID, "method", method)
	}
}

// onHello 按 orb 当前状态推进：connecting → setup / resume；其余可接受状态只记录 link 已连上
// （spawning / waking 在 spawn 任务完成、进入 connecting 时由 advance 接手）。支持 portal 的 orbd
// 先收到 portal.configure，之后才关闭 prepared 放行 setup / resume（setup / resume 结束时 orbd 会拉起
// 受管服务，届时已有 PUBLIC_URL 模板）；支持出口转发器的普通 orb 接着收到 desktop.proxy（M36，setup 脚本运行之前
// 桌面浏览器的出口已经定好）。无论成败 prepared 都会关闭。
func (s *Service) onHello(l *orbLink) {
	if s.hookHelloStart != nil {
		s.hookHelloStart(l.orbID)
	}
	ctx := context.Background()
	orb, err := s.Get(ctx, l.orbID)
	if err == nil && orb.State == StateReady && !l.runner && !l.sandbox && !orb.Coordinator && helloUnconfigured(l.hello) {
		// orbd 进程重启过（宿主重启后容器在控制面不知情时被拉起）：工作目录、setup 环境等进程内配置都没了，orb 却仍是
		// ready。退回 connecting，由本 link 重走 resume（与 runner 重连同理）。放在 portal / 出口下发之前，尽量缩短线程把
		// agent 启动到未配置的 orbd 上的窗口。
		if _, _, err := s.transition(ctx, orb.ID, StateReady, StateConnecting, map[string]any{"reason": unconfiguredReason}); err != nil {
			slog.Warn("未配置的 orbd 重连时状态更新失败", "orb", orb.ID, "err", err)
		}
		orb, err = s.Get(ctx, l.orbID)
	}
	if err == nil && orbLinkAcceptable(orb) && !l.sandbox && slices.Contains(l.hello.Features, FeaturePortal) {
		s.portalConfigure(ctx, l)
	}
	if err == nil && orbLinkAcceptable(orb) && desktopProxyEligible(orb, l) {
		s.desktopProxyOnHello(ctx, l)
	}
	close(l.prepared)
	if err != nil {
		return
	}
	if !orbLinkAcceptable(orb) {
		s.Kick(orb.ID, "orb is "+orb.State)
		return
	}
	if l.runner {
		// 目录与特性先落库，再进入 ready：线程看到 runner 在线时一定能看到它声明的目录
		s.runnerHello(ctx, l)
		switch {
		case orb.State == StateStopped:
			// 离线定时器恰在本 link 发布之前到期
			s.runnerConnecting(ctx, orb.ID)
			if orb, err = s.Get(ctx, l.orbID); err != nil {
				return
			}
		case orb.State == StateReady && slices.Contains(l.hello.Features, FeatureOmpHomeApply):
			// 离线宽限期内重连（M21）：对端可能是重启过、还没有配置的 orbd，先退回 connecting，由 runnerReady 重新下发配置
			// 再进 ready（期间线程不向它发 agent.start）
			if _, _, err := s.transition(ctx, orb.ID, StateReady, StateConnecting, map[string]any{"reason": "runner link"}); err != nil {
				slog.Warn("runner 重连状态更新失败", "orb", orb.ID, "err", err)
			}
			if orb, err = s.Get(ctx, l.orbID); err != nil {
				return
			}
		}
	}
	if orb.State == StateConnecting {
		s.runPhase(l)
	}
	s.emitLink(ctx, EventLinkUp, orb, l.gen)
}

// unconfiguredReason 是 ready 的 orb 因 orbd 重启过、尚未配置（hello 的 configured = false）而退回 connecting 的事件原因。
const unconfiguredReason = "orbd unconfigured"

// helloUnconfigured 报告 hello 是否声明 orbd 本进程还没收到过 setup.run / resume.run；旧 orbd 不带该字段，按已配置处理。
func helloUnconfigured(h apigen.LinkCtlHelloParams) bool {
	return h.Configured != nil && !*h.Configured
}

// advance 在 orb 进入 connecting 后检查是否已有完成 hello 的 link，有则开始 setup / resume。
func (s *Service) advance(orbID string) {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l != nil && l.helloSeen() {
		s.goAdvance(orbID, func() { s.runPhase(l) })
	}
}

// runPhase 执行 connecting → setting_up（首次）/ resuming（唤醒）→ ready。先等本 link 准备完成
// （见 orbLink.prepared）；link 在此期间断开则放弃，由新 link 的 hello 重来。
//
// M11a：刚被认领的池 orb（pool_state = claimed）即使已 ready 过也用 setup.run（阶段名仍是 resuming）并置
// repo.update；setup.run 应答之后、BeforeReady 之前按需发布项目快照；setup 失败的 warming 池 orb 不进 ready、直接回收；
// 进入 ready 时 warming → idle、claimed → 离开池。
//
// S-P1-2：这次 setup.run 之后可能发布快照、且 orbd 支持 setup-defer-resume 时，setup.run 只跑 setup（deferResume），
// 快照拍完（无论发布成败）再单独 resume.run，快照里只留 setup 的产物；resume 的运行记录由 orbd 照常经 setup.result
// 上报。拍快照或 resume 期间 link 断开（sysbox 快照会停机再启动）则退回 connecting 由新 link 重跑本阶段：完成标记
// 已在，setup 不再执行、也就不再发布，deferResume 照旧，resume 随后补上。
//
// 工作区正在保存或等着导入的 orb 在这里搁置，见 hold.go。
func (s *Service) runPhase(l *orbLink) {
	select {
	case <-l.prepared:
	default:
		if s.hookAwaitPrepared != nil {
			s.hookAwaitPrepared(l.orbID)
		}
		select {
		case <-l.prepared:
		case <-l.ctl.Done():
			return
		}
	}
	ctx := context.Background()
	if l.runner {
		s.runnerReady(ctx, l)
		return
	}
	if l.sandbox {
		s.sandboxReady(ctx, l)
		return
	}
	held, err := s.hold(ctx, l.orbID)
	if err != nil {
		slog.Warn("开始 setup / resume 之前读取搁置状态失败，由周期对账重来", "orb", l.orbID, "err", err)
		return
	}
	if held == holdSource {
		slog.Info("orb 的工作区正在保存，不启动服务与 agent", "orb", l.orbID)
		return
	}
	if slices.Contains(l.hello.Features, FeatureArchiveKeeper) {
		s.dismissKeeper(ctx, l)
		return
	}
	everReady, err := s.st.Q.OrbEverReady(ctx, l.orbID)
	if err != nil {
		slog.Warn("查询 orb 历史失败", "orb", l.orbID, "err", err)
		return
	}
	cur, err := s.Get(ctx, l.orbID)
	if err != nil {
		return
	}
	if everReady && cur.PoolState == nil && l.hello.FreshHome != nil && *l.hello.FreshHome {
		// 就绪过的 orb 连上来的却是一台没用过的机器（dispatch 脚本新建了一台、有人手工重建了容器）：不在上面启动 agent
		msg := lostError(missingReplaced, "the machine that connected is a new, empty one")
		ch, err := s.transitionTx(ctx, l.orbID, StateConnecting, StateFailed, map[string]any{"reason": msg},
			transitionOpts{lost: strings.TrimPrefix(msg, jobs.LostPrefix)})
		if err != nil {
			slog.Warn("记录 orb 的机器被换成空的失败，由周期对账重来", "orb", l.orbID, "err", err)
		}
		s.publish(ch)
		return
	}
	claimed := derefStr(cur.PoolState) == PoolClaimed
	phase, method := StateSettingUp, apigen.MethodSetupRun
	if everReady {
		phase, method = StateResuming, apigen.MethodResumeRun
		if claimed {
			method = apigen.MethodSetupRun
		}
	}
	orb, moved, err := s.transition(ctx, l.orbID, StateConnecting, phase, nil)
	if err != nil {
		slog.Warn("开始 setup / resume 时状态更新失败，由周期对账重来", "orb", l.orbID, "err", err)
	}
	if err != nil || !moved {
		return
	}
	// linkLost 处理 ctl 调用因 link 断开失败：退回 connecting（开始 hello 计时），若新 link 已 hello 则立即重来。
	linkLost := func(during string) {
		slog.Info(during+"期间 link 断开", "orb", l.orbID, "phase", phase)
		if moved, _ := s.settle(ctx, l.orbID, phase, StateConnecting, map[string]any{"reason": "link lost during " + phase}); moved {
			s.advance(l.orbID)
		}
	}
	fail := func(reason string) {
		_, _ = s.settle(ctx, l.orbID, phase, StateFailed, map[string]any{"reason": reason})
	}
	gen := s.policyGeneration() // 读配置之前取代际：期间项目门禁被改时不写回旧策略（由 policyFor 按需重建）
	planAt := s.now().UnixMilli()
	var plan SetupPlan
	if s.setup != nil {
		plan, err = s.setup.Plan(ctx, orb)
		if err != nil {
			slog.Warn("生成 setup 参数失败", "orb", l.orbID, "err", err)
			if store.Busy(err) {
				// 数据库暂时忙不算环境坏了：退回 connecting，由周期对账重来
				_, _ = s.settle(ctx, l.orbID, phase, StateConnecting, map[string]any{"reason": "database busy during " + phase})
				return
			}
			fail(err.Error())
			return
		}
	} else {
		plan.Params = apigen.LinkCtlSetupRunParams{GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{}}
	}
	hash := plan.ConfigHash
	// 关联仓库（M53）：orbd 不认识时不下发清单，等着克隆的挂载直接置为 failed
	linkedOK := slices.Contains(l.hello.Features, FeatureLinkedRepos)
	if !linkedOK {
		plan.Params.LinkedRepos, plan.Params.LinkedSeeds = nil, nil
		s.failPendingLinked(ctx, l.orbID, linkedTooOld)
	}
	if plan.Params.Repo != nil && s.wantRepoUpdate(ctx, l, orb, everReady) {
		plan.Params.Repo.Update = new(true)
	}
	pristine := phase == StateSettingUp
	canDefer := slices.Contains(l.hello.Features, FeatureSetupDeferResume)
	if held == holdTarget && !canDefer {
		fail("orbd does not support importing a workspace before resume (setup-defer-resume)")
		return
	}
	deferResume := held == holdTarget ||
		pristine && method == apigen.MethodSetupRun && canDefer && s.mayPublish(ctx, orb, hash)
	if deferResume {
		plan.Params.DeferResume = new(true)
	}
	s.setPolicy(l.orbID, plan.Egress, gen)
	// 本地协调宿主只做受管准备，不跑用户脚本。慢盘或文件占用时保持在本阶段，
	// ctl 断开仍会立即解除 Call 并走 linkLost；普通 orb 保留原有脚本上限。
	cctx := ctx
	if !orb.Coordinator {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, s.cfg.SetupTimeout)
		defer cancel()
	}
	var res apigen.LinkCtlSetupRunResult
	err = l.ctl.Call(cctx, string(method), plan.Params, &res)
	if err != nil {
		if errors.Is(err, link.ErrCtlClosed) || l.ctl.Err() != nil {
			linkLost("setup / resume ")
			return
		}
		slog.Warn("setup / resume 失败", "orb", l.orbID, "phase", phase, "err", err)
		fail(err.Error())
		return
	}
	if method == apigen.MethodSetupRun && res.Ok && res.SetupRan {
		// CP-5：只有真正跑过并成功的 setup 才改变环境已应用的配置；resume 与跳过的 setup 不算
		s.recordAppliedHash(ctx, l.orbID, hash)
	}
	if linkedOK && !deferResume {
		s.applyLinkedResults(ctx, l.orbID, planAt, plan.Params.LinkedRepos, res.LinkedRepos)
	}
	detail := map[string]any{"ok": res.Ok, "setupRan": res.SetupRan, "durationMs": res.DurationMs}
	if !res.Ok {
		// 脚本失败不阻塞线程：orb 仍进入 ready（agent 要启动才能修复脚本），日志已经 setup.log 上报。
		if res.SetupError != nil {
			detail["setupError"] = *res.SetupError
		}
		slog.Warn("orb setup 脚本失败（继续）", "orb", l.orbID, "phase", phase, "err", detail["setupError"])
		if derefStr(orb.PoolState) == PoolWarming && s.failWarming(ctx, orb) {
			// 没有线程在等的池 orb：setup 失败就回收（项目退避 1 小时），不进 ready
			return
		}
		if derefStr(orb.PoolState) == PoolPrebuild {
			// 构建 orb（M35）：setup 失败就回收，目标提交进入失败退避，不进 ready
			s.failPrebuild(ctx, orb.ID, fmt.Sprint(detail["setupError"]))
			return
		}
	}
	if s.afterSetupSnapshot(ctx, l, orb, res, pristine, claimed, hash) && l.ctl.Err() != nil {
		// 提交快照期间容器被暂停或停机、link 断开：由新 link 重跑本阶段（完成标记已在，不会再次发布）。
		linkLost("快照")
		return
	}
	if held == holdTarget && !s.awaitImport(ctx, l) {
		linkLost("等待导入工作区")
		return
	}
	if deferResume {
		rp := plan.Params
		rp.DeferResume = nil
		rctx, rcancel := context.WithTimeout(ctx, s.cfg.SetupTimeout)
		var rres apigen.LinkCtlSetupRunResult
		err := l.ctl.Call(rctx, string(apigen.MethodResumeRun), rp, &rres)
		rcancel()
		if err != nil {
			if errors.Is(err, link.ErrCtlClosed) || l.ctl.Err() != nil {
				linkLost("推迟的 resume ")
				return
			}
			slog.Warn("推迟的 resume 失败", "orb", l.orbID, "phase", phase, "err", err)
			fail(err.Error())
			return
		}
		detail["resumeOk"] = rres.Ok
		if linkedOK {
			s.applyLinkedResults(ctx, l.orbID, planAt, rp.LinkedRepos, rres.LinkedRepos)
		}
	}
	if h := s.desktopHooksFor(l); h != nil {
		// Profile 必须在 agent 启动（ready）之前定下来。期间 link 断开则 Profile 可能没定好：
		// 与 setup 期间断开同样退回 connecting，由新 link 重跑本阶段（setup 有完成标记，不会重复执行脚本）。
		h.BeforeReady(ctx, l.orbID)
		if l.ctl.Err() != nil {
			linkLost("Profile 同步")
			return
		}
	}
	// M35：构建 orb 进 ready 即构建结束，按项目预热台数转为 idle 池 orb（D2），否则随后回收
	prebuild := derefStr(orb.PoolState) == PoolPrebuild
	keep := prebuild && s.prebuildKeep(ctx, orb)
	// 关联仓库在进 ready 之前按最新的 orb 定下来：本阶段进行中才写入的挂载（例如线程认领了还在预热的池 orb）同步克隆一次；
	// 这次下发过种子、期间 orb 却被线程认领了（认领 warming 只清掉 pool_state，不重跑本阶段）时，即使线程一个都没挂
	// 也按线程的清单重做一次，删掉没挂载的种子。进 ready 的事务里复核认领状态，复核时才被认领的退回这里再做一次。
	seeded := linkedOK && len(plan.Params.LinkedSeeds) > 0
	staleSeeds := func(o db.Orb) bool { return seeded && !seedsFor(o) }
	ready := false
	for {
		cur, err := s.Get(ctx, l.orbID)
		if err != nil {
			slog.Warn("读取 orb 失败", "orb", l.orbID, "err", err)
			return
		}
		if linkedOK && (staleSeeds(cur) || s.pendingLinked(ctx, l.orbID)) {
			if staleSeeds(cur) {
				// 按线程的清单（不带种子）重做之后，种子已经定下去留；失败也不再拦着进 ready
				seeded = false
			}
			unlock := s.lockLinked(l.orbID)
			err := s.linkedApply(ctx, l, cur)
			unlock()
			if err != nil {
				if l.ctl.Err() != nil {
					linkLost("关联仓库同步")
					return
				}
				slog.Warn("进 ready 前同步关联仓库失败（继续）", "orb", l.orbID, "err", err)
			}
		}
		ch, err := s.transitionTx(ctx, l.orbID, phase, StateReady, detail, transitionOpts{
			guard: func(o db.Orb) bool { return !staleSeeds(o) },
			then: func(t *txn) error {
				var err error
				switch derefStr(t.orb.PoolState) {
				case PoolWarming:
					_, err = t.q.SetOrbPoolState(t.ctx, db.SetOrbPoolStateParams{PoolState: new(PoolIdle), ID: t.orb.ID, Seen: PoolWarming})
				case PoolClaimed:
					_, err = t.q.SetOrbPoolState(t.ctx, db.SetOrbPoolStateParams{PoolState: nil, ID: t.orb.ID, Seen: PoolClaimed})
				case PoolPrebuild:
					if keep {
						_, err = t.q.SetOrbPoolState(t.ctx, db.SetOrbPoolStateParams{PoolState: new(PoolIdle), ID: t.orb.ID, Seen: PoolPrebuild})
					}
				}
				return err
			},
		})
		if err != nil {
			slog.Warn("进入 ready 时状态更新失败，由周期对账重来", "orb", l.orbID, "phase", phase, "err", err)
			break
		}
		if ch != nil {
			s.publish(ch)
			ready = true
			break
		}
		// 没有变化：要么状态已被别人移走，要么复核时发现刚被认领（种子待定）——后者回到循环开头重做
		if cur, err := s.Get(ctx, l.orbID); err != nil || cur.State != phase || !staleSeeds(cur) {
			break
		}
	}
	if ready && prebuild {
		s.endPrebuild(ctx, l.orbID, "构建结束但没有发布快照（原因见 orb 事件）")
		if !keep {
			s.retirePoolOrb(ctx, l.orbID, PoolPrebuild, "prebuild_done")
		}
	}
	if ready && s.pendingLinked(ctx, l.orbID) {
		// 补同步之后、进 ready 之前又写入的挂载：SyncLinked 那时看到的不是 ready，不会处理（orbd 不支持时由它置为 failed）
		go func() {
			if err := s.syncLinked(context.WithoutCancel(ctx), l.orbID, true); err != nil {
				slog.Warn("同步关联仓库失败", "orb", l.orbID, "err", err)
			}
		}()
	}
}

func (s *Service) onLinkDown(l *orbLink) {
	s.mu.Lock()
	current := s.links[l.orbID] == l
	if current {
		delete(s.links, l.orbID)
		s.linkDown[l.orbID] = s.now()
	}
	// 退出时只摘掉连接。已经开始的断链检查会借用读连接，须在关库前收尾。
	handle := current && !s.closed
	if handle {
		s.bg.Add(1)
	}
	s.mu.Unlock()
	slog.Info("orb link 断开", "orb", l.orbID, "current", current)
	if !handle {
		return
	}
	defer s.bg.Done()
	ctx := context.Background()
	orb, err := s.Get(ctx, l.orbID)
	if err != nil {
		return
	}
	if fn := s.hookLinkDown.Load(); fn != nil {
		(*fn)(l.orbID)
	}
	s.emitLink(ctx, EventLinkDown, orb, l.gen)
	if l.runner {
		s.armRunnerOffline(l.orbID)
		return
	}
	switch orb.State {
	case StateReady:
		if s.inUse(ctx, l.orbID) {
			s.reviveSoon(l.orbID)
		}
	case StateConnecting, StateSettingUp, StateResuming:
		s.reviveSoon(l.orbID)
	}
}

// hello 字段的上限（S4）：这些值会落库（orbs 版本、runners 行）并随 Orb / Runner 视图推给所有客户端，
// 而 ctl 单行上限有 96 MiB。超限截断或丢弃，不拒绝 link。
const (
	// 特性按解码后的字节数计费，每项另计引号和分隔符，短名称也有成本。不按 JSON 转义后的长度计费。
	helloFeatureBudget   = 4 << 10
	helloFeatureOverhead = 3
	maxHelloFeatureLen   = 64
	maxHelloDirs         = 64
	maxHelloPathLen      = 4096
	maxHelloTextLen      = 255
)

// sanitizeHello 按上报顺序保留预算内的合法特性。runner.dirs 只留前 64 个合规项
// （path 非空、≤4096 B、按 hello.os 是绝对路径、无控制字符，落库为 runnerpath.Clean 的线上形式）。
// name / hostname / os / arch / orbdVersion / agentVersion 去控制字符并截到 255 B。
func sanitizeHello(orbID string, h apigen.LinkCtlHelloParams) apigen.LinkCtlHelloParams {
	h.OrbdVersion = clipText(h.OrbdVersion, maxHelloTextLen)
	h.AgentVersion = clipText(h.AgentVersion, maxHelloTextLen)
	h.Os = clipText(h.Os, maxHelloTextLen)
	h.Arch = clipText(h.Arch, maxHelloTextLen)
	if h.Features != nil {
		remaining := helloFeatureBudget
		feats := make([]string, 0, min(len(h.Features), helloFeatureBudget/(1+helloFeatureOverhead)))
		for _, f := range h.Features {
			if f == "" || len(f) > maxHelloFeatureLen || hasControl(f) {
				continue
			}
			cost := len(f) + helloFeatureOverhead
			if cost > remaining {
				slog.Warn("orbd hello 特性列表超出预算，已截断", "orb", orbID, "budgetBytes", helloFeatureBudget, "kept", len(feats))
				break
			}
			remaining -= cost
			feats = append(feats, f)
		}
		h.Features = feats
	}
	if h.Runner != nil {
		info := apigen.LinkRunnerInfo{Hostname: clipText(h.Runner.Hostname, maxHelloTextLen)}
		if h.Runner.Dirs != nil {
			info.Dirs = make([]apigen.RunnerDir, 0, min(len(h.Runner.Dirs), maxHelloDirs))
			for _, d := range h.Runner.Dirs {
				if len(info.Dirs) == maxHelloDirs {
					break
				}
				if d.Path == "" || len(d.Path) > maxHelloPathLen || hasControl(d.Path) {
					continue
				}
				clean, ok := runnerpath.Clean(h.Os, d.Path)
				if !ok {
					continue
				}
				info.Dirs = append(info.Dirs, apigen.RunnerDir{Path: clean, Name: clipText(d.Name, maxHelloTextLen), Git: d.Git})
			}
		}
		h.Runner = &info
	}
	return h
}

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// clipText 去掉 s 里的控制字符，并按 UTF-8 字符边界截到至多 n 字节。
func clipText(s string, n int) string {
	if len(s) <= n && !hasControl(s) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > n {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
