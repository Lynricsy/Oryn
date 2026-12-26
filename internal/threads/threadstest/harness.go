// Package threadstest 提供线程服务的测试替身：Orbs 用真实的 orb link（httptest + link.Accept / link.Dial）
// 实现 threads.Orbs，并在 link 另一端扮演 orbd——应答 agent.start、拉起真实的 fakeomp 进程、
// 开 agent 流转发帧、以一个小 tailer 把会话文件行经 entries.append 复制到控制面。仅供测试使用。
package threadstest

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// BuildFakeOmp 把 cmd/fakeomp 编译到 dir 下并返回可执行文件路径。
func BuildFakeOmp(dir string) (string, error) {
	bin := filepath.Join(dir, "fakeomp")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/Lynricsy/Oryn/cmd/fakeomp")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build fakeomp: %v\n%s", err, out)
	}
	return bin, nil
}

var shared struct {
	once sync.Once
	dir  string
	bin  string
	err  error
}

// FakeOmp 返回本测试进程共用的 fakeomp，第一次调用时才编译。用到它的包以 Main 运行测试，结束时删掉它。
func FakeOmp() (string, error) {
	shared.once.Do(func() {
		if shared.dir, shared.err = os.MkdirTemp("", "oryn-fakeomp-"); shared.err == nil {
			shared.bin, shared.err = BuildFakeOmp(shared.dir)
		}
	})
	return shared.bin, shared.err
}

// Main 运行测试并删掉 FakeOmp 编译的文件（TestMain：os.Exit(threadstest.Main(m))）。
func Main(m interface{ Run() int }) int {
	code := m.Run()
	if shared.dir != "" {
		_ = os.RemoveAll(shared.dir)
	}
	return code
}

// Orbs 是 threads.Orbs 的测试实现。
type Orbs struct {
	behind  atomic.Bool
	st      *store.Store
	srv     *httptest.Server
	bin     string
	home    string
	env     []string
	provID  string
	gate    *orbs.Service // 只用它的写入口
	flush   func()        // OnFlush
	closeCh chan struct{}

	// starting 在 mu 下登记；Close 先禁止新启动，再等已登记的启动结束。
	starting sync.WaitGroup

	mu       sync.Mutex
	reqs     map[string]func(context.Context, string, json.RawMessage) (any, error)
	notifies map[string]func(context.Context, string, json.RawMessage)
	streams  map[string]func(context.Context, string, link.StreamHeader, *link.Stream)
	subs     []func(threads.OrbEvent)
	links    map[string]*serverLink
	orbds    map[string]*Orbd
	// Calls 记录 fake orbd 收到的 ctl 请求方法（按到达顺序）；orbCalls 按 orb 分开记录同样的内容。
	calls    []string
	onResize func(orbID, typ string) error
	orbCalls map[string][]string
	// wakes 记录 Wake 调用的 orb（按调用顺序）。
	wakes []string
	// Snapshots 记录 Snapshot 调用的源 orb；snapshotIDs 是同序的快照 id。
	snapshots   []string
	snapshotIDs []string
	blobs       map[string][]byte
	// hold 为真时新建 / 唤醒的 orb 停在 requested，直到 Release（模拟 provider 尚未执行 spawn）。
	hold bool
	held map[string]bool
	// booting 是正在拉起 fake orbd 的 orb（startOrbd 在途；同一 orb 同时只拉起一个）。
	booting  map[string]bool
	awaiting map[string]bool // 停在 setting_up 等导入的目标 orb
	snapGate chan struct{}
	// features 是 HasFeature 对任意 orb 报告的特性（M9：协调线程要求 "coordinator"）。
	features map[string]bool
	// starts 记录每个线程收到的 agent.start 参数（按到达顺序）。
	starts map[string][]apigen.LinkCtlAgentStartParams
	// commands 记录每个线程的 agent 经 stdin 收到的命令行（按到达顺序）。
	commands map[string][]string
	// deletes 记录 Delete 调用的 orb（按调用顺序）。
	deletes []string
	// pauses 记录 Pause 调用（"<orb> <mode>"，按调用顺序）。
	pauses []string
	// createErr 非 nil 时 Create 直接返回它；snapErr 非 nil 时 Snapshot 返回它（FailCreate / FailSnapshots）。
	createErr error
	snapErr   error
	// probeFail 是 swap.probe 对线程强制回答的失败原因（FailSwapProbe）。
	probeFail map[string]string
	// restoreErr 是 RestoreSessions 强制返回的错误（FailRestoreSessions）。
	restoreErr error
	// gates 让 fake orbd 收到某个 ctl 方法时先阻塞（GateCall）。
	gates map[string]*callGate
	// worktreeErr 非 nil 时 fake orbd 对 worktree.add / worktree.remove 以它作答（M11b）。
	worktreeErr map[string]*link.CtlError
	// worktrees 记录 fake orbd 收到的 worktree.add 参数。
	worktrees []apigen.LinkCtlWorktreeAddParams
	// boxStopped 是 BoxStopped 对各 orb 报告的结果（SetBoxStopped；M23 box 闸门）。
	boxStopped map[string]bool
	// creates 记录 Create 收到的参数（按调用顺序）；claims 记录 ClaimPool 的调用（M39 恢复不认领预热池）。
	creates []threads.OrbCreate
	claims  []threads.OrbCreate
	// importErr / exportErr 非 nil 时 WorkspaceImport / WorkspaceExport 返回它；setupChanged 是导入结果的 setupInputsChanged
	// （M39，FailImport / FailExport / SetupChanged）。
	importErr, exportErr error
	// changedErr / readyErr 非 nil 时 WorkspaceUnchanged / ReadyForArchive 返回它；exportVersion 非 0 时是导出的 manifest 版本。
	changedErr, readyErr error
	exportVersion        int
	missingBlobs         map[string][]string
	setupChanged         bool
	// exports / imports 记录工作区导出、导入的 orb（按调用顺序）。
	exports, imports []string
	// onWorkspace 在导出 / 导入开始时调用（OnWorkspace）。
	onWorkspace func(op, orbID string)
	// mountErr 非 nil 时 MountLinked 返回它（FailMount，M53）。
	mountErr error
}

// callGate 是一个 ctl 方法的闸门：请求到达时关闭 arrived，等 release 关闭后才处理。
type callGate struct {
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

const streamGate = "agent stream"

// GateStream 让之后的 agent 先报 ready、等 release 才打开流（两者在 link 上各走各的，真实环境里先后不定）；
// arrived 在 ready 发出后关闭。
func (o *Orbs) GateStream() (arrived <-chan struct{}, release func()) { return o.GateCall(streamGate) }

// waitGate 在 name 有闸门时执行 before，再等放行；没有闸门时返回假。
func (d *Orbd) waitGate(name string, before func()) bool {
	d.o.mu.Lock()
	g := d.o.gates[name]
	d.o.mu.Unlock()
	if g == nil {
		return false
	}
	before()
	g.once.Do(func() { close(g.arrived) })
	select {
	case <-g.release:
	case <-d.ctx.Done():
	}
	return true
}

// startGate 是只拦某个启动变体的闸门名。
func startGate(variant string) string { return "agent.start:" + variant }

// GateStart 同 GateCall("agent.start")，但只拦以 variant 新起进程的启动：别的变体、以及打到已在跑的 agent 的幂等启动照常。
func (o *Orbs) GateStart(variant string) (arrived <-chan struct{}, release func()) {
	return o.GateCall(startGate(variant))
}

// GateCall 让 fake orbd 下一次（及之后每次）收到 method 时阻塞到 release 被调用；arrived 在第一次到达时关闭。
// release 之后闸门移除。
func (o *Orbs) GateCall(method string) (arrived <-chan struct{}, release func()) {
	g := &callGate{arrived: make(chan struct{}), release: make(chan struct{})}
	o.mu.Lock()
	if o.gates == nil {
		o.gates = map[string]*callGate{}
	}
	o.gates[method] = g
	o.mu.Unlock()
	return g.arrived, func() {
		o.mu.Lock()
		if o.gates[method] == g {
			delete(o.gates, method)
		}
		o.mu.Unlock()
		close(g.release)
	}
}

type serverLink struct {
	sess *link.Session
	ctl  *link.Ctl
}

// NewOrbs 创建测试 Orbs；home 为各 orb 的 $HOME 根（每个 orb 一个子目录），env 追加到 fakeomp 进程环境。
func NewOrbs(st *store.Store, fakeompBin, home string, env ...string) (*Orbs, error) {
	o := &Orbs{
		st: st, bin: fakeompBin, home: home, env: env, closeCh: make(chan struct{}),
		reqs:     map[string]func(context.Context, string, json.RawMessage) (any, error){},
		notifies: map[string]func(context.Context, string, json.RawMessage){},
		streams:  map[string]func(context.Context, string, link.StreamHeader, *link.Stream){},
		links:    map[string]*serverLink{},
		orbds:    map[string]*Orbd{},
		blobs:    map[string][]byte{},
		held:     map[string]bool{},
		booting:  map[string]bool{},
		awaiting: map[string]bool{},
		features: map[string]bool{},
		starts:   map[string][]apigen.LinkCtlAgentStartParams{},
		commands: map[string][]string{},
	}
	o.gate = orbs.New(orbs.Config{TokenKey: make([]byte, 32)}, st, jobs.New(st), nil, nil)
	o.provID = ids.New("prov")
	if err := st.Q.CreateProvider(context.Background(), db.CreateProviderParams{ID: o.provID, Name: "test", TokenHash: ids.Hash("opv_test"), CreatedAt: time.Now().UnixMilli()}); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc(link.Path, o.serveLink)
	o.srv = httptest.NewServer(mux)
	return o, nil
}

// Close 关闭全部 link 与 agent 进程。
func (o *Orbs) Close() {
	o.mu.Lock()
	close(o.closeCh)
	o.mu.Unlock()
	o.starting.Wait()
	o.mu.Lock()
	orbds := make([]*Orbd, 0, len(o.orbds))
	for _, d := range o.orbds {
		orbds = append(orbds, d)
	}
	o.mu.Unlock()
	for _, d := range orbds {
		d.Close()
	}
	o.srv.Close()
}

// Calls 返回 fake orbd 收到的 ctl 请求方法。
func (o *Orbs) Calls() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.calls...)
}

// CallsTo 返回 orbID 上的 fake orbd 收到的 ctl 请求方法（按到达顺序）。
func (o *Orbs) CallsTo(orbID string) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.orbCalls[orbID]...)
}

// Wakes 返回 Wake 调用过的 orb（按调用顺序）。
func (o *Orbs) Wakes() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.wakes...)
}

// SetState 把 orb 行改成 state 并发出状态事件（同 provider 回调推进状态；测试用它模拟 orbs 服务的状态变化，
// 例如回收删盘提交后的 deleting）。
func (o *Orbs) SetState(orbID, state string) { o.setState(orbID, state) }

// Snapshots 返回 Snapshot 调用过的源 orb。
func (o *Orbs) Snapshots() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.snapshots...)
}

// SnapshotIDs 返回 Snapshot 调用过的快照 id（与 Snapshots 同序）。
func (o *Orbs) SnapshotIDs() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.snapshotIDs...)
}

// Deletes 返回 Delete 调用过的 orb（按调用顺序）。
func (o *Orbs) Deletes() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.deletes...)
}

// AddBlob 让所有 fake orbd 能经 blob.fetch 提供该内容。
func (o *Orbs) AddBlob(sha string, data []byte) {
	o.mu.Lock()
	o.blobs[sha] = data
	o.mu.Unlock()
}

// OrbdCtl 返回 fake orbd 一侧的 ctl（用于模拟越权请求）。
func (o *Orbs) OrbdCtl(orbID string) *link.Ctl {
	o.mu.Lock()
	defer o.mu.Unlock()
	if d := o.orbds[orbID]; d != nil {
		return d.ctl
	}
	return nil
}

// Home 返回 orb 的 $HOME。
func (o *Orbs) Home(orbID string) string { return filepath.Join(o.home, orbID) }

func (o *Orbs) setState(orbID, state string) {
	ctx := context.Background()
	prev, err := o.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return
	}
	_ = o.st.Q.SetOrbState(ctx, db.SetOrbStateParams{State: state, StateChangedAt: time.Now().UnixMilli(), ID: orbID})
	cur, _ := o.st.Q.GetOrb(ctx, orbID)
	o.emit(threads.OrbEvent{OrbID: orbID, Kind: threads.OrbEventState, From: prev.State, To: state, Orb: cur})
}

func (o *Orbs) emit(ev threads.OrbEvent) {
	o.mu.Lock()
	subs := append([]func(threads.OrbEvent){}, o.subs...)
	o.mu.Unlock()
	for _, fn := range subs {
		fn(ev)
	}
}

// Create 插入 orb 行并在后台拉起 fake orbd；link 建立后 orb 进入 ready。
// Type 非空时记为该类型（规格仍固定为 4 核 8G）；SwapOp 非空时与 orb 同一事务写 swap_ops.to_orb_id（同 orbs.insertOrb）。
// FailCreate 设置的错误非 nil 时直接返回它（模拟 provider 建不出 orb）。
func (o *Orbs) Create(ctx context.Context, p threads.OrbCreate) (db.Orb, error) {
	o.mu.Lock()
	failErr := o.createErr
	o.mu.Unlock()
	if failErr != nil {
		return db.Orb{}, failErr
	}
	o.mu.Lock()
	o.creates = append(o.creates, p)
	o.mu.Unlock()
	id := ids.Orb()
	row := db.CreateOrbParams{ID: id, ProviderID: o.provID, Type: "medium", Cpus: 4, MemoryMb: 8192, Image: "test",
		State: "requested", StateChangedAt: time.Now().UnixMilli(), TokenHash: ids.Hash("oot_" + id), CreatedAt: time.Now().UnixMilli(),
		Coordinator: p.Coordinator}
	if p.Type != "" {
		row.Type = p.Type
	}
	// 同 orbs.resolveProvider：ProviderID 只按 id 查，Provider 只按名字查，都没给时取测试 provider；停用的不能新建
	pr, err := o.st.Q.GetProvider(ctx, cmp.Or(p.ProviderID, o.provID))
	if p.ProviderID == "" && p.Provider != "" {
		pr, err = o.st.Q.GetProviderByName(ctx, p.Provider)
	}
	if err != nil || pr.DisabledAt != nil {
		return db.Orb{}, fmt.Errorf("%w: provider %q / %q", orbs.ErrNoProvider, p.ProviderID, p.Provider)
	}
	row.ProviderID = pr.ID
	if p.ProjectID != "" {
		row.ProjectID = &p.ProjectID
	}
	if p.GithubIdentity != "" {
		row.GithubIdentity = &p.GithubIdentity
	}
	if p.Automation {
		row.Automation = new(true)
	}
	if p.Untrusted {
		row.Untrusted = new(true)
	}
	if p.SnapshotID != "" {
		row.Image = p.SnapshotID
	}
	if p.SnapshotOf != "" {
		row.SnapshotOf = &p.SnapshotOf
		// 快照副本：复制源 orb 的 $HOME
		if err := copyTree(o.snapHome(p.SnapshotID), o.Home(id)); err != nil {
			return db.Orb{}, err
		}
	}
	if err := o.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateOrb(ctx, row); err != nil {
			return err
		}
		if p.SwapOp != "" {
			n, err := q.SetSwapOpToOrb(ctx, db.SetSwapOpToOrbParams{ToOrbID: id, Now: time.Now().UnixMilli(), ID: p.SwapOp})
			if err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("swap %s already finished", p.SwapOp)
			}
		}
		// 同 orbs.insertOrb：Profile 绑定与桌面出口覆盖与 orb 同一事务写入 orb_desktops
		if p.BrowserProfileID != "" {
			if err := q.UpsertOrbDesktopProfile(ctx, orbs.ProfileBinding(id, p.BrowserProfileID, apigen.BrowserProfileMode(p.ProfileMode), time.Now().UnixMilli())); err != nil {
				return err
			}
		}
		if p.EgressOverride != nil {
			if err := q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: id, ProxyOverride: p.EgressOverride, Now: time.Now().UnixMilli(), Screen: "main"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return db.Orb{}, err
	}
	// 行已提交：之后不再随调用方取消而放弃（同真实 orbs.insertOrb，spawn 任务与 orb 同一事务入队），否则 orb 永远停在 requested
	orb, err := o.st.Q.GetOrb(context.WithoutCancel(ctx), id)
	if err != nil {
		return db.Orb{}, err
	}
	o.mu.Lock()
	hold := o.hold
	if hold {
		o.held[id] = true
	}
	o.mu.Unlock()
	if !hold {
		go o.startOrbd(id)
	}
	return orb, nil
}

// Hold 让之后新建的 orb 停在 requested，直到 Release。
func (o *Orbs) Hold(on bool) {
	o.mu.Lock()
	o.hold = on
	o.mu.Unlock()
}

// HoldWake 让 orb 被唤醒后停住、不进 ready（保存工作区期间的搁置），直到 Release。
func (o *Orbs) HoldWake(orbID string) {
	o.mu.Lock()
	o.held[orbID] = true
	o.mu.Unlock()
}

// Release 放行被 Hold 住的 orb（拉起其 fake orbd）。
func (o *Orbs) Release(orbID string) {
	o.mu.Lock()
	held := o.held[orbID]
	delete(o.held, orbID)
	o.mu.Unlock()
	if held {
		go o.startOrbd(orbID)
	}
}

// GateSnapshots 让之后的 Snapshot 调用拍完后不返回，直到关掉闸门（放行等着的调用）或 ctx 结束（模拟快照进行中控制面重启）。
func (o *Orbs) GateSnapshots(on bool) {
	o.mu.Lock()
	if on {
		o.snapGate = make(chan struct{})
	} else if o.snapGate != nil {
		close(o.snapGate)
		o.snapGate = nil
	}
	o.mu.Unlock()
}

// Rebind 让新的线程服务接管已有 link（模拟控制面重启：旧服务关闭后，新服务重新注册处理器并订阅事件）。
// 只保留最后注册的订阅者。
func (o *Orbs) Rebind() {
	o.mu.Lock()
	o.subs = nil
	o.mu.Unlock()
}

// Relink 结束 orb 上的 fake orbd（连同它的 agent）并重新拨 link，orb 状态不变：控制面重启时真实的 link 都会断开、由 orbd 重连，
// 而替身的 agent 流只在进程启动时打开一次。重启后还要在同一台 orb 上收发消息的用例在旧服务关闭之后、新服务启动之前调用它。
func (o *Orbs) Relink(orbID string) error {
	o.mu.Lock()
	old, l := o.orbds[orbID], o.links[orbID]
	delete(o.links, orbID)
	o.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if l != nil {
		_ = l.sess.Close()
	}
	d, err := dialOrbd(o, orbID)
	if err != nil {
		return err
	}
	o.mu.Lock()
	o.orbds[orbID] = d
	o.mu.Unlock()
	return nil
}

// OpenBlob 以 orb 的身份主动打开一条 blob 流并写入 data，等服务端关闭该流后返回（用于测试未请求的 blob）。
func (o *Orbs) OpenBlob(ctx context.Context, orbID, sha string, data []byte) error {
	o.mu.Lock()
	d := o.orbds[orbID]
	o.mu.Unlock()
	if d == nil {
		return errors.New("no orbd")
	}
	st, err := d.sess.Open(ctx, link.StreamHeader{T: link.StreamBlob, SHA256: sha, Size: int64(len(data))})
	if err != nil {
		return err
	}
	_, _ = st.Write(data)
	_, _ = io.Copy(io.Discard, st)
	return st.Close()
}

// startOrbd 拉起 orb 的 fake orbd：connecting → 拨 link → ready。同一 orb 已在拉起途中、或已经 ready 时什么也不做
// （同真实 orbs.Wake：只有 frozen / stopped / failed 才重新 spawn）。否则 Create 的启动还在途时线程服务的唤醒会再拨
// 一条 link，第二个 orbd 的 ready 让线程在它上面再起一个 agent 进程，旧进程里的回合从此收不到任何命令（例如 abort）。
func (o *Orbs) startOrbd(orbID string) {
	o.mu.Lock()
	select {
	case <-o.closeCh:
		o.mu.Unlock()
		return
	default:
	}
	if o.booting[orbID] {
		o.mu.Unlock()
		return
	}
	o.booting[orbID] = true
	o.starting.Add(1)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		delete(o.booting, orbID)
		o.mu.Unlock()
		o.starting.Done()
	}()
	// 上一次拉起在 Wake 读到非 ready 之后才完成（ready 先于清除 booting 写入）：不再重复拉起
	if orb, err := o.st.Q.GetOrb(context.Background(), orbID); err != nil || orb.State == "ready" {
		return
	}
	time.Sleep(20 * time.Millisecond)
	o.setState(orbID, "connecting")
	d, err := dialOrbd(o, orbID)
	if err != nil {
		o.setState(orbID, "failed")
		return
	}
	o.mu.Lock()
	o.orbds[orbID] = d
	o.mu.Unlock()
	o.advance(orbID)
}

// advance 同 orbs.runPhase：正在保存工作区的来源停在 connecting；等着导入的目标停在 setting_up，直到搬迁离开 import；
// 其余进入 ready。
func (o *Orbs) advance(orbID string) {
	ctx := context.Background()
	if _, ok := o.Ctl(orbID); !ok {
		return
	}
	held, _ := o.st.Q.OrbWorkspaceHold(ctx, orbID)
	switch held {
	case "source":
		return
	case "target":
		o.setState(orbID, orbs.StateSettingUp)
		o.setAwaiting(orbID, true)
		defer o.setAwaiting(orbID, false)
		for held == "target" {
			select {
			case <-o.closeCh:
				return
			case <-time.After(5 * time.Millisecond):
			}
			held, _ = o.st.Q.OrbWorkspaceHold(ctx, orbID)
		}
		if orb, err := o.st.Q.GetOrb(ctx, orbID); err != nil || orb.State != orbs.StateSettingUp {
			return // 导入失败，目标已被删除
		}
	}
	o.setState(orbID, "ready")
}

func (o *Orbs) setAwaiting(orbID string, on bool) {
	o.mu.Lock()
	o.awaiting[orbID] = on
	o.mu.Unlock()
}

// AwaitingImport / Resume / StopForArchive 同 internal/orbs/hold.go。
func (o *Orbs) AwaitingImport(orbID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.awaiting[orbID]
}

func (o *Orbs) Resume(orbID string) {
	if orb, err := o.st.Q.GetOrb(context.Background(), orbID); err == nil && orb.State == orbs.StateConnecting {
		o.advance(orbID)
	}
}

func (o *Orbs) StopForArchive(_ context.Context, orbID string) error {
	return o.pause(orbID, orbs.StateStopped, orbs.StateReady, orbs.StateConnecting, orbs.StateFrozen)
}

func (o *Orbs) serveLink(w http.ResponseWriter, r *http.Request) {
	var orbID string
	sess, err := link.Accept(w, r, func(_ *http.Request, token string) error {
		orbID = strings.TrimPrefix(token, "oot_")
		if _, err := o.st.Q.GetOrb(r.Context(), orbID); err != nil {
			return fmt.Errorf("%w: %v", link.ErrUnauthorized, err)
		}
		return nil
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := sess.AcceptStream(ctx)
	if err != nil || st.Header.T != link.StreamCtl {
		_ = sess.Close()
		return
	}
	ctl := link.NewCtl(st, link.CtlHandlers{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			o.mu.Lock()
			fn := o.reqs[method]
			o.mu.Unlock()
			if fn == nil {
				return nil, link.ErrMethodNotFound
			}
			return fn(ctx, orbID, params)
		},
		OnNotify: func(ctx context.Context, method string, params json.RawMessage) {
			o.mu.Lock()
			fn := o.notifies[method]
			o.mu.Unlock()
			if fn != nil {
				fn(ctx, orbID, params)
			}
		},
	})
	o.mu.Lock()
	o.links[orbID] = &serverLink{sess: sess, ctl: ctl}
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		if l := o.links[orbID]; l != nil && l.sess == sess {
			delete(o.links, orbID)
		}
		o.mu.Unlock()
	}()
	for {
		st, err := sess.AcceptStream(ctx)
		if err != nil {
			return
		}
		o.mu.Lock()
		fn := o.streams[st.Header.T]
		o.mu.Unlock()
		go func() {
			defer st.Close()
			if fn != nil {
				fn(ctx, orbID, st.Header, st)
			}
		}()
	}
}

// WakeIf 先在一个写事务里问 check，答应了才 Wake。
func (o *Orbs) WakeIf(ctx context.Context, orbID string, check func(q *db.Queries) error) error {
	if err := o.st.Tx(ctx, check); err != nil {
		return err
	}
	return o.Wake(ctx, orbID)
}

// Wake 让非 ready 的 orb 回到 ready（重建 link）。runner 的 orb 不能被唤醒：stopped 时返回 orbs.ErrRunnerOffline（同真实服务）。
func (o *Orbs) Wake(_ context.Context, orbID string) error {
	orb, err := o.st.Q.GetOrb(context.Background(), orbID)
	if err != nil {
		return err
	}
	o.mu.Lock()
	o.wakes = append(o.wakes, orbID)
	o.mu.Unlock()
	if orb.State == "ready" {
		return nil
	}
	if _, up := o.Ctl(orbID); up && orb.State == orbs.StateConnecting {
		return nil // 正在启动时无操作（同真实服务）：再起一台会杀掉刚就绪的 agent
	}
	if orb.LostAt != nil {
		return orbs.ErrOrbLost
	}
	if orbs.IsRunner(orb) {
		if orb.State == orbs.StateStopped {
			return orbs.ErrRunnerOffline
		}
		return nil
	}
	o.mu.Lock()
	held := o.held[orbID]
	o.mu.Unlock()
	if !held {
		go o.startOrbd(orbID)
	}
	return nil
}

// Snapshot 记录调用（源 orb 与快照 id；GateSnapshots 打开时阻塞到 ctx 结束）。
func (o *Orbs) Snapshot(ctx context.Context, orbID, snapID string) error {
	o.mu.Lock()
	o.snapshots = append(o.snapshots, orbID)
	o.snapshotIDs = append(o.snapshotIDs, snapID)
	gate := o.snapGate
	snapErr := o.snapErr
	o.mu.Unlock()
	if snapErr == nil {
		if err := copyTree(o.Home(orbID), o.snapHome(snapID)); err != nil {
			return err
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return snapErr
}

// snapHome 是 Snapshot 拍下的 $HOME：副本从它起，拍完之后写进源 orb 的内容不会带过去。
func (o *Orbs) snapHome(snapID string) string { return filepath.Join(o.home, "snapshots", snapID) }

// CloseWrites / OpenWrites / BeginThreadWrite 是真实的写入口。
func (o *Orbs) CloseWrites(orbID string) bool       { return o.gate.CloseWrites(orbID) }
func (o *Orbs) OpenWrites(orbID string, moved bool) { o.gate.OpenWrites(orbID, moved) }
func (o *Orbs) BeginThreadWrite(ctx context.Context, orbID, threadID string) (db.Thread, func(), error) {
	return o.gate.BeginThreadWrite(ctx, orbID, threadID)
}

// FailSnapshots 让之后的 Snapshot 返回 err（nil 恢复成功）。
func (o *Orbs) FailSnapshots(err error) {
	o.mu.Lock()
	o.snapErr = err
	o.mu.Unlock()
}

// FailCreate 让之后的 Create 返回 err（nil 恢复成功）。
func (o *Orbs) FailCreate(err error) {
	o.mu.Lock()
	o.createErr = err
	o.mu.Unlock()
}

// Fail 让 orb 进入 failed（模拟 provider 起不来或连不上；Hold 住的 orb 不再放行）。
func (o *Orbs) Fail(orbID string) {
	o.mu.Lock()
	delete(o.held, orbID)
	o.mu.Unlock()
	o.setState(orbID, "failed")
}

// FailSwapProbe 让 fake orbd 的 swap.probe 对线程回答 ok=false 与 reason（空串撤销）。
func (o *Orbs) FailSwapProbe(threadID, reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.probeFail == nil {
		o.probeFail = map[string]string{}
	}
	if reason == "" {
		delete(o.probeFail, threadID)
		return
	}
	o.probeFail[threadID] = reason
}

// Pause 实现 threads.Orbs：记录调用；ready 的 orb 关闭 fake orbd（含 agent 进程）后进入 frozen / stopped，
// 已在该状态时无操作，其它状态同真实服务返回 orbs.ErrInvalidState。
func (o *Orbs) Pause(_ context.Context, orbID, mode string) error {
	o.mu.Lock()
	o.pauses = append(o.pauses, orbID+" "+mode)
	o.mu.Unlock()
	to := orbs.StateFrozen
	if mode == orbs.PauseStop {
		to = orbs.StateStopped
	}
	return o.pause(orbID, to, orbs.StateReady)
}

func (o *Orbs) pause(orbID, to string, from ...string) error {
	orb, err := o.st.Q.GetOrb(context.Background(), orbID)
	if err != nil {
		return err
	}
	switch {
	case orb.State == to:
		return nil
	case !slices.Contains(from, orb.State):
		return fmt.Errorf("%w: orb %s is %s", orbs.ErrInvalidState, orbID, orb.State)
	}
	// 同真实服务：状态先提交、发出事件，link 随后才断
	going := orbs.StateFreezing
	if to == orbs.StateStopped {
		going = orbs.StateStopping
	}
	o.setState(orbID, going)
	o.unplug(orbID)
	o.setState(orbID, to)
	return nil
}

// unplug 关掉 orb 的 fake orbd（含 agent 进程）并等 link 断开。
func (o *Orbs) unplug(orbID string) {
	for {
		// 正在拉起的 orbd 先连上、后登记，所以每次都重新取
		o.mu.Lock()
		d := o.orbds[orbID]
		delete(o.orbds, orbID)
		o.mu.Unlock()
		if d != nil {
			d.Close()
		}
		if _, ok := o.Ctl(orbID); !ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Pauses 返回 Pause 调用（"<orb> <mode>"）。
func (o *Orbs) Pauses() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.pauses...)
}

// SwapProbe 实现 threads.Orbs：经 link 向 fake orbd 发 swap.probe（同 orbs.Service.SwapProbe，不查特性位）。
func (o *Orbs) SwapProbe(ctx context.Context, orbID string, threads []apigen.LinkCtlSwapProbeThread, timeout time.Duration) (apigen.LinkCtlSwapProbeResult, error) {
	ctl, ok := o.Ctl(orbID)
	if !ok {
		return apigen.LinkCtlSwapProbeResult{}, orbs.ErrOrbNotReady
	}
	secs := int(timeout / time.Second)
	var res apigen.LinkCtlSwapProbeResult
	err := ctl.Call(ctx, string(apigen.MethodSwapProbe), apigen.LinkCtlSwapProbeParams{Threads: threads, TimeoutSeconds: &secs}, &res)
	return res, err
}

// OnFlush 设置 FlushOmpApply 的替身；缺省什么也不做（没有待下发的配置）。
func (o *Orbs) OnFlush(fn func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.flush = fn
}

// FlushOmpApply 实现 threads.Orbs。
func (o *Orbs) FlushOmpApply(context.Context) {
	o.mu.Lock()
	fn := o.flush
	o.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Ctl 实现 threads.Orbs。
func (o *Orbs) Ctl(orbID string) (*link.Ctl, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	l := o.links[orbID]
	if l == nil {
		return nil, false
	}
	return l.ctl, true
}

// HandleRequest 实现 threads.Orbs。
func (o *Orbs) HandleRequest(method string, fn func(context.Context, string, json.RawMessage) (any, error)) {
	o.mu.Lock()
	o.reqs[method] = fn
	o.mu.Unlock()
}

// HandleNotify 实现 threads.Orbs。
func (o *Orbs) HandleNotify(method string, fn func(context.Context, string, json.RawMessage)) {
	o.mu.Lock()
	o.notifies[method] = fn
	o.mu.Unlock()
}

// HandleStream 实现 threads.Orbs。
func (o *Orbs) HandleStream(t string, fn func(context.Context, string, link.StreamHeader, *link.Stream)) {
	o.mu.Lock()
	o.streams[t] = fn
	o.mu.Unlock()
}

// Subscribe 实现 threads.Orbs。
func (o *Orbs) Subscribe(fn func(threads.OrbEvent)) {
	o.mu.Lock()
	o.subs = append(o.subs, fn)
	o.mu.Unlock()
}

// TouchUser 实现 threads.Orbs。
func (o *Orbs) TouchUser(context.Context, string) {}

// TouchAgent 实现 threads.Orbs。
func (o *Orbs) TouchAgent(context.Context, string) {}

// SetQuiescence 实现 threads.Orbs。
func (o *Orbs) SetQuiescence(func(string, func() bool) bool) {}

// ClaimPool 实现 threads.Orbs：替身没有预热池，永远不认领（调用记进 ClaimPools）。
func (o *Orbs) ClaimPool(_ context.Context, p threads.OrbCreate) (db.Orb, bool) {
	o.mu.Lock()
	o.claims = append(o.claims, p)
	o.mu.Unlock()
	return db.Orb{}, false
}

// Creates 返回 Create 收到的参数（按调用顺序）。
func (o *Orbs) Creates() []threads.OrbCreate {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]threads.OrbCreate(nil), o.creates...)
}

// ClaimPools 返回 ClaimPool 收到的参数（按调用顺序）。
func (o *Orbs) ClaimPools() []threads.OrbCreate {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]threads.OrbCreate(nil), o.claims...)
}

// AddRunner 建一个 runner（driver='runner' 的 provider + kind='runner' 的 orb，stopped）并记下其 hello 信息，
// 返回 provider id 与 orb id。之后用 ConnectRunner 让它上线。
func (o *Orbs) AddRunner(name string, dirs []apigen.RunnerDir, features []string) (string, string, error) {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	provID, orbID := ids.New("prov"), ids.Orb()
	if err := o.st.Q.CreateRunnerProvider(ctx, db.CreateRunnerProviderParams{ID: provID, Name: name, TokenHash: ids.Hash(ids.RunnerToken()), CreatedAt: now}); err != nil {
		return "", "", err
	}
	if err := o.st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: orbID, ProviderID: provID, Type: orbs.KindRunner, State: orbs.StateStopped,
		StateChangedAt: now, TokenHash: ids.Hash("oot_" + orbID), CreatedAt: now, Kind: new(orbs.KindRunner)}); err != nil {
		return "", "", err
	}
	if err := o.st.Q.CreateRunner(ctx, db.CreateRunnerParams{ProviderID: provID, OrbID: orbID}); err != nil {
		return "", "", err
	}
	d, _ := json.Marshal(dirs)
	f, _ := json.Marshal(features)
	if err := o.st.Q.UpdateRunnerHello(ctx, db.UpdateRunnerHelloParams{Hostname: "box", Os: "linux", Arch: "amd64", Dirs: string(d), Features: string(f), LastSeenAt: now, OrbID: orbID}); err != nil {
		return "", "", err
	}
	return provID, orbID, nil
}

// ConnectRunner 让 runner 上线：connecting → 拨 link → ready（同 startOrbd，同步完成）。
func (o *Orbs) ConnectRunner(orbID string) { o.startOrbd(orbID) }

// DisconnectRunner 让 runner 离线：关闭 fake orbd（含其 agent 进程）与 link，orb → stopped。
func (o *Orbs) DisconnectRunner(orbID string) {
	o.mu.Lock()
	d := o.orbds[orbID]
	delete(o.orbds, orbID)
	o.mu.Unlock()
	if d != nil {
		d.Close()
	}
	for {
		if _, ok := o.Ctl(orbID); !ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	o.setState(orbID, orbs.StateStopped)
}

// FailWorktree 让 fake orbd 对 method（worktree.add / worktree.remove）以 ctl 错误作答；nil 恢复正常。
func (o *Orbs) FailWorktree(method string, e *link.CtlError) {
	o.mu.Lock()
	if o.worktreeErr == nil {
		o.worktreeErr = map[string]*link.CtlError{}
	}
	o.worktreeErr[method] = e
	o.mu.Unlock()
}

// Worktrees 返回 fake orbd 收到的 worktree.add 参数。
func (o *Orbs) Worktrees() []apigen.LinkCtlWorktreeAddParams {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]apigen.LinkCtlWorktreeAddParams(nil), o.worktrees...)
}

// RunnerOrb 实现 threads.Orbs（与 orbs.Service.RunnerOrb 同义，直接读库）。
func (o *Orbs) RunnerOrb(ctx context.Context, providerID string) (orbs.Runner, error) {
	p, err := o.st.Q.GetProvider(ctx, providerID)
	if err != nil || p.Driver != orbs.DriverRunner || p.DisabledAt != nil {
		return orbs.Runner{}, orbs.ErrNotFound
	}
	row, err := o.st.Q.GetRunnerByProvider(ctx, providerID)
	if err != nil {
		return orbs.Runner{}, orbs.ErrNotFound
	}
	orb, err := o.st.Q.GetOrb(ctx, row.OrbID)
	if err != nil || orb.State == orbs.StateDeleted {
		return orbs.Runner{}, orbs.ErrNotFound
	}
	r := orbs.Runner{Name: p.Name, CreatedAt: p.CreatedAt, Orb: orb, Row: row}
	_ = json.Unmarshal([]byte(row.Dirs), &r.Dirs)
	_ = json.Unmarshal([]byte(row.Features), &r.Features)
	return r, nil
}

// Pressure 实现 threads.Orbs：替身没有压力采样。
func (o *Orbs) Pressure(string) []apigen.OrbPressureKind { return nil }
func (o *Orbs) ApplyLink(*apigen.Orb)                    {}

// Terminals 实现 threads.Orbs：替身没有终端。
func (o *Orbs) Terminals(string) []string { return nil }

// OnResize 设置 Resize 的行为（nil = 成功）；fn 在改规格之前调用。
func (o *Orbs) OnResize(fn func(orbID, typ string) error) {
	o.mu.Lock()
	o.onResize = fn
	o.mu.Unlock()
}

// Resize 实现 threads.Orbs：按 provider 的类型表改 orbs 行的规格。
func (o *Orbs) Resize(ctx context.Context, orbID, typ string) error {
	o.mu.Lock()
	fn := o.onResize
	o.mu.Unlock()
	if fn != nil {
		if err := fn(orbID, typ); err != nil {
			return err
		}
	}
	return o.st.Q.SetOrbSpec(ctx, db.SetOrbSpecParams{Type: typ, Cpus: 1, MemoryMb: 1024, ID: orbID})
}

// Features 实现 threads.Orbs：runner 取 runners.features，普通 orb 为 nil（替身的 hello 不带特性）。
// SetBehind 让会话记录停在没追平（EntriesCurrent 为假），直到再设为假。
func (o *Orbs) SetBehind(behind bool) { o.behind.Store(behind) }

// FlushEntries 照旧 orbd 的样子答：不认识这个请求。
func (o *Orbs) FlushEntries(context.Context, string, string) (bool, error) {
	if o.behind.Load() {
		return false, nil
	}
	return false, orbs.ErrOrbdOutdated
}

func (o *Orbs) Features(orbID string) (string, []string) {
	ctx := context.Background()
	orb, err := o.st.Q.GetOrb(ctx, orbID)
	if err != nil || !orbs.IsRunner(orb) {
		return orbs.KindOrb, nil
	}
	var f []string
	if r, err := o.st.Q.GetRunnerByOrb(ctx, orbID); err == nil {
		_ = json.Unmarshal([]byte(r.Features), &f)
	}
	return orbs.KindRunner, f
}

// SetFeature 设置 HasFeature 对全部 orb 报告的特性。
func (o *Orbs) SetFeature(feature string, on bool) {
	o.mu.Lock()
	o.features[feature] = on
	o.mu.Unlock()
}

// HasFeature 实现 threads.Orbs：有 link 且该特性已用 SetFeature 打开。
func (o *Orbs) HasFeature(orbID, feature string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.links[orbID] != nil && o.features[feature]
}

// SetBoxStopped 设置 BoxStopped 对 orbID 的结果（模拟 box 闸门关上 / 打开）。
func (o *Orbs) SetBoxStopped(orbID string, stopped bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.boxStopped == nil {
		o.boxStopped = map[string]bool{}
	}
	o.boxStopped[orbID] = stopped
}

// BoxStopped 实现 threads.Orbs：返回 SetBoxStopped 设置的结果（缺省 false）。
func (o *Orbs) BoxStopped(_ context.Context, orbID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.boxStopped[orbID]
}

// Starts 返回线程收到过的 agent.start 参数。
func (o *Orbs) Starts(threadID string) []apigen.LinkCtlAgentStartParams {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]apigen.LinkCtlAgentStartParams(nil), o.starts[threadID]...)
}

// Commands 返回线程的 agent 收到过的命令行（JSON）。
func (o *Orbs) Commands(threadID string) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.commands[threadID]...)
}

// LinkDown 只发出一次 link_down 事件，连接与 agent 照旧：旧连接的断开晚于新连接接上才处理时，线程服务看到的就是这样。
func (o *Orbs) LinkDown(orbID string) {
	o.emit(threads.OrbEvent{OrbID: orbID, Kind: threads.OrbEventLinkDown})
}

// Kick 关闭 orb 的 link。
func (o *Orbs) Kick(orbID, _ string) {
	o.mu.Lock()
	l := o.links[orbID]
	o.mu.Unlock()
	if l != nil {
		_ = l.sess.Close()
	}
}

// Delete 实现 threads.Orbs：记录调用，关闭 fake orbd，orb 行进入 deleted（已删除时无操作）。
func (o *Orbs) Delete(ctx context.Context, orbID string) error {
	orb, err := o.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return err
	}
	o.mu.Lock()
	o.deletes = append(o.deletes, orbID)
	d := o.orbds[orbID]
	delete(o.orbds, orbID)
	delete(o.held, orbID)
	o.mu.Unlock()
	if orb.State == "deleted" {
		return nil
	}
	if d != nil {
		d.Close()
	}
	o.setState(orbID, "deleted")
	return nil
}

// DeleteUnused 实现 threads.Orbs：runner、协调 orb、助手的电脑、box、沙箱或除 except 外仍有线程引用时不删，否则同 Delete。
func (o *Orbs) DeleteUnused(ctx context.Context, orbID, except string) (bool, error) {
	orb, err := o.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return false, err
	}
	if orbs.IsRunner(orb) || orb.Coordinator || orb.Computer != 0 || orb.Box != 0 || orbs.IsSandbox(orb) || orb.State == "deleted" {
		return false, nil
	}
	n, err := o.st.Q.CountOtherThreadsByOrb(ctx, db.CountOtherThreadsByOrbParams{OrbID: orbID, ExceptID: except})
	if err != nil || n > 0 {
		return false, err
	}
	return true, o.Delete(ctx, orbID)
}

// MountLinked 实现 threads.Orbs（M53）：写入 orb_repos（pending）并发布 linked_repos 事件；不下发 linked.apply
// （测试用 SetLinkedState 模拟克隆结果）。FailMount 设置的错误非 nil 时直接返回它。
func (o *Orbs) MountLinked(ctx context.Context, orbID string, mounts []orbs.LinkedMount) error {
	o.mu.Lock()
	failErr := o.mountErr
	o.mu.Unlock()
	if failErr != nil {
		return failErr
	}
	added := false
	for _, m := range mounts {
		n, err := o.st.Q.InsertOrbRepo(ctx, db.InsertOrbRepoParams{OrbID: orbID, ProjectID: m.ProjectID, MountName: m.MountName, CreatedAt: time.Now().UnixMilli()})
		if err != nil {
			return err
		}
		added = added || n > 0
	}
	if added {
		o.emit(threads.OrbEvent{OrbID: orbID, Kind: threads.OrbEventLinkedRepos})
	}
	return nil
}

// CopyLinked 实现 threads.Orbs（M53）：复制来源 orb 的挂载，新行为 pending。
func (o *Orbs) CopyLinked(ctx context.Context, fromOrb, toOrb string) error {
	return o.st.Q.CopyOrbRepos(ctx, db.CopyOrbReposParams{ToOrb: toOrb, Now: time.Now().UnixMilli(), FromOrb: fromOrb})
}

// SyncLinked 实现 threads.Orbs（M53）：替身不跑克隆，无操作。
func (o *Orbs) SyncLinked(context.Context, string) error { return nil }

// FailMount 让之后的 MountLinked 返回 err（nil 恢复成功）。
func (o *Orbs) FailMount(err error) {
	o.mu.Lock()
	o.mountErr = err
	o.mu.Unlock()
}

// SetLinkedState 把 orb 上挂载的状态改成 state（模拟克隆结果）并发布 linked_repos 事件。
func (o *Orbs) SetLinkedState(ctx context.Context, orbID, mount, state string, errMsg *string) error {
	if err := o.st.Q.SetOrbRepoState(ctx, db.SetOrbRepoStateParams{State: state, Error: errMsg, OrbID: orbID, MountName: mount}); err != nil {
		return err
	}
	o.emit(threads.OrbEvent{OrbID: orbID, Kind: threads.OrbEventLinkedRepos})
	return nil
}

// ---- fake orbd ----

// Orbd 是 link 另一端的 orbd 替身。
type Orbd struct {
	o     *Orbs
	orbID string
	home  string
	sess  *link.Session
	ctl   *link.Ctl
	ctx   context.Context
	stop  context.CancelFunc

	// requests 在 mu 下登记，关闭后不再接受请求；Close 等已接收的文件操作完成。
	requests sync.WaitGroup

	mu     sync.Mutex
	agents map[string]*agentProc
	closed bool
	// boot 是这个假 orbd 的进程标识；frames 是每线程已写出的帧数（跨进程代累计，同真实 orbd 的帧序号）；
	// epochs 是每线程已拉起的进程代数。均由 mu 保护（boot 不变）。
	boot   string
	frames map[string]uint64
	epochs map[string]int
}

type agentProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}
	// ran 在 runAgent 返回后关闭；stopped 为真表示 agent.stop 已在停它（由 agent.stop 报 exited，runAgent 不再报）。
	ran     chan struct{}
	stopped atomic.Bool
	// variant 是启动它的 agent.start 带的变体（M26；幂等应答回报它，与真实 orbd 相同）。
	variant *string
	// epoch 是它的进程代号（每个线程每次拉起加一），与 boot 组成 agent 流头的 proc。
	epoch int
}

// newBoot 生成 orbd 进程标识（16 位十六进制随机串，同真实 orbd）。
func newBoot() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func dialOrbd(o *Orbs, orbID string) (*Orbd, error) {
	ctx, cancel := context.WithCancel(context.Background())
	sess, err := link.Dial(ctx, link.URL(o.srv.URL), "oot_"+orbID)
	if err != nil {
		cancel()
		return nil, err
	}
	d := &Orbd{o: o, orbID: orbID, home: o.Home(orbID), sess: sess, ctx: ctx, stop: cancel, agents: map[string]*agentProc{},
		boot: newBoot(), frames: map[string]uint64{}, epochs: map[string]int{}}
	if err := os.MkdirAll(filepath.Join(d.home, "workspace"), 0o755); err != nil {
		cancel()
		return nil, err
	}
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamCtl})
	if err != nil {
		cancel()
		return nil, err
	}
	d.ctl = link.NewCtl(st, link.CtlHandlers{OnRequest: d.onRequest})
	_ = d.ctl.Notify("hello", apigen.LinkCtlHelloParams{OrbdVersion: "test", AgentVersion: "fakeomp", Os: "linux", Arch: "amd64", Threads: []apigen.LinkCtlHelloThread{}})
	// 等服务端登记 link
	for range 200 {
		if _, ok := o.Ctl(orbID); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return d, nil
}

// Close 结束全部 agent 并断开 link。
func (d *Orbd) Close() {
	d.mu.Lock()
	d.closed = true
	agents := d.agents
	d.agents = map[string]*agentProc{}
	d.mu.Unlock()
	for _, a := range agents {
		a.kill()
	}
	d.stop()
	_ = d.sess.Close()
	d.requests.Wait()
}

func (a *agentProc) kill() {
	_ = a.stdin.Close()
	select {
	case <-a.done:
	case <-time.After(3 * time.Second):
		_ = a.cmd.Process.Kill()
		<-a.done
	}
}

func (d *Orbd) resolve(p string) string {
	switch {
	case p == "~":
		return d.home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(d.home, p[2:])
	case filepath.IsAbs(p):
		return p
	}
	return filepath.Join(d.home, p)
}

func (d *Orbd) onRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, context.Canceled
	}
	d.requests.Add(1)
	d.mu.Unlock()
	defer d.requests.Done()
	fresh := "" // 这次 agent.start 会新起进程时，它的启动变体闸门名
	if method == "agent.start" {
		var p struct {
			ThreadID string `json:"threadId"`
			Variant  string `json:"variant"`
		}
		_ = json.Unmarshal(params, &p)
		d.mu.Lock()
		if d.agents[p.ThreadID] == nil {
			fresh = startGate(p.Variant)
		}
		d.mu.Unlock()
	}
	d.o.mu.Lock()
	d.o.calls = append(d.o.calls, method)
	if d.o.orbCalls == nil {
		d.o.orbCalls = map[string][]string{}
	}
	d.o.orbCalls[d.orbID] = append(d.o.orbCalls[d.orbID], method)
	g := d.o.gates[method]
	if g == nil && fresh != "" {
		g = d.o.gates[fresh]
	}
	d.o.mu.Unlock()
	if g != nil {
		g.once.Do(func() { close(g.arrived) })
		select {
		case <-g.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch method {
	case "agent.start":
		var p apigen.LinkCtlAgentStartParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		d.o.mu.Lock()
		d.o.starts[p.ThreadID] = append(d.o.starts[p.ThreadID], p)
		d.o.mu.Unlock()
		return d.agentStart(p)
	case "agent.stop":
		var p apigen.LinkCtlAgentStopParams
		_ = json.Unmarshal(params, &p)
		d.mu.Lock()
		a := d.agents[p.ThreadID]
		delete(d.agents, p.ThreadID)
		d.mu.Unlock()
		if a != nil {
			a.stopped.Store(true)
			a.kill()
			// 与真实 orbd 一样，exited 是这一代进程的最后一条状态：先等 runAgent 收尾，免得它迟到的 ready 排在后面
			select {
			case <-a.ran:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		// 与真实 orbd 一样，停止应答前先上报 exited。
		_ = d.ctl.Notify("agent.status", apigen.LinkCtlAgentStatusParams{ThreadID: p.ThreadID, Status: "exited", ExitCode: new(0)})
		return apigen.LinkCtlAgentStopResult{ExitCode: 0}, nil
	case "fs.copyTree", "fs.move":
		var p apigen.LinkCtlFsMoveParams
		_ = json.Unmarshal(params, &p)
		src, dst := d.resolve(p.From), d.resolve(p.To)
		var err error
		if method == "fs.move" {
			if err = os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
				err = os.Rename(src, dst)
			}
		} else {
			err = copyTree(src, dst)
		}
		if err != nil {
			return nil, &link.CtlError{Code: "failed", Message: err.Error()}
		}
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case "blob.fetch":
		var p apigen.LinkCtlBlobFetchParams
		_ = json.Unmarshal(params, &p)
		d.o.mu.Lock()
		data, ok := d.o.blobs[p.Sha256]
		d.o.mu.Unlock()
		if !ok {
			return apigen.LinkCtlBlobFetchResult{Found: false}, nil
		}
		st, err := d.sess.Open(ctx, link.StreamHeader{T: link.StreamBlob, SHA256: p.Sha256, Size: int64(len(data))})
		if err != nil {
			return nil, err
		}
		go func() {
			defer st.Close()
			_, _ = st.Write(data)
		}()
		return apigen.LinkCtlBlobFetchResult{Found: true}, nil
	case "shutdown":
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case "worktree.add":
		var p apigen.LinkCtlWorktreeAddParams
		_ = json.Unmarshal(params, &p)
		d.o.mu.Lock()
		d.o.worktrees = append(d.o.worktrees, p)
		e := d.o.worktreeErr[method]
		d.o.mu.Unlock()
		if e != nil {
			return nil, e
		}
		return apigen.LinkCtlWorktreeAddResult{Dir: p.Repo + "-" + p.Name, Branch: p.Name}, nil
	case "worktree.remove":
		d.o.mu.Lock()
		e := d.o.worktreeErr[method]
		d.o.mu.Unlock()
		if e != nil {
			return nil, e
		}
		return apigen.LinkCtlWorktreeRemoveResult{Ok: true}, nil
	case string(apigen.MethodSwapProbe):
		var p apigen.LinkCtlSwapProbeParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.swapProbe(p), nil
	}
	return nil, link.ErrMethodNotFound
}

// swapProbe 是 swap.probe 的简化实现：只核对每个游标文件存在且不短于游标（不拉起 omp）；FailSwapProbe 登记的线程
// 直接按登记的原因失败。
func (d *Orbd) swapProbe(p apigen.LinkCtlSwapProbeParams) apigen.LinkCtlSwapProbeResult {
	res := apigen.LinkCtlSwapProbeResult{Threads: make([]apigen.LinkCtlSwapProbeThreadResult, 0, len(p.Threads))}
	for _, t := range p.Threads {
		r := apigen.LinkCtlSwapProbeThreadResult{ThreadID: t.ThreadID, Ok: true}
		fail := func(reason, detail string) {
			r.Ok = false
			r.Reason = (*apigen.LinkCtlSwapProbeReason)(&reason)
			r.Detail = &detail
		}
		d.o.mu.Lock()
		forced := d.o.probeFail[t.ThreadID]
		d.o.mu.Unlock()
		if forced != "" {
			fail(forced, "injected")
		}
		dir := d.resolve(t.SessionDir)
		for _, c := range t.Cursors {
			if !r.Ok {
				break
			}
			fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c.File)))
			switch {
			case err != nil:
				fail("cursor_file_missing", c.File)
			case fi.Size() < c.Offset:
				fail("cursor_beyond_eof", fmt.Sprintf("%s: %d < %d", c.File, fi.Size(), c.Offset))
			}
		}
		res.Threads = append(res.Threads, r)
	}
	return res
}

func (d *Orbd) agentStart(p apigen.LinkCtlAgentStartParams) (any, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, context.Canceled
	}
	if a := d.agents[p.ThreadID]; a != nil {
		d.mu.Unlock()
		// 幂等：已在运行。与真实 orbd 一样不重报 ready（它每条 agent 流只报一次）
		return apigen.LinkCtlAgentStartResult{Pid: a.cmd.Process.Pid, Variant: a.variant}, nil
	}
	dir := d.resolve(p.SessionDir)
	if p.SessionDir == "" {
		dir = filepath.Join(d.home, ".oryn", "threads", p.ThreadID)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		d.mu.Unlock()
		return nil, err
	}
	cwd := filepath.Join(d.home, "workspace")
	if p.Cwd != "" {
		// runner 线程：agent 在线程的工作目录里启动
		cwd = p.Cwd
	}
	cmd := exec.Command(d.o.bin, "--mode", "rpc-ui", "--cwd", cwd, "--session-dir", dir)
	cmd.Env = append(os.Environ(), d.o.env...)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.epochs[p.ThreadID]++
	a := &agentProc{cmd: cmd, stdin: stdin, done: make(chan struct{}), ran: make(chan struct{}), variant: (*string)(p.Variant), epoch: d.epochs[p.ThreadID]}
	// 与真实 orbd 一样，starting 先于 agent.start 的应答；在登记之前发（持 d.mu），agent.stop 的 exited 不会抢到它前面
	_ = d.ctl.Notify("agent.status", apigen.LinkCtlAgentStatusParams{ThreadID: p.ThreadID, Status: "starting"})
	d.agents[p.ThreadID] = a
	d.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		close(a.done)
	}()
	go func() {
		defer close(a.ran)
		d.runAgent(p, dir, a, stdout)
	}()
	go d.tail(p.ThreadID, dir)
	return apigen.LinkCtlAgentStartResult{Pid: cmd.Process.Pid, Variant: a.variant}, nil
}

// runAgent 执行 C4 启动序列（ready → negotiate_protocol → initFrames），然后开 agent 流双向转发。
func (d *Orbd) runAgent(p apigen.LinkCtlAgentStartParams, dir string, a *agentProc, stdout io.Reader) {
	dec := omprpc.NewDecoder(stdout)
	w := omprpc.NewWriter(a.stdin, omprpc.MaxReassembledBytes)
	if _, err := dec.Next(); err != nil { // ready
		return
	}
	call := func(frame map[string]any, id string) error {
		frame["id"] = id
		if err := w.WriteFrame(frame); err != nil {
			return err
		}
		for {
			f, err := dec.Next()
			if err != nil {
				return err
			}
			env, _ := omprpc.ParseEnvelope(f)
			if env.IsResponse() && env.ID == id {
				if !env.OK() {
					return errors.New(env.ErrorText())
				}
				return nil
			}
		}
	}
	if err := call(map[string]any{"type": "negotiate_protocol", "protocolVersion": 2}, "init-neg"); err != nil {
		return
	}
	for i, f := range p.InitFrames {
		// 复制后再改：p 已登记进 Orbs.starts，用例会经 Starts 并发读同一批帧
		frame := maps.Clone(map[string]any(f))
		if frame["type"] == "open_session" {
			frame["sessionDir"] = dir
		}
		if err := call(frame, fmt.Sprintf("init-%d", i)); err != nil {
			if a.stopped.Load() {
				return
			}
			code := 1
			_ = d.ctl.Notify("agent.status", apigen.LinkCtlAgentStatusParams{ThreadID: p.ThreadID, Status: "exited", ExitCode: &code})
			return
		}
	}
	d.mu.Lock()
	proc := agentlink.Proc(d.boot, a.epoch)
	d.mu.Unlock()
	ready := func() {
		_ = d.ctl.Notify("agent.status", apigen.LinkCtlAgentStatusParams{ThreadID: p.ThreadID, Status: "ready"})
	}
	held := d.waitGate(streamGate, ready)
	st, err := d.sess.Open(d.ctx, link.StreamHeader{T: link.StreamAgent, ThreadID: p.ThreadID, Proc: proc})
	if err != nil {
		return
	}
	if !held {
		ready()
	}
	// 两个方向对流的写入（帧、start 与命令确认）共用一把锁，行不会交错
	var wmu sync.Mutex
	writeLine := func(b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_, err := st.Write(append(b, '\n'))
		return err
	}
	hello := make(chan agentlink.Hello, 1)
	go func() {
		defer close(hello)
		r := bufio.NewReaderSize(st, 1<<20)
		first := true
		var cmds uint64
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return // 流尾的残行没有送达，丢弃
			}
			body := line[:len(line)-1]
			typ := agentlink.ControlType(body)
			if first {
				// 控制面在流上写的第一行必须是 hello
				first = false
				h, err := agentlink.Decode[agentlink.Hello](body)
				if typ != agentlink.TypeHello || err != nil {
					_ = st.Close()
					return
				}
				hello <- h
				continue
			}
			if typ != "" {
				continue
			}
			if _, err := a.stdin.Write(line); err != nil {
				return
			}
			d.o.mu.Lock()
			d.o.commands[p.ThreadID] = append(d.o.commands[p.ThreadID], string(line))
			d.o.mu.Unlock()
			cmds++
			if writeLine(agentlink.EncodeAck(cmds)) != nil {
				return
			}
		}
	}()
	h, ok := <-hello
	if !ok {
		_ = st.Close()
		return
	}
	d.mu.Lock()
	next := d.frames[p.ThreadID] + 1
	d.mu.Unlock()
	if writeLine(agentlink.EncodeStart(next, next != h.Rx+1)) != nil {
		_ = st.Close()
		return
	}
	for {
		f, err := dec.Next()
		if err != nil {
			if omprpc.IsRecoverable(err) {
				continue
			}
			break
		}
		if writeLine(f) != nil {
			break
		}
		d.mu.Lock()
		d.frames[p.ThreadID]++
		d.mu.Unlock()
	}
	_ = st.Close()
}

// tail 是极简 tailer：先取游标，之后每 20ms 扫描会话目录（含一级子目录）并发送新的完整行。
func (d *Orbd) tail(threadID, dir string) {
	offsets := map[string]int64{}
	var cur apigen.LinkCtlEntriesCursorsResult
	if err := d.ctl.Call(d.ctx, "entries.cursors", apigen.LinkCtlEntriesCursorsParams{ThreadID: threadID}, &cur); err != nil {
		return
	}
	for _, c := range cur.Cursors {
		offsets[c.File] = c.Offset
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.o.closeCh:
			return
		case <-tick.C:
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		sub, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
		files = append(files, sub...)
		sort.Strings(files)
		for _, abs := range files {
			rel, _ := filepath.Rel(dir, abs)
			rel = filepath.ToSlash(rel)
			b, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			off := offsets[rel]
			if off >= int64(len(b)) {
				continue
			}
			chunk := b[off:]
			last := strings.LastIndexByte(string(chunk), '\n')
			if last < 0 {
				continue
			}
			chunk = chunk[:last+1]
			lines := strings.Split(strings.TrimSuffix(string(chunk), "\n"), "\n")
			var res apigen.LinkCtlEntriesAppendResult
			err = d.ctl.Call(d.ctx, "entries.append", apigen.LinkCtlEntriesAppendParams{
				ThreadID: threadID, File: rel, BaseOffset: off, EndOffset: off + int64(len(chunk)), Lines: lines,
			}, &res)
			if err != nil {
				continue
			}
			offsets[rel] = res.Offset
		}
	}
}

func copyTree(src, dst string) error {
	fi, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dst, 0o755)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return copyFile(src, dst)
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

// LinkGen 实现 threads.Orbs：夹具不发 link_down。
func (o *Orbs) LinkGen(string) uint64 { return 0 }
