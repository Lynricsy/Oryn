package orbs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// runner（M11b，计划 7.1）：用户自己的机器以 `orbd run --runner --dir …` 主动接入。
// runner = 一行 driver='runner' 的 provider（令牌 ort_ 的哈希存在 providers.token_hash）+ 一台 kind='runner' 的常驻 orb
// + 一行 runners（最近一次 hello 的主机名、目录与特性）。runner 的 orb 没有 provider 进程：从不入队任务，
// 状态只随 link 变化——接入时 stopped → connecting → ready，断开超过 RunnerOfflineGrace 后 → stopped。

const (
	// KindOrb / KindRunner 是 orbs.kind 的取值。
	KindOrb    = "orb"
	KindRunner = "runner"
	// DriverRunner 是 runner 的 provider 行的 driver。
	DriverRunner = "runner"
	// FeatureTerminal 表示终端面板可用（runner 只在带 --terminal 时上报；未上报时不发 terminal_configure）。
	FeatureTerminal = "terminal"
	// FeatureAnyDir 表示 runner 服务任意绝对目录，而不只是 --dir 声明的（桌面 App 托管的本机 Agent 带 --any-dir）。
	FeatureAnyDir = "any-dir"
	// FeatureMetrics 表示 orbd 上报 metrics.sample。
	FeatureMetrics = "metrics"
	// HeaderWorkdir 是转给 orbd 本机 API 的线程工作目录请求头（runner 形态必填）。
	HeaderWorkdir = "X-Oryn-Workdir"
	// RunnerOfflineGrace 是 runner 的 link 断开后仍保持原状态的时长：期间重连不改变状态，到期仍无 link 才 → stopped。
	RunnerOfflineGrace = 30 * time.Second
	// RunnerApplyRetryBase / RunnerApplyRetryMax 是 runner 配置下发失败后重试的退避：首次 RunnerApplyRetryBase，
	// 逐次翻倍，不超过 RunnerApplyRetryMax。
	RunnerApplyRetryBase = 5 * time.Second
	RunnerApplyRetryMax  = 60 * time.Second
)

var (
	// ErrRunnerOffline 表示 runner 不在线（其 orb 为 stopped），只能等它自己重新接入。
	ErrRunnerOffline = errors.New("orbs: runner offline")
	// ErrRunnerUnsupported 表示 runner 的 orb 不支持该操作（冻结 / 停机 / 删除 / 快照 / 以它为源新建）。
	ErrRunnerUnsupported = errors.New("orbs: operation not supported on a runner")
)

// CodeRunnerUnsupported 是 runner 的 link 发来不允许的 ctl 请求时回的错误码（同 REST 的 runner_unsupported）。
const CodeRunnerUnsupported = "runner_unsupported"

// runnerRequests / runnerNotifies 是 runner 的 link 上放行的 orbd→orynd ctl 请求与通知：只有 runner 形态的 orbd
// 正常流程会发的（转录上报、agent 状态、终端缺口、指标，重写配置前的 config.keep，以及 runner.sock 转来的 artifact.call、library.put、refs.list 与 rules.get——
// 处理器按线程校验调用方：artifact.call 只看得到自己线程的 artifact，library.put 与 refs.list 的调用方须是本 orb 上未归档的
// 工作线程，library.put 的字节经同一 link 的 library.fetch 取回，refs.list 只回可引用对象的元数据、密钥永不含值，rules.get 只回管得着这条线程的规矩正文）。
// thread.* / schedule.* / project.scripts.* 只经 orbd.sock 转发，runner 不监听 orbd.sock；其余文件库方法（library.sync 等）只属于协调宿主；
// setup / 受管服务 / 桌面的通知 runner 也没有。
// 被攻破的 runner 发其余方法时，请求回 runner_unsupported，通知丢弃（S2：控制面的密钥与建 orb 的能力不去 runner）。
// computer.update（M19）同样不在表里：工具执行器只在普通 orb 上，runner 发来的一律丢弃。SSH（M21）只走 `ssh` 流，
// 不需要 ctl 请求（ssh.call 的 ssh_exec_many 工具 runner 不注册）。
var (
	runnerRequests = map[string]bool{
		string(apigen.MethodEntriesCursors): true,
		string(apigen.MethodEntriesAppend):  true,
		string(apigen.MethodArtifactCall):   true,
		string(apigen.MethodLibraryPut):     true,
		string(apigen.MethodRefsList):       true,
		string(apigen.MethodRulesGet):       true,
		string(apigen.MethodConfigKeep):     true,
	}
	runnerNotifies = map[string]bool{
		string(apigen.MethodHello):            true,
		string(apigen.MethodAgentStatus):      true,
		string(apigen.MethodTerminalGap):      true,
		string(apigen.MethodEntriesReset):     true,
		string(apigen.MethodEntriesResetDone): true,
		string(apigen.MethodMetricsSample):    true,
	}
)

func runnerRequestAllowed(method string) bool { return runnerRequests[method] }

func runnerNotifyAllowed(method string) bool { return runnerNotifies[method] }

// Runner 是一个 runner 的完整信息。
type Runner struct {
	// Name 与 CreatedAt 取自其 provider 行。
	Name      string
	CreatedAt int64
	Orb       db.Orb
	Row       db.Runner
	// Dirs / Features 是最近一次 hello 上报的（runners.dirs / features 解析后）。
	Dirs     []apigen.RunnerDir
	Features []string
}

// Online 报告 runner 是否在线（其 orb 为 ready）。
func (r Runner) Online() bool { return r.Orb.State == StateReady }

// IsRunner 报告 orb 是否是 runner 的常驻 orb。
func IsRunner(o db.Orb) bool { return o.Kind == KindRunner }

// SetWorkdir 在线程有工作目录时给发往 orbd 本机 API 的请求加 X-Oryn-Workdir（runner 形态必填；普通 orb 不带）。
func SetWorkdir(h http.Header, cwd *string) {
	if cwd != nil && *cwd != "" {
		h.Set(HeaderWorkdir, *cwd)
	}
}

func parseRunnerDirs(raw string) []apigen.RunnerDir {
	out := []apigen.RunnerDir{}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []apigen.RunnerDir{}
	}
	return out
}

func parseFeatures(raw string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

// RunnerView 把 ListRunners 的一行转换成 API 形态。
func RunnerView(r db.ListRunnersRow) apigen.Runner {
	out := apigen.Runner{
		ID: r.ProviderID, Name: r.Name, Online: r.OrbState == StateReady, OrbID: r.OrbID, CreatedAt: r.CreatedAt,
		Dirs: parseRunnerDirs(r.Dirs), Features: parseFeatures(r.Features), LastSeenAt: r.LastSeenAt,
		OrbdVersion: r.OrbdVersion, AgentVersion: r.AgentVersion, DeviceID: r.DeviceID,
	}
	if r.Hostname != "" {
		out.Hostname = new(r.Hostname)
	}
	if r.Os != "" {
		out.Os = new(r.Os)
	}
	if r.Arch != "" {
		out.Arch = new(r.Arch)
	}
	return out
}

// ListRunners 返回未删除的 runner（按名称排序）。
func (s *Service) ListRunners(ctx context.Context) ([]apigen.Runner, error) {
	rows, err := s.st.Q.ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.Runner, 0, len(rows))
	for _, r := range rows {
		out = append(out, RunnerView(r))
	}
	return out, nil
}

// CreateRunner 在一个事务里建 runner 的 provider 行（driver='runner'，令牌只存哈希）、常驻 orb（kind='runner'、stopped）
// 与 runners 行，写 ” → stopped 事件。返回 runner 与只出现这一次的 ort_ 令牌。名字与 provider 共用唯一约束
// （重名时返回的错误含 UNIQUE constraint failed）。
func (s *Service) CreateRunner(ctx context.Context, name string) (apigen.Runner, string, error) {
	return s.createRunner(ctx, name, nil)
}

// createRunner 同 CreateRunner；deviceID 非 nil 时 runner 绑定到该桌面设备（runners.device_id）。
func (s *Service) createRunner(ctx context.Context, name string, deviceID *string) (apigen.Runner, string, error) {
	token := ids.RunnerToken()
	provID := ids.New("prov")
	orbID := ids.Orb()
	now := s.nowMs()
	raw, _ := json.Marshal(map[string]any{"runner": name})
	var ch *change
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateRunnerProvider(ctx, db.CreateRunnerProviderParams{ID: provID, Name: name, TokenHash: ids.Hash(token), CreatedAt: now}); err != nil {
			return err
		}
		// orb 令牌从不下发（runner 用 ort_ 接入）：token_hash 只为满足唯一非空，取一个 oot 之外前缀的随机值
		if err := q.CreateOrb(ctx, db.CreateOrbParams{
			ID: orbID, ProviderID: provID, Type: KindRunner, State: StateStopped, StateChangedAt: now,
			TokenHash: ids.Hash(ids.Token("rnd")), CreatedAt: now, Kind: new(KindRunner),
		}); err != nil {
			return err
		}
		if err := q.CreateRunner(ctx, db.CreateRunnerParams{ProviderID: provID, OrbID: orbID, DeviceID: deviceID}); err != nil {
			return err
		}
		seq, err := q.InsertOrbEventSeq(ctx, db.InsertOrbEventSeqParams{OrbID: orbID, Ts: now, FromState: "", ToState: StateStopped, Detail: string(raw)})
		if err != nil {
			return err
		}
		orb, err := q.GetOrb(ctx, orbID)
		ch = &change{orb: orb, from: "", to: StateStopped, seq: seq, detail: string(raw)}
		return err
	})
	if err != nil {
		return apigen.Runner{}, "", fmt.Errorf("创建 runner: %w", err)
	}
	slog.Info("runner 已创建", "runner", name, "provider", provID, "orb", orbID)
	s.publish(ch)
	return RunnerView(db.ListRunnersRow{
		ProviderID: provID, OrbID: orbID, Dirs: "[]", Features: "[]", Name: name, CreatedAt: now, OrbState: StateStopped, DeviceID: deviceID,
	}), token, nil
}

// maxDeviceRunnerName 是由设备名派生的 runner 名的上限（再加 `-<后缀>` 仍在 provider 名的 64 字节之内）。
const maxDeviceRunnerName = 48

// deviceRunnerName 把设备名变成合规的 runner 名：转小写；[a-z0-9_-] 之外的字符换成 `-`；合并连续 `-`；
// 去掉首尾的 `-` 与 `_`；截到 48 字节；为空用 desktop。
func deviceRunnerName(deviceName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(deviceName) {
		if !('a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '_' || r == '-') {
			r = '-'
		}
		if r == '-' && strings.HasSuffix(b.String(), "-") {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.Trim(b.String(), "-_")
	if len(name) > maxDeviceRunnerName {
		name = name[:maxDeviceRunnerName]
	}
	if name == "" {
		name = "desktop"
	}
	return name
}

// EnsureDeviceRunner 返回绑定到设备的 runner 并换发令牌：已有在用的 → 换掉 token_hash、踢掉旧 link；没有 → 新建
// （名字取自设备名，重名时依次加 -2 … -9，再不行加 6 位随机后缀）。令牌只在返回值里出现。
func (s *Service) EnsureDeviceRunner(ctx context.Context, deviceID, deviceName string) (apigen.Runner, string, error) {
	s.deviceRunnerMu.Lock()
	defer s.deviceRunnerMu.Unlock()
	r, err := s.st.Q.GetLiveRunnerByDevice(ctx, deviceID)
	switch {
	case err == nil:
		token := ids.RunnerToken()
		n, err := s.st.Q.RotateRunnerToken(ctx, db.RotateRunnerTokenParams{TokenHash: ids.Hash(token), ID: r.ProviderID})
		if err != nil {
			return apigen.Runner{}, "", fmt.Errorf("换发 runner 令牌: %w", err)
		}
		if n > 0 {
			// 旧令牌已失效：在线的旧 link 也不再可信，踢下线后由持新令牌的 orbd 重连
			s.Kick(r.OrbID, "runner token rotated")
			list, err := s.ListRunners(ctx)
			if err != nil {
				return apigen.Runner{}, "", err
			}
			for _, v := range list {
				if v.ID == r.ProviderID {
					slog.Info("设备 runner 已换发令牌", "device", deviceID, "provider", r.ProviderID)
					return v, token, nil
				}
			}
		}
		// 查找与换发之间 runner 被删了（provider 已停用）：按未命中新建
	case !errors.Is(err, sql.ErrNoRows):
		return apigen.Runner{}, "", err
	}
	base := deviceRunnerName(deviceName)
	names := []string{base}
	for i := 2; i <= 9; i++ {
		names = append(names, fmt.Sprintf("%s-%d", base, i))
	}
	names = append(names, base+"-"+strings.ToLower(rand.Text()[:6]))
	for _, name := range names {
		v, token, err := s.createRunner(ctx, name, &deviceID)
		if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
			continue
		}
		return v, token, err
	}
	return apigen.Runner{}, "", fmt.Errorf("创建设备 runner: %q 及其后缀均已被占用", base)
}

// DeleteDeviceRunner 删除绑定到设备的在用 runner（设备吊销时）；没有则返回 nil。
func (s *Service) DeleteDeviceRunner(ctx context.Context, deviceID string) error {
	s.deviceRunnerMu.Lock()
	defer s.deviceRunnerMu.Unlock()
	r, err := s.st.Q.GetLiveRunnerByDevice(ctx, deviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.DeleteRunner(ctx, r.ProviderID); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// errRunnerGone 表示 runner 的 provider 行已停用（事务内复核）。
var errRunnerGone = errors.New("orbs: runner already deleted")

// DeleteRunner 删除 runner：provider 行置 disabled_at 并换掉令牌哈希（ort_ 立即失效），orb 直接 → deleted（与吊销同一事务），
// 然后关闭它的 link。线程经 deleted 事件置空 orb_id、保留转录。不是在用的 runner → ErrNotFound。
func (s *Service) DeleteRunner(ctx context.Context, providerID string) error {
	p, err := s.st.Q.GetProvider(ctx, providerID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (p.Driver != DriverRunner || p.DisabledAt != nil)) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	r, err := s.st.Q.GetRunnerByProvider(ctx, providerID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	revoke := func(ctx context.Context, q *db.Queries, now int64) error {
		n, err := q.RevokeRunnerProvider(ctx, db.RevokeRunnerProviderParams{DisabledAt: &now, TokenHash: ids.Hash(ids.Token("rnd")), ID: providerID})
		if err == nil && n == 0 {
			err = errRunnerGone
		}
		return err
	}
	for {
		orb, err := s.Get(ctx, r.OrbID)
		if err != nil {
			return err
		}
		if orb.State == StateDeleted {
			// orb 已删除（不应出现）：只吊销
			if err := s.st.Tx(ctx, func(q *db.Queries) error { return revoke(ctx, q, s.nowMs()) }); errors.Is(err, errRunnerGone) {
				return ErrNotFound
			} else if err != nil {
				return err
			}
			break
		}
		ch, err := s.transitionTx(ctx, orb.ID, orb.State, StateDeleted, map[string]any{"reason": "runner deleted"}, transitionOpts{
			then: func(t *txn) error { return revoke(t.ctx, t.q, t.now) },
		})
		if errors.Is(err, errRunnerGone) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ch == nil {
			// 状态在读与比较并交换之间变了（link 恰好接入 / 断开）：按新状态重来
			continue
		}
		s.publish(ch)
		break
	}
	s.stopRunnerOffline(r.OrbID)
	s.closeEgress(r.OrbID)
	s.forgetAntigravity(r.OrbID)
	s.Kick(r.OrbID, "runner deleted")
	slog.Info("runner 已删除", "provider", providerID, "orb", r.OrbID)
	return nil
}

// RunnerOrb 返回 provider id 对应的在用 runner（含其 orb 与最近一次 hello 的目录 / 特性）；不是在用的 runner → ErrNotFound。
func (s *Service) RunnerOrb(ctx context.Context, providerID string) (Runner, error) {
	p, err := s.st.Q.GetProvider(ctx, providerID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (p.Driver != DriverRunner || p.DisabledAt != nil)) {
		return Runner{}, ErrNotFound
	}
	if err != nil {
		return Runner{}, err
	}
	row, err := s.st.Q.GetRunnerByProvider(ctx, providerID)
	if errors.Is(err, sql.ErrNoRows) {
		return Runner{}, ErrNotFound
	}
	if err != nil {
		return Runner{}, err
	}
	orb, err := s.Get(ctx, row.OrbID)
	if err != nil {
		return Runner{}, err
	}
	if orb.State == StateDeleted || orb.State == StateDeleting {
		return Runner{}, ErrNotFound
	}
	return Runner{
		Name: p.Name, CreatedAt: p.CreatedAt, Orb: orb, Row: row,
		Dirs: parseRunnerDirs(row.Dirs), Features: parseFeatures(row.Features),
	}, nil
}

// LiveFeatures 返回 orb 当前已 hello 的 link 上报的特性；没有这样的 link 时 ok = false。
func (s *Service) LiveFeatures(orbID string) (features []string, ok bool) {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l == nil || !l.helloSeen() {
		return nil, false
	}
	return l.hello.Features, true
}

// Features 返回 orb 的种类（orb / runner）与已知特性：有已 hello 的 link 时取其 hello；没有时 runner 取最近一次上报的，
// 普通 orb 为 nil（未知）。
func (s *Service) Features(orbID string) (string, []string) {
	ctx := context.Background()
	kind := KindOrb
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if err == nil && o.Kind != "" {
		kind = o.Kind
	}
	if f, ok := s.LiveFeatures(orbID); ok {
		return kind, f
	}
	if kind == KindRunner {
		if r, err := s.st.Q.GetRunnerByOrb(ctx, orbID); err == nil {
			return kind, parseFeatures(r.Features)
		}
	}
	return kind, nil
}

// orbForToken 按 link / whoami 的 Bearer 令牌找到 orb：oot_ → 按哈希找 orb；ort_ → 按哈希找未停用的 runner provider，
// 再取它的常驻 orb。其余前缀、未知或已吊销的令牌返回 link.ErrUnauthorized；其它错误是暂时查不到，不说明令牌无效。
func (s *Service) orbForToken(ctx context.Context, token string) (db.Orb, error) {
	switch ids.TokenPrefix(token) {
	case "oot":
		o, err := s.st.Q.GetOrbByTokenHash(ctx, ids.Hash(token))
		if errors.Is(err, sql.ErrNoRows) {
			return o, fmt.Errorf("%w: unknown orb token", link.ErrUnauthorized)
		}
		return o, err
	case "ort":
		p, err := s.st.Q.GetProviderByTokenHash(ctx, ids.Hash(token))
		if errors.Is(err, sql.ErrNoRows) {
			return db.Orb{}, fmt.Errorf("%w: unknown runner token", link.ErrUnauthorized)
		}
		if err != nil {
			return db.Orb{}, err
		}
		if p.Driver != DriverRunner || p.DisabledAt != nil {
			return db.Orb{}, fmt.Errorf("%w: runner token revoked", link.ErrUnauthorized)
		}
		r, err := s.st.Q.GetRunnerByProvider(ctx, p.ID)
		if err != nil {
			return db.Orb{}, fmt.Errorf("runner %s: %w", p.ID, err)
		}
		return s.st.Q.GetOrb(ctx, r.OrbID)
	}
	return db.Orb{}, fmt.Errorf("%w: not an orb or runner token", link.ErrUnauthorized)
}

// orbLinkAcceptable 按 orb 种类判断是否接受 link：runner 接受 stopped / connecting / ready（接入即上线），其余同 linkAcceptable。
func orbLinkAcceptable(o db.Orb) bool {
	if IsRunner(o) {
		switch o.State {
		case StateStopped, StateConnecting, StateReady:
			return true
		}
		return false
	}
	return linkAcceptable(o.State)
}

// runnerConnecting 在 runner 接入时把 stopped → connecting（其余状态无操作）。
func (s *Service) runnerConnecting(ctx context.Context, orbID string) {
	if _, _, err := s.transition(ctx, orbID, StateStopped, StateConnecting, map[string]any{"reason": "runner link"}); err != nil {
		slog.Warn("runner 上线状态更新失败", "orb", orbID, "err", err)
	}
}

// runnerHello 记录 runner 的 hello（主机、目录、特性）。
func (s *Service) runnerHello(ctx context.Context, l *orbLink) {
	h := l.hello
	var info apigen.LinkRunnerInfo
	if h.Runner != nil {
		info = *h.Runner
	}
	if info.Dirs == nil {
		info.Dirs = []apigen.RunnerDir{}
	}
	feats := h.Features
	if feats == nil {
		feats = []string{}
	}
	dirs, _ := json.Marshal(info.Dirs)
	fs, _ := json.Marshal(feats)
	if err := s.st.Q.UpdateRunnerHello(ctx, db.UpdateRunnerHelloParams{
		Hostname: info.Hostname, Os: h.Os, Arch: h.Arch, Dirs: string(dirs), Features: string(fs), LastSeenAt: s.nowMs(), OrbID: l.orbID,
	}); err != nil {
		slog.Warn("记录 runner hello 失败", "orb", l.orbID, "err", err)
	}
}

// runnerReady 是 runner 的 runPhase：没有 setup / resume / 快照 / Profile。hello 带 omphome-apply 的 runner（M21）先同步
// 下发 omp 配置（omphome.apply，成功后刷新出站策略），之后才 connecting → ready：runner 在收到首个 omphome.apply 之前对
// agent.start 回 config_pending，线程只在 ready 后启动 agent。下发失败时停在 connecting 并按退避重试（见 runnerApply）。
// 旧版 orbd（不报该特性）照旧直接 ready。
func (s *Service) runnerReady(ctx context.Context, l *orbLink) {
	if slices.Contains(l.hello.Features, FeatureOmpHomeApply) {
		s.runnerApply(ctx, l, 0, "")
		return
	}
	s.runnerOnline(ctx, l.orbID)
}

// runnerOnline 把 runner 的 orb connecting → ready。
func (s *Service) runnerOnline(ctx context.Context, orbID string) {
	if _, _, err := s.transition(ctx, orbID, StateConnecting, StateReady, map[string]any{"reason": "runner link"}); err != nil {
		slog.Warn("runner 就绪状态更新失败", "orb", orbID, "err", err)
	}
}

// runnerApply 向 runner 下发 omp 配置（第 attempt 次重试，0 = 首次；prevErr 是上一次失败的错误），成功则进入 ready。
// 失败时只要 l 仍是该 runner 的当前 link，就按 runnerApplyBackoff 起定时器重试；link 断开（新 link 由自己的 hello 重来）
// 或服务关闭后到期的定时器什么也不做。每次失败都记日志，事件旁注只在首次失败与错误变化时写。
func (s *Service) runnerApply(ctx context.Context, l *orbLink, attempt int, prevErr string) {
	orb, err := s.Get(ctx, l.orbID)
	if err != nil || orb.State != StateConnecting {
		return
	}
	res := OrbApply{OrbID: l.orbID, Err: "没有 setup 来源"}
	if s.setup != nil {
		res = s.applyOrb(ctx, orb)
	}
	if res.OK {
		s.runnerOnline(ctx, l.orbID)
		return
	}
	delay := runnerApplyBackoff(attempt)
	slog.Warn("runner 配置下发失败，停在 connecting，稍后重试", "orb", l.orbID, "attempt", attempt+1, "retryIn", delay, "err", res.Err)
	if attempt == 0 || res.Err != prevErr {
		s.noteOrb(ctx, l.orbID, map[string]any{"reason": "runner config apply failed", "error": res.Err})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.runnerLinkCurrentLocked(l) {
		return
	}
	// 等待重试期间仍算「推进中」：周期对账不会另起一条下发
	s.advancing[l.orbID]++
	s.afterFunc(delay, func() {
		defer s.endAdvance(l.orbID)
		s.mu.Lock()
		if !s.runnerLinkCurrentLocked(l) {
			s.mu.Unlock()
			return
		}
		// 在 s.mu 下登记后台任务：Close 置 closed 之后才等 bg，登记过的重试一定被等到
		s.bg.Add(1)
		s.mu.Unlock()
		defer s.bg.Done()
		s.runnerApply(context.Background(), l, attempt+1, res.Err)
	})
}

// runnerLinkCurrentLocked 报告 l 是否仍是该 orb 的当前 link 且未断开、服务未关闭（调用方持 s.mu）。
func (s *Service) runnerLinkCurrentLocked(l *orbLink) bool {
	if s.closed || s.links[l.orbID] != l {
		return false
	}
	select {
	case <-l.ctl.Done():
		return false
	default:
		return true
	}
}

// runnerApplyBackoff 是第 attempt 次失败（0 起）之后的重试间隔：RunnerApplyRetryBase 逐次翻倍，上限 RunnerApplyRetryMax。
func runnerApplyBackoff(attempt int) time.Duration {
	d := RunnerApplyRetryBase
	for range attempt {
		if d >= RunnerApplyRetryMax {
			break
		}
		d *= 2
	}
	return min(d, RunnerApplyRetryMax)
}

// afterFunc 是可注入的定时器（测试替换为手动触发）；返回的函数停止定时器。
func (s *Service) afterFunc(d time.Duration, fn func()) func() bool {
	if s.hookAfterFunc != nil {
		return s.hookAfterFunc(d, fn)
	}
	return time.AfterFunc(d, fn).Stop
}

// runnerTimer 是一个 runner 的离线定时器（以指针区分新旧定时器）。firing 受 s.mu 保护：回调确认「仍是当前定时器且
// 没有 link」之后置真，此时它留在 runnerOffline 里直到提交完离线状态，done 随回调结束关闭。
type runnerTimer struct {
	stop   func() bool
	firing bool
	done   chan struct{}
}

// hookRunnerOfflineChecked（仅测试）在离线回调确认仍无 link 之后、提交离线状态之前调用；hookRunnerLinkAwaitsOffline
// （仅测试）在新发布的 runner link 开始等正在提交的离线回调时调用。
var hookRunnerOfflineChecked, hookRunnerLinkAwaitsOffline func(orbID string)

// armRunnerOffline 在 runner 的 link 断开时起离线定时器：到期仍无 link → ready / connecting → stopped。
//
// 「仍无 link」与离线提交对重连是原子的：回调在 s.mu 下检查 links 并置 firing，attach 在同一把锁下发布 link
// 并查看定时器——要么回调看到新 link 而放弃，要么新 link 看到 firing、等离线提交完才处理 hello（onHello 再把
// stopped 拉回 connecting → ready）。离线提交本身不持 s.mu（publish 会再取它）。
func (s *Service) armRunnerOffline(orbID string) {
	ts := s.nowMs()
	if err := s.st.Q.TouchRunner(context.Background(), db.TouchRunnerParams{LastSeenAt: ts, OrbID: orbID}); err != nil {
		slog.Warn("记录 runner 在线时间失败", "orb", orbID, "err", err)
	}
	s.startRunnerOffline(orbID)
}

// startRunnerOffline 起（或重起）离线定时器，见 armRunnerOffline。
func (s *Service) startRunnerOffline(orbID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if old := s.runnerOffline[orbID]; old != nil {
		old.stop()
	}
	t := &runnerTimer{done: make(chan struct{})}
	// 回调先取 s.mu：登记（本函数持锁）完成之前它不会读到 runnerOffline
	t.stop = s.afterFunc(RunnerOfflineGrace, func() {
		defer close(t.done)
		s.mu.Lock()
		mine := s.runnerOffline[orbID] == t
		_, linked := s.links[orbID]
		fire := mine && !linked
		t.firing = fire
		if mine && linked {
			delete(s.runnerOffline, orbID)
		}
		s.mu.Unlock()
		if !fire {
			return
		}
		defer func() {
			s.mu.Lock()
			if s.runnerOffline[orbID] == t {
				delete(s.runnerOffline, orbID)
			}
			s.mu.Unlock()
		}()
		if hookRunnerOfflineChecked != nil {
			hookRunnerOfflineChecked(orbID)
		}
		ctx := context.Background()
		for _, from := range []string{StateReady, StateConnecting} {
			if _, moved, err := s.transition(ctx, orbID, from, StateStopped, map[string]any{"reason": "runner offline"}); err != nil {
				slog.Warn("runner 离线状态更新失败", "orb", orbID, "err", err)
			} else if moved {
				slog.Info("runner 离线", "orb", orbID, "grace", RunnerOfflineGrace)
			}
		}
	})
	s.runnerOffline[orbID] = t
}

// cancelRunnerOfflineLocked 在新 link 发布时（调用方持 s.mu）取消 runner 的离线定时器。定时器已在提交离线
// （firing）时不动它、返回它，调用方解锁后等 done 再处理该 link 的消息。
func (s *Service) cancelRunnerOfflineLocked(orbID string) *runnerTimer {
	t := s.runnerOffline[orbID]
	if t == nil {
		return nil
	}
	if t.firing {
		return t
	}
	t.stop()
	delete(s.runnerOffline, orbID)
	return nil
}

// stopRunnerOffline 取消 runner 的离线定时器（runner 删除时）。
func (s *Service) stopRunnerOffline(orbID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.runnerOffline[orbID]; t != nil {
		t.stop()
		delete(s.runnerOffline, orbID)
	}
}

// WhoamiHandler 返回 GET /orb/v1/whoami 的处理器：Bearer oot_… | ort_… → 200 OrbWhoami{orbId, kind}；
// 令牌无效、已吊销或其 orb 已删除 → 401 unauthorized；暂时查不到 → 503 temporarily_unavailable。
func (s *Service) WhoamiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, apigen.Error{Code: "method_not_allowed", Message: "GET only"})
			return
		}
		v := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if len(v) <= len(prefix) || !strings.EqualFold(v[:len(prefix)], prefix) {
			writeJSON(w, http.StatusUnauthorized, apigen.Error{Code: "unauthorized", Message: "missing bearer token"})
			return
		}
		o, err := s.orbForToken(r.Context(), strings.TrimSpace(v[len(prefix):]))
		if err != nil && !errors.Is(err, link.ErrUnauthorized) {
			e := auth.Unavailable(err)
			w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
			writeJSON(w, e.Status, apigen.Error{Code: e.Code, Message: e.Message})
			return
		}
		if err != nil || o.State == StateDeleted || o.State == StateDeleting || o.DeletedAt != nil {
			writeJSON(w, http.StatusUnauthorized, apigen.Error{Code: "unauthorized", Message: "invalid token"})
			return
		}
		kind := apigen.OrbKindOrb
		if IsRunner(o) {
			kind = apigen.OrbKindRunner
		}
		writeJSON(w, http.StatusOK, apigen.OrbWhoami{OrbID: o.ID, Kind: kind})
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
