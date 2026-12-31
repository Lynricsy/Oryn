package orbs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/providerrt"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// ---- 进程内假 orbd ----

type ctlCall struct {
	method string
	params json.RawMessage
}

type fakeOrbd struct {
	url, orbID, token string
	// features 进 hello；fs 非空时服务控制面打开的 fs 流（M3）；portal 非空时服务 portal 流（M4）。
	features []string
	fs       http.Handler
	portal   func(st *link.Stream)
	// desk 非 nil 时服务 desk 流（M8）。
	desk func(st *link.Stream)
	// onCall 非 nil 时在记下每个 ctl 请求之后调用。
	onCall func(method string)
	// onSetup 非 nil 时替代 setup.run / resume.run 的固定应答。
	onSetup func(orbID, method string, p apigen.LinkCtlSetupRunParams) apigen.LinkCtlSetupRunResult
	// fail 非 nil 时在记下请求之后调用，返回非 nil 就以该错误应答（受 mu 保护）。
	fail func(method string) error
	// configured 进 hello 的 configured（受 mu 保护；nil = 旧版 orbd，不上报）。非 nil 时与真实 orbd 一样，
	// 应答 setup.run / resume.run 之后变为 true。
	configured *bool
	// freshHome 进 hello 的 freshHome（受 mu 保护）。
	freshHome bool

	mu    sync.Mutex
	sess  *link.Session
	ctl   *link.Ctl
	calls []ctlCall
}

func (o *fakeOrbd) connect() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	o.mu.Lock()
	token, configured := o.token, o.configured
	var freshHome *bool
	if o.freshHome {
		freshHome = new(true)
	}
	o.mu.Unlock()
	sess, err := link.Dial(ctx, link.URL(o.url), token)
	if err != nil {
		return err
	}
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamCtl})
	if err != nil {
		_ = sess.Close()
		return err
	}
	ctl := link.NewCtl(st, link.CtlHandlers{OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
		o.mu.Lock()
		o.calls = append(o.calls, ctlCall{method, params})
		fail := o.fail
		o.mu.Unlock()
		if fail != nil {
			if err := fail(method); err != nil {
				return nil, err
			}
		}
		if o.onCall != nil {
			o.onCall(method)
		}
		switch method {
		case "setup.run", "resume.run":
			o.mu.Lock()
			if o.configured != nil {
				o.configured = new(true)
			}
			o.mu.Unlock()
			if o.onSetup != nil {
				var p apigen.LinkCtlSetupRunParams
				_ = json.Unmarshal(params, &p)
				return o.onSetup(o.orbID, method, p), nil
			}
			return apigen.LinkCtlSetupRunResult{Ok: true, SetupRan: method == "setup.run", DurationMs: 3}, nil
		case "linked.apply":
			var p apigen.LinkCtlSetupRunParams
			_ = json.Unmarshal(params, &p)
			return apigen.LinkCtlLinkedApplyResult{LinkedRepos: linkedOKResults(p.LinkedRepos)}, nil
		case "shutdown", "portal.configure", "profile.mode", "snapshot.prepare", "omphome.apply", "agent.stop", "desktop.proxy":
			return apigen.LinkCtlOkResult{Ok: true}, nil
		}
		return nil, link.ErrMethodNotFound
	}})
	o.mu.Lock()
	o.sess, o.ctl = sess, ctl
	o.mu.Unlock()
	if o.fs != nil || o.portal != nil || o.desk != nil {
		l := link.NewStreamListener("fs")
		fsH := o.fs
		if fsH == nil {
			fsH = http.NotFoundHandler()
		}
		srv := &http.Server{Handler: fsH, ReadHeaderTimeout: 5 * time.Second}
		go func() { _ = srv.Serve(l) }()
		go func() {
			defer srv.Close()
			for {
				st, err := sess.AcceptStream(context.Background())
				if err != nil {
					if sess.IsClosed() {
						return
					}
					continue
				}
				switch {
				case st.Header.T == link.StreamFS && o.fs != nil:
					l.Push(st)
				case st.Header.T == link.StreamPortal && o.portal != nil:
					go o.portal(st)
				case st.Header.T == link.StreamDesk && o.desk != nil:
					go o.desk(st)
				default:
					_ = st.Close()
				}
			}
		}()
	}
	if err := ctl.Notify("hello", apigen.LinkCtlHelloParams{OrbdVersion: "fake-1", AgentVersion: "omp/test", Os: "linux", Arch: "amd64", Threads: []apigen.LinkCtlHelloThread{}, Features: o.features, Configured: configured, FreshHome: freshHome}); err != nil {
		return err
	}
	return ctl.Notify("metrics.sample", apigen.OrbMetricSample{TS: time.Now().UnixMilli(), CPUPct: 12.5, MemUsedMB: 100, MemLimitMB: 4096, DiskUsedMB: 10, NetRxBytes: 1, NetTxBytes: 2,
		CPULimitCores: new(float32(4)), MemCacheMB: new(float32(256.5))})
}

func (o *fakeOrbd) disconnect() {
	o.mu.Lock()
	sess := o.sess
	o.sess, o.ctl = nil, nil
	o.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
}

// retireConn 像新版 orbd 的重拨那样放下当前 link：关掉 ctl，会话留给在途的转发（由控制面在它们结束后关闭）。
func (o *fakeOrbd) retireConn() {
	o.mu.Lock()
	ctl := o.ctl
	o.sess, o.ctl = nil, nil
	o.mu.Unlock()
	if ctl != nil {
		_ = ctl.Close()
	}
}

func (o *fakeOrbd) methods() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]string, 0, len(o.calls))
	for _, c := range o.calls {
		out = append(out, c.method)
	}
	return out
}

func (o *fakeOrbd) call(method string) (json.RawMessage, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, c := range o.calls {
		if c.method == method {
			return c.params, true
		}
	}
	return nil, false
}

// ---- 假驱动：spawn 拉起 / 恢复假 orbd，freeze / stop 断开 link ----

type fakeDriver struct {
	mu        sync.Mutex
	orbds     map[string]*fakeOrbd
	noConnect bool
	// drainRedial 让 spawn 送达令牌后的重拨像新版 orbd 一样只关 ctl、保留旧会话（见 fakeOrbd.retireConn）。
	drainRedial bool
	ops         []string
	// features / fs / portal / onCall 用于此后新建的假 orbd。
	features []string
	fs       http.Handler
	portal   func(st *link.Stream)
	desk     func(st *link.Stream)
	onCall   func(method string)
	// spawnErr 非空时 spawn 以它失败；rescue 随成功的 spawn 上报；oldProvider 让 Info 不声明 mustExist。
	spawnErr    string
	rescue      *apigen.JobRescue
	oldProvider bool
	// reportConfigured 让此后新建的假 orbd 像新版 orbd 一样在 hello 里上报 configured（起初为 false）。
	reportConfigured bool
	// afterSpawn 非 nil 时在 spawn 成功连上之后、任务返回之前调用（让测试控制「spawn 完成」相对 hello 的先后）。
	afterSpawn func(orbID string)
	// onSetup 非 nil 时替代假 orbd 对 setup.run / resume.run 的固定应答（M11a 快照与预热池测试）。
	onSetup func(orbID, method string, p apigen.LinkCtlSetupRunParams) apigen.LinkCtlSetupRunResult
	// baseImage 进 hello 的 baseImageId；types 非空时替代缺省类型表。
	baseImage string
	types     []apigen.OrbType
	// snapBytes 是 snapshot 任务上报的 snapshotBytes（nil = 不上报）；snapFail 让 snapshot 任务失败；
	// snapGate 非 nil 时 snapshot 任务阻塞到它关闭；missing 里的快照 spawn 时「不存在」（按 snapshotOptional 退回或失败）。
	snapBytes *int64
	snapFail  bool
	snapGate  chan struct{}
	// deletedSnaps 记录 delete_snapshot 任务删除的快照；delSnapGate 非 nil 时 delete_snapshot 阻塞到它关闭。
	deletedSnaps []string
	delSnapGate  chan struct{}
	missing      map[string]bool
	// noSnapshotUsed 模拟不上报 snapshotUsed 的 provider（没打 ORYN_SNAPSHOT_USED 标记的 dispatch 脚本）。
	noSnapshotUsed bool
	// failSpawns 是接下来要失败的 spawn 次数（不建机器、不记参数）。
	failSpawns int
	// spawns 记录 spawn 任务的参数；origins 记录建机器那次 spawn 实际用的快照（退回基础镜像时 missing）。
	spawns  []apigen.JobSpawnParams
	origins map[string]machineOrigin
	// netErr 非空时 set_network 任务以它为错误失败（M30）；networks 记录 set_network 任务的目标网络模式。
	netErr   string
	networks []string
	// resizeErr 非空时 resize 任务以它为错误失败；resizes 记录 resize 任务的目标类型。
	resizeErr string
	resizes   []string
}

type machineOrigin struct {
	snap    string
	missing bool
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{orbds: map[string]*fakeOrbd{}, missing: map[string]bool{}, origins: map[string]machineOrigin{}}
}

func (d *fakeDriver) Info() providerrt.Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	types := d.types
	if len(types) == 0 {
		types = []apigen.OrbType{{Name: "small", Cpus: 2, MemoryMB: 4096}}
	}
	return providerrt.Info{
		Driver: apigen.Process, Capabilities: apigen.ProviderCapabilities{Freeze: true, MustExist: new(!d.oldProvider), Snapshot: true},
		Types: types, DefaultType: "small", BaseImageID: d.baseImage,
	}
}

func (d *fakeDriver) countOps(op string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, o := range d.ops {
		if strings.HasPrefix(o, op+":") {
			n++
		}
	}
	return n
}

func (d *fakeDriver) orbd(id string) *fakeOrbd {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.orbds[id]
}

func (d *fakeDriver) Exec(_ context.Context, j providerrt.Job, out io.Writer) (*apigen.JobResult, error) {
	d.mu.Lock()
	if j.Op == "spawn" && d.failSpawns > 0 {
		d.failSpawns--
		d.mu.Unlock()
		return nil, fmt.Errorf("spawn failed")
	}
	d.ops = append(d.ops, j.Op+":"+j.PauseMode)
	if j.Op == "spawn" && d.spawnErr != "" {
		d.spawns = append(d.spawns, *j.Spawn)
		d.mu.Unlock()
		return nil, errors.New(d.spawnErr)
	}
	rescue := d.rescue
	o := d.orbds[j.OrbID]
	noConnect, drainRedial := d.noConnect, d.drainRedial
	features, fs, portal, desk, onCall, afterSpawn := d.features, d.fs, d.portal, d.desk, d.onCall, d.afterSpawn
	reportConfigured := d.reportConfigured
	onSetup, snapBytes, snapFail, snapGate, delSnapGate := d.onSetup, d.snapBytes, d.snapFail, d.snapGate, d.delSnapGate
	if j.Spawn != nil {
		d.spawns = append(d.spawns, *j.Spawn)
	}
	d.mu.Unlock()
	switch j.Op {
	case "spawn":
		// 与真实驱动一致：给了快照就上报 snapshotUsed（快照不存在、按 snapshotOptional 退回基础镜像时为 false）。
		var result *apigen.JobResult
		var origin machineOrigin
		if rescue != nil {
			result = &apigen.JobResult{Rescue: rescue}
		}
		if sid := j.Spawn.SnapshotID; sid != nil && *sid != "" {
			d.mu.Lock()
			gone := d.missing[*sid]
			d.mu.Unlock()
			if gone {
				if j.Spawn.SnapshotOptional == nil || !*j.Spawn.SnapshotOptional {
					return nil, fmt.Errorf("snapshot %s missing", *sid)
				}
				_, _ = fmt.Fprintf(out, "oryn: 快照 %s 不存在，改用基础镜像\n", *sid)
			}
			origin = machineOrigin{snap: *sid, missing: gone}
			result = &apigen.JobResult{SnapshotUsed: new(!gone)}
			d.mu.Lock()
			if d.noSnapshotUsed {
				result = nil
			}
			d.mu.Unlock()
		}
		if o == nil {
			o = &fakeOrbd{url: j.Spawn.Env.OrynURL, orbID: j.OrbID, features: features, fs: fs, portal: portal, desk: desk, onCall: onCall, onSetup: onSetup}
			if reportConfigured {
				o.configured = new(false)
			}
			d.mu.Lock()
			d.orbds[j.OrbID] = o
			d.origins[j.OrbID] = origin
			d.mu.Unlock()
		}
		// 与真实驱动一致：每次 spawn 送达轮换后的令牌（令牌文件 + SIGHUP），orbd 用它重连。
		o.mu.Lock()
		o.token = j.Spawn.Env.OrynOrbToken
		o.mu.Unlock()
		if noConnect {
			return result, nil
		}
		if drainRedial {
			o.retireConn()
		} else {
			o.disconnect()
		}
		if err := o.connect(); err != nil || afterSpawn == nil {
			return result, err
		}
		afterSpawn(j.OrbID)
		return result, nil
	case "snapshot":
		if snapGate != nil {
			<-snapGate
		}
		if snapFail {
			return nil, fmt.Errorf("commit failed")
		}
		return &apigen.JobResult{SnapshotBytes: snapBytes}, nil
	case "resize":
		d.mu.Lock()
		defer d.mu.Unlock()
		d.resizes = append(d.resizes, j.ResizeType)
		if d.resizeErr != "" {
			return nil, fmt.Errorf("%s", d.resizeErr)
		}
		return nil, nil
	case "set_network":
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.netErr != "" {
			return nil, fmt.Errorf("%s", d.netErr)
		}
		d.networks = append(d.networks, j.Network)
	case "delete_snapshot":
		if delSnapGate != nil {
			<-delSnapGate
		}
		d.mu.Lock()
		d.deletedSnaps = append(d.deletedSnaps, j.SnapshotID)
		d.mu.Unlock()
	case "pause", "delete":
		if o != nil {
			o.disconnect()
		}
	}
	return nil, nil
}

// ---- 夹具 ----

type fakeSetup struct{ upstream string }

func (f fakeSetup) Plan(context.Context, db.Orb) (SetupPlan, error) {
	return SetupPlan{
		Params: apigen.LinkCtlSetupRunParams{Env: map[string]string{"A": "1"}, GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}},
		Egress: egress.Policy{Routes: map[string]egress.Route{"anth": {Origin: f.upstream, SecretIDs: []string{"sid1"}}}},
	}, nil
}

type fakeSecrets struct{}

func (fakeSecrets) SecretByID(_ context.Context, id string) (string, []string, error) {
	if id == "sid1" {
		return "real-key", nil, nil
	}
	return "", nil, secrets.ErrNotFound
}
func (fakeSecrets) GitToken(string) (string, bool) { return "", false }
func (fakeSecrets) ProjectGitToken(string, string) (string, bool, error) {
	return "", false, nil
}

type harness struct {
	t      *testing.T
	st     *store.Store
	q      *jobs.Queue
	svc    *Service
	srv    *httptest.Server
	provID string
	// stopProvider 停掉 provider（像主机关了一样）。
	stopProvider func()
	quiet        atomic.Bool
	// skew 是服务时钟相对真实时间的偏移（纳秒；M11a 测试拨快时钟用）。
	skew atomic.Int64

	evMu   sync.Mutex
	events []Event
}

func newHarness(t *testing.T, drv providerrt.Driver, setup SetupSource, mod func(*Config)) *harness {
	return newHarnessRun(t, drv, setup, mod, true)
}

// newHarnessRun 同 newHarness；run 为 false 时不启动 Service.Run（空闲评估、快照回收与预热池对账都由测试显式调用）。
func newHarnessRun(t *testing.T, drv providerrt.Driver, setup SetupSource, mod func(*Config), run bool) *harness {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	h := &harness{t: t, st: st, q: jobs.New(st)}
	h.q.RetryDelay = 0
	var handler atomic.Value
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.Load().(http.Handler).ServeHTTP(w, r)
	}))
	cfg := Config{
		Idle:      config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(time.Hour)},
		PublicURL: h.srv.URL, TokenKey: []byte("0123456789abcdef0123456789abcdef"),
		EvalInterval: 100 * time.Millisecond, ConnectTimeout: 10 * time.Second, ShutdownGrace: 1,
	}
	if mod != nil {
		mod(&cfg)
	}
	h.svc = New(cfg, st, h.q, setup, fakeSecrets{})
	h.svc.now = func() time.Time { return time.Now().Add(time.Duration(h.skew.Load())) }
	h.quiet.Store(true)
	h.svc.SetQuiescence(func(_ string, commit func() bool) bool { return h.quiet.Load() && commit() })
	h.svc.Subscribe(func(ev Event) {
		h.evMu.Lock()
		h.events = append(h.events, ev)
		h.evMu.Unlock()
	})
	r := chi.NewRouter()
	r.Handle("/provider/v1/*", h.q.Handler())
	r.Handle(link.Path, h.svc.LinkHandler())
	handler.Store(http.Handler(r))

	tok := ids.Token("opv")
	h.provID = ids.New("prov")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: h.provID, Name: "local", TokenHash: ids.Hash(tok), CreatedAt: 1}))
	runCtx, cancel := context.WithCancel(ctx)
	svcCtx, svcCancel := context.WithCancel(ctx)
	runner := &providerrt.Runner{URL: h.srv.URL, Token: tok, Driver: drv, ClaimWait: time.Second, ShutdownGrace: time.Second}
	done := make(chan struct{})
	go func() { _ = runner.Run(runCtx); close(done) }()
	h.stopProvider = func() { cancel(); <-done }
	if run {
		go h.svc.Run(svcCtx)
	}
	go h.q.Run(svcCtx)
	// 等 provider hello 完成（Create 需要 provider 的类型表）。
	require.Eventually(t, func() bool {
		p, err := st.Q.GetProvider(ctx, h.provID)
		return err == nil && p.DefaultType != ""
	}, 5*time.Second, 20*time.Millisecond)
	t.Cleanup(func() {
		cancel()
		<-done
		svcCancel()
		h.svc.Close()
		h.srv.Close()
		_ = st.Close()
	})
	return h
}

func (h *harness) waitState(orbID, state string, within time.Duration) db.Orb {
	h.t.Helper()
	var orb db.Orb
	require.Eventually(h.t, func() bool {
		var err error
		orb, err = h.st.Q.GetOrb(context.Background(), orbID)
		return err == nil && orb.State == state
	}, within, 20*time.Millisecond, "orb %s did not reach %s (now %s)", orbID, state, orb.State)
	return orb
}

func (h *harness) eventSeq(orbID string) []string {
	evs, err := h.st.Q.ListOrbEvents(context.Background(), orbID)
	require.NoError(h.t, err)
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.FromState+">"+e.ToState)
	}
	return out
}

// ---- 测试 ----

func TestLifecycle(t *testing.T) {
	var upstreamKey atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamKey.Store(r.Header.Get("X-Api-Key") + " " + r.URL.Path)
		_, _ = io.WriteString(w, "upstream-ok")
	}))
	defer upstream.Close()

	drv := newFakeDriver()
	h := newHarness(t, drv, fakeSetup{upstream: upstream.URL}, func(c *Config) {
		c.Idle.AgentIdle = config.Duration(2 * time.Second)
		c.Idle.UserIdle = config.Duration(2 * time.Second)
	})
	h.quiet.Store(false) // 先阻止冻结，做完 egress 检查再放开
	ctx := context.Background()

	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	assert.Equal(t, "small", orb.Type)
	assert.EqualValues(t, 2, orb.Cpus)
	assert.EqualValues(t, 4096, orb.MemoryMb)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.True(t, h.svc.Connected(orb.ID))

	o := drv.orbd(orb.ID)
	require.NotNil(t, o)
	raw, ok := o.call("setup.run")
	require.True(t, ok)
	var sp apigen.LinkCtlSetupRunParams
	require.NoError(t, json.Unmarshal(raw, &sp))
	assert.Equal(t, map[string]string{"A": "1"}, sp.Env)
	assert.Equal(t, "", sp.Workdir)

	got, err := h.st.Q.GetOrb(ctx, orb.ID)
	require.NoError(t, err)
	assert.Equal(t, "fake-1", *got.OrbdVersion)
	samples, err := h.st.Q.ListOrbSamples(ctx, db.ListOrbSamplesParams{OrbID: orb.ID, FromTs: 0, ToTs: time.Now().UnixMilli() + 1000})
	require.NoError(t, err)
	require.Len(t, samples, 1)
	assert.InDelta(t, 12.5, samples[0].CpuPct, 0.001)
	assert.InDelta(t, 4, samples[0].CpuLimitCores, 0.001)
	assert.InDelta(t, 256.5, samples[0].MemCacheMb, 0.001)

	// egress：占位符在控制面被替换成真实密钥。
	o.mu.Lock()
	sess := o.sess
	o.mu.Unlock()
	est, err := sess.Open(ctx, link.StreamHeader{T: link.StreamEgress})
	require.NoError(t, err)
	_, err = io.WriteString(est, "GET /llm/anth/v1/messages HTTP/1.1\r\nHost: 127.0.0.1:7811\r\nX-Api-Key: oryn-ph-sid1\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(est), nil)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	_ = est.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "upstream-ok", string(body))
	assert.Equal(t, "real-key /v1/messages", upstreamKey.Load())

	// 空闲 2s → frozen。
	h.quiet.Store(true)
	h.waitState(orb.ID, StateFrozen, 10*time.Second)

	// 唤醒 → ready（走 resume）。
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.svc.TouchUser(ctx, orb.ID) // 交互后不会立刻再冻结
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Contains(t, o.methods(), "resume.run")
	h.quiet.Store(false)

	// 删除 → deleted；先 shutdown。
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 10*time.Second)
	assert.Equal(t, []string{"setup.run", "resume.run", "shutdown"}, o.methods())
	got, err = h.st.Q.GetOrb(ctx, orb.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.DeletedAt)
	require.Eventually(t, func() bool { return !h.svc.Connected(orb.ID) }, 5*time.Second, 20*time.Millisecond)

	assert.Equal(t, []string{
		">requested", "requested>spawning", "spawning>connecting", "connecting>setting_up", "setting_up>ready",
		"ready>freezing", "freezing>frozen",
		"frozen>waking", "waking>connecting", "connecting>resuming", "resuming>ready",
		"ready>deleting", "deleting>deleted",
	}, h.eventSeq(orb.ID))

	h.evMu.Lock()
	var kinds []string
	for _, ev := range h.events {
		if ev.OrbID == orb.ID && ev.Kind != EventState {
			kinds = append(kinds, ev.Kind)
		}
	}
	h.evMu.Unlock()
	assert.Contains(t, kinds, EventLinkUp)
	assert.Contains(t, kinds, EventLinkDown)

	// 删除后的 orb 令牌不能再建立 link。
	assert.Error(t, o.connect())
}

func TestStopSnapshotAndConnectTimeout(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, func(c *Config) { c.ConnectTimeout = 500 * time.Millisecond })
	ctx := context.Background()

	orb, err := h.svc.Create(ctx, CreateParams{Provider: "local", Type: "small"})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)

	o := drv.orbd(orb.ID)
	o.mu.Lock()
	oldSess := o.sess
	o.mu.Unlock()
	snap, err := takeSnapshot(ctx, h.svc, orb.ID)
	require.NoError(t, err)
	assert.Regexp(t, `^oryn-snap-[0-9a-z]{26}$`, snap)
	// 快照后源 orb 的令牌已轮换、旧 link 已关：等送达新令牌的 spawn 任务结束、orbd 用新令牌重连之后再停机
	// （否则停机与这次 spawn 交错，shutdown / pause 会因新 link 的到来再发一次）
	require.Eventually(t, func() bool {
		o.mu.Lock()
		sess, tok := o.sess, o.token
		o.mu.Unlock()
		got, err := h.svc.orbForToken(ctx, tok)
		pending, perr := h.st.Q.ListUnfinishedJobsByOrb(ctx, &orb.ID)
		return sess != oldSess && err == nil && got.ID == orb.ID && h.svc.Connected(orb.ID) && perr == nil && len(pending) == 0
	}, 10*time.Second, 20*time.Millisecond)

	// 手动停机：shutdown → pause{stop} → stopped；再唤醒走 resume。
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	h.waitState(orb.ID, StateStopped, 10*time.Second)
	require.ErrorIs(t, h.svc.Pause(ctx, orb.ID, PauseFreeze), ErrInvalidState)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Equal(t, []string{"setup.run", "shutdown", "resume.run"}, drv.orbd(orb.ID).methods())

	// 冻结后直接停机：先 spawn 解冻，link 恢复后 shutdown，再 stop。
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	h.waitState(orb.ID, StateStopped, 10*time.Second)
	assert.Equal(t, []string{"setup.run", "shutdown", "resume.run", "shutdown"}, drv.orbd(orb.ID).methods())
	assert.Equal(t, []string{
		">requested", "requested>spawning", "spawning>connecting", "connecting>setting_up", "setting_up>ready",
		"ready>stopping", "stopping>stopped",
		"stopped>waking", "waking>connecting", "connecting>resuming", "resuming>ready",
		"ready>freezing", "freezing>frozen", "frozen>stopping", "stopping>stopped",
	}, h.eventSeq(orb.ID))

	// 快照派生的 orb 沿用源 orb 的 provider 与类型，spawn 带 snapshotId。
	clone, err := h.svc.Create(ctx, CreateParams{SnapshotOf: orb.ID, SnapshotID: snap})
	require.NoError(t, err)
	assert.Equal(t, snap, *clone.SnapshotOf)
	h.waitState(clone.ID, StateReady, 10*time.Second)
	jl, err := h.st.Q.ListJobsByOrb(ctx, &clone.ID)
	require.NoError(t, err)
	require.NotEmpty(t, jl)
	assert.Contains(t, jl[0].Params, snap)
	assert.NotContains(t, jl[0].Params, "oot_", "orb token scrubbed from finished spawn job")

	// 无 hello → connecting 超时 → failed。
	drv.mu.Lock()
	drv.noConnect = true
	drv.mu.Unlock()
	lost, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(lost.ID, StateFailed, 10*time.Second)
	assert.Equal(t, []string{">requested", "requested>spawning", "spawning>connecting", "connecting>failed"}, h.eventSeq(lost.ID))

	_, err = h.svc.Create(ctx, CreateParams{Provider: "nope"})
	assert.ErrorIs(t, err, ErrNoProvider)
	_, err = h.svc.Create(ctx, CreateParams{Type: "huge"})
	assert.ErrorIs(t, err, ErrBadType)
}

// 快照在最后一个使用它的 orb 删除后回收；为派生而拍、但派生失败的快照立即回收。
func TestSnapshotRelease(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	ctx := context.Background()
	deletes := func() int {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		n := 0
		for _, op := range drv.ops {
			if strings.HasPrefix(op, "delete_snapshot:") {
				n++
			}
		}
		return n
	}

	src, err := h.svc.Create(ctx, CreateParams{Provider: "local", Type: "small"})
	require.NoError(t, err)
	h.waitState(src.ID, StateReady, 10*time.Second)
	snap, err := takeSnapshot(ctx, h.svc, src.ID)
	require.NoError(t, err)
	a, err := h.svc.Create(ctx, CreateParams{SnapshotOf: src.ID, SnapshotID: snap})
	require.NoError(t, err)
	b, err := h.svc.Create(ctx, CreateParams{SnapshotOf: src.ID, SnapshotID: snap})
	require.NoError(t, err)
	h.waitState(a.ID, StateReady, 10*time.Second)
	h.waitState(b.ID, StateReady, 10*time.Second)

	require.NoError(t, h.svc.Delete(ctx, a.ID))
	h.waitState(a.ID, StateDeleted, 10*time.Second)
	require.NoError(t, h.svc.Delete(ctx, src.ID))
	h.waitState(src.ID, StateDeleted, 10*time.Second)
	time.Sleep(200 * time.Millisecond)
	assert.Zero(t, deletes(), "仍有 orb 使用快照时不回收")

	require.NoError(t, h.svc.Delete(ctx, b.ID))
	h.waitState(b.ID, StateDeleted, 10*time.Second)
	require.Eventually(t, func() bool { return deletes() == 1 }, 10*time.Second, 20*time.Millisecond)
	jl, err := h.st.Q.ListJobsByOrb(ctx, &b.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.OpDeleteSnapshot, jl[len(jl)-1].Op)
	assert.Contains(t, jl[len(jl)-1].Params, snap)

	// 派生失败：快照没有任何 orb 使用，立即回收。
	src2, err := h.svc.Create(ctx, CreateParams{Provider: "local", Type: "small"})
	require.NoError(t, err)
	h.waitState(src2.ID, StateReady, 10*time.Second)
	snap2, err := takeSnapshot(ctx, h.svc, src2.ID)
	require.NoError(t, err)
	_, err = h.svc.Create(ctx, CreateParams{SnapshotOf: src2.ID, SnapshotID: snap2, Type: "huge"})
	require.ErrorIs(t, err, ErrBadType)
	require.Eventually(t, func() bool { return deletes() == 2 }, 10*time.Second, 20*time.Millisecond)
}

// TestLifecycleRealOrbd 在设置 ORYN_TEST_ORBD=<orbd 可执行文件> 时，用 process 驱动跑真实 orbd。
func TestLifecycleRealOrbd(t *testing.T) {
	bin := os.Getenv("ORYN_TEST_ORBD")
	if bin == "" {
		t.Skip("未设置 ORYN_TEST_ORBD")
	}
	abs, err := filepath.Abs(bin)
	require.NoError(t, err)
	drv := providerrt.NewProcess(t.TempDir(), abs, config.Docker{})
	drv.StopTimeout = 10 * time.Second
	t.Cleanup(drv.Close)
	h := newHarness(t, drv, &DefaultSetup{}, func(c *Config) {
		c.Idle.AgentIdle = config.Duration(2 * time.Second)
		c.Idle.UserIdle = config.Duration(2 * time.Second)
		c.ConnectTimeout = 30 * time.Second
	})
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 60*time.Second)
	h.waitState(orb.ID, StateFrozen, 30*time.Second)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.svc.TouchUser(ctx, orb.ID)
	h.waitState(orb.ID, StateReady, 60*time.Second)
	h.quiet.Store(false)
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 60*time.Second)
	assert.Equal(t, []string{
		">requested", "requested>spawning", "spawning>connecting", "connecting>setting_up", "setting_up>ready",
		"ready>freezing", "freezing>frozen",
		"frozen>waking", "waking>connecting", "connecting>resuming", "resuming>ready",
		"ready>deleting", "deleting>deleted",
	}, h.eventSeq(orb.ID), fmt.Sprintf("orbd log: %s", filepath.Join(drv.Root, "orbs", orb.ID, "orbd.log")))
}

// takeSnapshot 用新分配的快照 id 拍快照（调用方先持久化 id 的那一步在 orbs 层测试里不需要）。
func takeSnapshot(ctx context.Context, svc *Service, orbID string) (string, error) {
	id := ids.Snapshot()
	return id, svc.Snapshot(ctx, orbID, id)
}
