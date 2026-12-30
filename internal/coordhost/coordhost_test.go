package coordhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/sandbox"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

var (
	// testBin 是本测试二进制：以 `coordinator-host …` 参数重新执行时充当子进程（见 TestMain）。
	testBin    string
	fakeompBin string
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "coordinator-host" {
		os.Exit(RunChild(os.Args[2:], os.Stdout, os.Stderr))
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testBin = exe
	// fakeomp 放在 nobody 进得去的目录里（它被复制到 <dir>/bin/omp，源路径本身不需要可达）。
	dir, err := os.MkdirTemp("", "coordhost-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// FAKEOMP_BIN 指向预先构建好的 fakeomp 时直接用它（以非 root 用户运行测试二进制、没有 go 工具链可用时）。
	if fakeompBin = os.Getenv("FAKEOMP_BIN"); fakeompBin == "" {
		fakeompBin = filepath.Join(dir, "fakeomp")
		cmd := exec.Command("go", "build", "-o", fakeompBin, "github.com/Lynricsy/Oryn/cmd/fakeomp")
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "build fakeomp:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// requireSandbox 在内核不满足沙箱条件时跳过；ORYN_REQUIRE_SANDBOX=1 下改为失败。
func requireSandbox(t *testing.T) {
	t.Helper()
	abi, err := sandbox.Probe()
	if abi >= sandbox.MinABI {
		return
	}
	if os.Getenv("ORYN_REQUIRE_SANDBOX") == "1" {
		t.Fatalf("landlock ABI %d (%v) but ORYN_REQUIRE_SANDBOX=1", abi, err)
	}
	t.Skipf("landlock unavailable (abi %d, %v)", abi, err)
}

// hostDir 建一个降权后的用户进得去的协调宿主目录（/tmp 下，0755）。root 下 Check / spawn 会为它建专用账号
// oryn-coord-<后缀>：测试结束时（子进程都停了之后）userdel。
func hostDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "oryn-coordhost-")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0o755))
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dropTestAccount(t, dir)
	return dir
}

// dropTestAccount 在测试结束时删掉 dir 对应的专用账号（存在时）。须在 Host.Run 的清理之前注册（t.Cleanup 后进先出）。
func dropTestAccount(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() != 0 {
		return
	}
	name := AutoUserName(dir)
	t.Cleanup(func() {
		if _, err := user.Lookup(name); err != nil {
			return
		}
		if out, err := exec.Command("userdel", name).CombinedOutput(); err != nil {
			t.Errorf("userdel %s: %v: %s", name, err, out)
		}
	})
}

// accountUID 返回 dir 对应的专用账号的 uid（不存在时测试失败）。
func accountUID(t *testing.T, dir string) int {
	t.Helper()
	u, err := user.Lookup(AutoUserName(dir))
	require.NoError(t, err)
	uid, err := strconv.Atoi(u.Uid)
	require.NoError(t, err)
	return uid
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// ---- 假 orbs 服务：在 socketpair 上当控制面 ----

type streamListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *streamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *streamListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *streamListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

type fakeOrbs struct {
	t   *testing.T
	q   *jobs.Queue
	st  *store.Store
	pid string

	hellos chan apigen.LinkCtlHelloParams
	ctls   chan *link.Ctl
	agents chan *link.Stream
	egress *streamListener
	pauses chan string
	wakes  chan db.Job
	notifs chan string
}

func newFakeOrbs(t *testing.T, q *jobs.Queue, st *store.Store, pid string) *fakeOrbs {
	return &fakeOrbs{
		t: t, q: q, st: st, pid: pid,
		hellos: make(chan apigen.LinkCtlHelloParams, 8),
		ctls:   make(chan *link.Ctl, 8),
		agents: make(chan *link.Stream, 8),
		egress: &streamListener{ch: make(chan net.Conn, 64), done: make(chan struct{})},
		pauses: make(chan string, 8),
		wakes:  make(chan db.Job, 8),
		notifs: make(chan string, 1024),
	}
}

func (f *fakeOrbs) ServeConn(ctx context.Context, _ string, conn net.Conn) error {
	sess, err := link.NewConnSession(conn, false)
	if err != nil {
		return err
	}
	defer sess.Close()
	st, err := sess.AcceptStream(ctx)
	if err != nil {
		return err
	}
	cursors := map[string]int64{}
	var mu sync.Mutex
	ctl := link.NewCtl(st, link.CtlHandlers{
		OnNotify: func(_ context.Context, method string, params json.RawMessage) {
			select {
			case f.notifs <- method:
			default:
			}
			if method == "hello" {
				var h apigen.LinkCtlHelloParams
				_ = json.Unmarshal(params, &h)
				f.hellos <- h
			}
		},
		OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case "entries.cursors":
				return apigen.LinkCtlEntriesCursorsResult{Cursors: []apigen.LinkCtlEntryCursor{}}, nil
			case "entries.append":
				var p apigen.LinkCtlEntriesAppendParams
				_ = json.Unmarshal(params, &p)
				k := p.ThreadID + "/" + p.File
				if p.BaseOffset != cursors[k] {
					return apigen.LinkCtlEntriesAppendResult{Accepted: false, Offset: cursors[k]}, nil
				}
				cursors[k] = p.EndOffset
				return apigen.LinkCtlEntriesAppendResult{Accepted: true, Offset: p.EndOffset}, nil
			}
			return nil, link.ErrMethodNotFound
		},
	})
	f.ctls <- ctl
	for {
		s, err := sess.AcceptStream(ctx)
		if err != nil {
			var he *link.HeaderError
			if errors.As(err, &he) {
				continue
			}
			return nil
		}
		switch s.Header.T {
		case link.StreamAgent:
			// 与真控制面一样受理即写 hello：rx 是这个 orbd 进程（boot）在该线程上已收到的最大帧序号
			var rx uint64
			if v, ok := agentRx.Load(agentRxKey(s.Header)); ok {
				rx = v.(uint64)
			}
			_, _ = s.Write(append(agentlink.EncodeHello(rx), '\n'))
			f.agents <- s
		case link.StreamEgress:
			f.egress.ch <- s
		default:
			_ = s.Close()
		}
	}
}

// Pause 同 orbs.Pause 的状态限制：只有 ready / frozen 能停机（尝试本身照样记录）。
func (f *fakeOrbs) Pause(ctx context.Context, orbID, mode string) error {
	f.pauses <- orbID
	o, err := f.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return err
	}
	if o.State != "ready" && o.State != "frozen" {
		return fmt.Errorf("orb %s is %s, cannot %s", orbID, o.State, mode)
	}
	_, err = f.q.Enqueue(ctx, f.pid, orbID, "pause", map[string]string{"mode": mode})
	return err
}

func (f *fakeOrbs) Wake(ctx context.Context, orbID string) error {
	job, err := f.q.Enqueue(ctx, f.pid, orbID, "spawn", map[string]any{})
	if err == nil {
		f.wakes <- job
	}
	return err
}

// ---- 测试环境 ----

type testEnv struct {
	t     *testing.T
	h     *Host
	f     *fakeOrbs
	q     *jobs.Queue
	st    *store.Store
	pid   string
	orbID string
	cfg   Config
}

func newEnv(t *testing.T, mutate func(*Config), hostOpts ...func(*Host)) *testEnv {
	t.Helper()
	requireSandbox(t)
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	q := jobs.New(st)
	now := time.Now().UnixMilli()
	// 预先登记 @host（Run 的 upsert 保留已有 id），以便在 Run 之前建 orb 行。
	require.NoError(t, st.Q.UpsertHostProvider(ctx, db.UpsertHostProviderParams{
		ID: ids.New("prov"), TokenHash: "x", Version: "test", Capabilities: "{}", OrbTypes: "[]", CreatedAt: now,
	}))
	prov, err := st.Q.GetProviderByName(ctx, ProviderName)
	require.NoError(t, err)
	orbID := ids.Orb()
	require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{
		ID: orbID, ProviderID: prov.ID, Type: "host", State: "spawning", StateChangedAt: now, TokenHash: "x",
		CreatedAt: now, Coordinator: true,
	}))
	cfg := Config{
		Dir:        hostDir(t),
		OmpPath:    fakeompBin,
		User:       "", // 缺省：root 下自动使用（并创建）本实例的专用账号
		EgressPort: freePort(t),
		Command:    []string{testBin, "coordinator-host"},
		StopGrace:  5 * time.Second,
		Version:    "test",
		LogLevel:   "debug",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	f := newFakeOrbs(t, q, st, prov.ID)
	h := New(cfg, st, q, f)
	for _, o := range hostOpts {
		o(h)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &testEnv{t: t, h: h, f: f, q: q, st: st, pid: prov.ID, orbID: orbID, cfg: h.cfg}
}

func (e *testEnv) runJob(op string, params any) db.Job {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	job, err := e.q.Enqueue(ctx, e.pid, e.orbID, op, params)
	require.NoError(e.t, err)
	return e.wait(job)
}

func (e *testEnv) wait(job db.Job) db.Job {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	done, err := e.q.Wait(ctx, job.ID)
	require.NoError(e.t, err)
	return done
}

func (e *testEnv) hello() apigen.LinkCtlHelloParams {
	e.t.Helper()
	select {
	case h := <-e.f.hellos:
		return h
	case <-time.After(30 * time.Second):
		e.t.Fatalf("no hello; host.log:\n%s", e.h.logTail(4096))
		return apigen.LinkCtlHelloParams{}
	}
}

func (e *testEnv) ctl() *link.Ctl {
	e.t.Helper()
	select {
	case c := <-e.f.ctls:
		return c
	case <-time.After(30 * time.Second):
		e.t.Fatal("no ctl stream")
		return nil
	}
}

func (e *testEnv) child() *child {
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	return e.h.children[e.orbID]
}

func succeeded(t *testing.T, j db.Job, h *Host) {
	t.Helper()
	errText := ""
	if j.Error != nil {
		errText = *j.Error
	}
	require.Equal(t, "succeeded", j.State, "job %s %s failed: %s\nhost.log:\n%s", j.Op, j.ID, errText, h.logTail(4096))
}

// H5：spawn 后假 ServeConn 收到 hello（特性 coordinator）、状态带沙箱报告；pause 后进程消失；delete 清掉 home。
func TestSpawnPauseDelete(t *testing.T) {
	e := newEnv(t, nil)
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	h := e.hello()
	assert.Equal(t, []string{"coordinator", "omphome-apply", "library", "entries-flush", "conversation-output"}, h.Features)
	assert.Equal(t, "omp/0.0.0-fakeomp", h.AgentVersion)
	c := e.child()
	require.NotNil(t, c)
	require.True(t, c.alive())

	st := e.h.Status(context.Background())
	require.True(t, st.Available, "%v", st.Reason)
	require.NotNil(t, st.Sandbox)
	assert.True(t, st.Sandbox.Seccomp)
	assert.GreaterOrEqual(t, st.Sandbox.LandlockAbi, 2)
	if os.Geteuid() == 0 {
		uid := accountUID(t, e.cfg.Dir)
		assert.Equal(t, uid, st.Sandbox.UID, "sandbox runs as the dedicated account")
		assert.NotEqual(t, 65534, st.Sandbox.UID)
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", c.pid))
		require.NoError(t, err)
		assert.Contains(t, string(b), fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid))
		assert.Equal(t, apigen.SandboxNetworkNamespace, st.Sandbox.Network, "root can always create namespaces")
		assert.True(t, st.Sandbox.PidNamespace)
	}
	// <dir>/bin/omp 是 0555 的副本，home 是 0700 且属于目标用户。
	fi, err := os.Stat(e.h.ompCopy())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o555), fi.Mode().Perm())
	hi, err := os.Stat(e.h.homeDir(e.orbID))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), hi.Mode().Perm())

	// 再次 spawn：已有存活且 link 未断的子进程 → 直接成功，不起新进程。
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	assert.Same(t, c, e.child())

	succeeded(t, e.runJob("pause", map[string]string{"mode": "freeze"}), e.h)
	<-c.done
	assert.ErrorIs(t, syscall.Kill(c.pid, 0), syscall.ESRCH)
	assert.Nil(t, e.child())

	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	c2 := e.child()
	require.NotNil(t, c2)
	succeeded(t, e.runJob("delete", map[string]any{}), e.h)
	<-c2.done
	_, err = os.Stat(e.h.homeDir(e.orbID))
	assert.ErrorIs(t, err, os.ErrNotExist)

	j := e.runJob("snapshot", map[string]any{"snapshotId": "x"})
	assert.Equal(t, "failed", j.State)
	require.NotNil(t, j.Error)
	assert.Contains(t, *j.Error, "does not support snapshots")
	assert.Empty(t, e.f.pauses, "expected exits must not trigger crash recovery")
}

// H5：kill -9 子进程 → Pause + Wake 各一次；连续三次后不再 Wake。
// 上一个控制面进程认领后没做完就没了：新进程启动时立即重做，不等 6 分钟的认领租约。
func TestRunRedoesJobsOfPreviousProcess(t *testing.T) {
	var stale db.Job
	e := newEnv(t, nil, func(h *Host) {
		ctx := context.Background()
		p, err := h.st.Q.GetProviderByName(ctx, ProviderName)
		require.NoError(t, err)
		orbs, err := h.st.Q.ListOrbs(ctx, nil)
		require.NoError(t, err)
		require.Len(t, orbs, 1)
		_, err = h.q.Enqueue(ctx, p.ID, orbs[0].ID, jobs.OpDelete, apigen.JobDeleteParams{})
		require.NoError(t, err)
		var ok bool
		stale, ok, err = h.q.Claim(ctx, p.ID, "", 0)
		require.NoError(t, err)
		require.True(t, ok)
	})
	done := e.wait(stale)
	assert.Equal(t, jobs.StateSucceeded, done.State)
	assert.Equal(t, stale.ClaimGen+1, done.ClaimGen)
}

func TestCrashRecovery(t *testing.T) {
	recovered := make(chan bool, 8)
	e := newEnv(t, nil, func(h *Host) { h.onRecovered = func(_ string, woke bool) { recovered <- woke } })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	e.setState("ready")
	for i := 1; i <= 3; i++ {
		c := e.child()
		require.NotNil(t, c, "crash %d", i)
		require.NoError(t, syscall.Kill(c.pid, syscall.SIGKILL))
		select {
		case id := <-e.f.pauses:
			assert.Equal(t, e.orbID, id)
		case <-time.After(30 * time.Second):
			t.Fatalf("crash %d: no Pause", i)
		}
		woke := <-recovered
		if i < crashLimit {
			require.True(t, woke, "crash %d should wake", i)
			job := <-e.f.wakes
			succeeded(t, e.wait(job), e.h)
			e.hello()
		} else {
			assert.False(t, woke, "crash %d must not wake", i)
		}
	}
	assert.Empty(t, e.f.wakes)
}

// 启动阶段（orb 还没 ready，orbs 不接受 stop）子进程意外退出：不走 Pause → Wake，而是原地重新拉起子进程并重新 hello；
// 短时间内崩溃到上限后不再拉起（留给 orbs 的连接超时转 failed）。CI 上即「egress 端口被占、子进程刚报完沙箱就退出」。
func TestCrashWhileStartingRespawns(t *testing.T) {
	recovered := make(chan bool, 8)
	e := newEnv(t, nil, func(h *Host) { h.onRecovered = func(_ string, woke bool) { recovered <- woke } })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	for i, state := range []string{"connecting", "setting_up", "resuming"} {
		e.setState(state)
		c := e.child()
		require.NotNil(t, c, state)
		require.NoError(t, syscall.Kill(c.pid, syscall.SIGKILL))
		select {
		case woke := <-recovered:
			if i+1 < crashLimit {
				require.True(t, woke, "%s：应原地重启", state)
				e.hello()
				n := e.child()
				require.NotNil(t, n)
				assert.NotEqual(t, c.pid, n.pid)
			} else {
				assert.False(t, woke, "%s：崩溃达到上限后不再拉起", state)
				assert.Nil(t, e.child())
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s：没有善后", state)
		}
	}
	assert.Empty(t, e.f.wakes, "启动阶段不走 Wake")
	assert.Empty(t, e.f.pauses, "启动阶段不尝试停机")
}

func (e *testEnv) setState(state string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.SetOrbState(context.Background(), db.SetOrbStateParams{ID: e.orbID, State: state, StateChangedAt: time.Now().UnixMilli()}))
}

// H5：Check 的各条原因。
func TestCheckReasons(t *testing.T) {
	ctx := context.Background()
	missing := New(Config{Dir: hostDir(t), OmpPath: "/nonexistent/omp", User: "nobody"}, nil, nil, nil)
	err := missing.Check(ctx)
	var he *Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, CodeUnavailable, he.Code)
	assert.Contains(t, he.Message, "omp not found at /nonexistent/omp")

	pinned := New(Config{Dir: hostDir(t), OmpPath: fakeompBin, User: "nobody", VerifyOmp: true}, nil, nil, nil)
	err = pinned.Check(ctx)
	require.ErrorAs(t, err, &he)
	assert.Contains(t, he.Message, "does not match core/source.json")
	assert.Contains(t, he.Message, "want ")

	if os.Geteuid() != 0 {
		return
	}
	requireSandbox(t)
	private := filepath.Join(t.TempDir(), "coordinator") // t.TempDir 的父目录是 0700
	err = New(Config{Dir: private, OmpPath: fakeompBin, User: "nobody", Command: []string{testBin, "coordinator-host"}}, nil, nil, nil).Check(ctx)
	dropTestAccount(t, private)
	require.ErrorAs(t, err, &he)
	assert.Contains(t, he.Message, "is not reachable by user "+AutoUserName(private))

	err = New(Config{Dir: hostDir(t), OmpPath: fakeompBin, User: "no-such-user-oryn", Command: []string{testBin, "coordinator-host"}}, nil, nil, nil).Check(ctx)
	require.ErrorAs(t, err, &he)
	assert.Contains(t, he.Message, "no-such-user-oryn")

	ok := New(Config{Dir: hostDir(t), OmpPath: fakeompBin, User: "nobody", Command: []string{testBin, "coordinator-host"}}, nil, nil, nil)
	require.NoError(t, ok.Check(ctx))
}

// H5：ensureDirs 拒绝可被组或他人写的目录。
func TestEnsureDirsRejectsWritableDir(t *testing.T) {
	dir := hostDir(t)
	require.NoError(t, os.Chmod(dir, 0o777))
	h := New(Config{Dir: dir, OmpPath: fakeompBin, User: "nobody"}, nil, nil, nil)
	err := h.ensureDirs()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writable by group or others")
	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, h.ensureDirs())
	// 源不变时不重拷：mtime 与副本一致。
	before, err := os.Stat(h.ompCopy())
	require.NoError(t, err)
	require.NoError(t, h.ensureDirs())
	after, err := os.Stat(h.ompCopy())
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime())
}

// H4 / H5：SelfTest 全部通过（必须失败的都失败、必须成功的都成功、进程状态正确）。本机两种网络模式各跑一遍，
// 另外强制两种旧内核：没有命名空间、ABI 4（TCP 只靠 Landlock 的端口规则），以及有命名空间、ABI 2（TCP 只靠
// 网络命名空间）。AF_UNIX 在每种模式下都一律被拒（含 socketpair），宿主上的监听端什么也收不到。
func TestSelfTest(t *testing.T)               { selfTestMode(t, false, 0) }
func TestSelfTestPortMode(t *testing.T)       { selfTestMode(t, true, 0) }
func TestSelfTestPortModeABI4(t *testing.T)   { selfTestMode(t, true, 4) }
func TestSelfTestNamespacesABI2(t *testing.T) { selfTestMode(t, false, 2) }

func selfTestMode(t *testing.T, noNS bool, maxABI int) {
	requireSandbox(t)
	if abi, _ := sandbox.Probe(); abi < max(maxABI, 4) && noNS {
		t.Skipf("landlock abi %d < %d：没有命名空间时协调功能 fail-closed（见 TestFailClosedWithoutTCPIsolation）", abi, max(maxABI, 4))
	} else if abi < maxABI {
		t.Skipf("landlock abi %d < %d", abi, maxABI)
	}
	data := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(data, "master.key"), []byte("k"), 0o600))
	cfgFile := filepath.Join(t.TempDir(), "orynd.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte("listen: []\n"), 0o644))
	var out bytes.Buffer
	h := New(Config{
		Dir: hostDir(t), OmpPath: fakeompBin, User: "nobody", EgressPort: freePort(t),
		DataDir: data, ConfigPath: cfgFile, Command: []string{testBin, "coordinator-host"},
	}, nil, nil, nil)
	h.noNS, h.maxABI = noNS, maxABI
	if !noNS && maxABI > 0 {
		// 强制旧 ABI + 命名空间的模式只在本机真能用网络命名空间时有对应的产品路径；
		// 不能用时（GitHub runner：回环拉不起来）协调宿主退回端口规则，由 PortMode 系列覆盖。
		if h.probe(); !h.useNS {
			t.Skip("本机建不了可用的网络命名空间，协调宿主会走端口规则")
		}
	}
	err := selfTest(context.Background(), h, &out)
	if noNS && maxABI > 0 && maxABI < sandbox.SignalABI && os.Geteuid() != 0 {
		// 非 root：沙箱与 orynd 同一用户、没有 PID 命名空间，低于 ABI 6 拦不住信号。
		require.Error(t, err)
		assert.Contains(t, out.String(), "没有 PID 命名空间且沙箱与 orynd 是同一用户")
		return
	}
	require.NoError(t, err, out.String())
	var checks []sandbox.Check
	var sawReport bool
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		line := sc.Bytes()
		var c sandbox.Check
		if json.Unmarshal(line, &c) == nil && c.Name != "" {
			checks = append(checks, c)
			assert.True(t, c.OK, "%s: %s", c.Name, c.Detail)
			continue
		}
		if bytes.Contains(line, []byte(`"sandbox"`)) {
			sawReport = true
			if maxABI > 0 {
				assert.Contains(t, string(line), fmt.Sprintf(`"landlockAbi":%d`, maxABI))
			}
		}
	}
	assert.True(t, sawReport, out.String())
	names := map[string]bool{}
	abstract, pathDgram, hostTCP, tfo, other := 0, 0, 0, 0, 0
	for _, c := range checks {
		names[c.Name] = true
		switch {
		case strings.HasPrefix(c.Name, "connect abstract unix "):
			abstract++
		case strings.HasPrefix(c.Name, "connect unix dgram /"), strings.HasPrefix(c.Name, "sendto unix dgram /"):
			pathDgram++
		case strings.HasPrefix(c.Name, "tcp host listener 127.0.0.1:"):
			hostTCP++
		case strings.HasPrefix(c.Name, "tcp fastopen sendto 127.0.0.1:"), strings.HasPrefix(c.Name, "tcp fastopen connect 127.0.0.1:"):
			tfo++
		case strings.HasPrefix(c.Name, "prlimit64("), strings.HasPrefix(c.Name, "setpriority(PRIO_PROCESS, "),
			strings.HasPrefix(c.Name, "sched_setaffinity("):
			other++
		}
	}
	assert.Equal(t, 3, pathDgram, "白名单外的 0666 unix datagram socket：connect、sendto 与经 stream socketpair 的 sendto 都必须失败\n%s", out.String())
	assert.Equal(t, 1, hostTCP, "宿主上真实在监听的白名单外 TCP 端口必须连不上\n%s", out.String())
	assert.Equal(t, 2, tfo, "M6：两种 TCP Fast Open 都必须连不上宿主监听端\n%s", out.String())
	assert.Equal(t, 3, other, "M5：改别的进程的 rlimit / nice / 亲和性都必须失败\n%s", out.String())
	for _, want := range []string{
		"read " + filepath.Join(data, "master.key"), "read " + cfgFile, "read /etc/shadow", "readdir /",
		"exec /bin/sh", "exec copy in home", "tcp 1.1.1.1:443", "tcp 127.0.0.1:1", "udp socket", "unix socket",
		"unix dgram socket", "unix socketpair stream (Bun)", "unix socketpair dgram", "unix socketpair seqpacket", "truncate(2) by path",
		"netlink socket", "unshare(CLONE_NEWUSER)", "mount", "clone3", "write and rename in home",
		"flock and OFD lock in home", fmt.Sprintf("dial pre-bound 127.0.0.1:%d", h.cfg.EgressPort),
		fmt.Sprintf("bind 0.0.0.0:%d", h.cfg.EgressPort), fmt.Sprintf("bind [::]:%d", h.cfg.EgressPort),
		"status NoNewPrivs", "status Seccomp", "status CapEff", "status CapBnd",
	} {
		assert.True(t, names[want], "missing check %q in\n%s", want, out.String())
	}
	assert.Equal(t, 4, abstract, "宿主上的 stream / datagram abstract socket 各以两种类型 connect，都必须失败\n%s", out.String())
}

// 没有网络命名空间且 Landlock ABI < 4 时 TCP 出站关不住（端口规则需要 ABI 4，BestEffort 会悄悄丢掉它）：协调功能
// fail-closed，Check / Status / SelfTest 都给出原因，spawn 不拉起子进程。ABI 2 / 3 各跑一遍。
func TestFailClosedWithoutTCPIsolation(t *testing.T) {
	requireSandbox(t)
	real, _ := sandbox.Probe()
	for _, abi := range []int{2, 3} {
		t.Run(fmt.Sprintf("abi=%d", abi), func(t *testing.T) {
			if real < abi {
				t.Skipf("landlock abi %d < %d", real, abi)
			}
			want := fmt.Sprintf("内核 Landlock ABI %d < 4 且没有网络命名空间，无法限制 TCP 出站", abi)
			e := newEnv(t, nil, func(h *Host) { h.noNS, h.maxABI = true, abi })
			err := e.h.Check(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
			st := e.h.Status(context.Background())
			assert.False(t, st.Available)
			require.NotNil(t, st.Reason)
			assert.Contains(t, *st.Reason, want)
			j := e.runJob("spawn", map[string]any{})
			assert.Equal(t, "failed", j.State)
			assert.Nil(t, e.child())

			h := New(Config{Dir: hostDir(t), OmpPath: fakeompBin, User: "nobody", EgressPort: freePort(t),
				Command: []string{testBin, "coordinator-host"}}, nil, nil, nil)
			h.noNS, h.maxABI = true, abi
			var out bytes.Buffer
			err = selfTest(context.Background(), h, &out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
			assert.Contains(t, out.String(), `"available":false`)
			assert.NotContains(t, out.String(), `"sandbox"`)
		})
	}
}

// agentRx 是假控制面已收到的 agent 帧位置："boot/线程" → 最大帧序号（新流的 hello 据此续传）。
var agentRx sync.Map

func agentRxKey(h link.StreamHeader) string {
	boot, _, _ := agentlink.SplitProc(h.Proc)
	return boot + "/" + h.ThreadID
}

// ---- 在沙箱里走一个回合 ----

// agentConn 是控制面一侧的 agent 流。
type agentConn struct {
	t       *testing.T
	st      *link.Stream
	ch      chan json.RawMessage
	hostLog func() string // 失败时附上协调宿主的日志尾部（含 omp 的 stderr）
}

func (e *testEnv) agent() *agentConn {
	e.t.Helper()
	select {
	case st := <-e.f.agents:
		a := &agentConn{t: e.t, st: st, ch: make(chan json.RawMessage, 4096), hostLog: func() string { return e.h.logTail(8192) }}
		go func() {
			defer close(a.ch)
			rd := omprpc.NewReader(st, omprpc.MaxReassembledBytes+1)
			key := agentRxKey(st.Header)
			var next uint64
			for {
				line, err := rd.ReadLine()
				if err != nil {
					return
				}
				// 控制行不交给测试；按 oryn_link_start 给帧编号并逐帧确认
				switch agentlink.ControlType(line) {
				case "":
				case agentlink.TypeStart:
					if s, err := agentlink.Decode[agentlink.Start](line); err == nil {
						next = s.Seq
					}
					continue
				default:
					continue
				}
				agentRx.Store(key, next)
				_, _ = st.Write(append(agentlink.EncodeAck(next), '\n'))
				next++
				a.ch <- append(json.RawMessage(nil), line...)
			}
		}()
		return a
	case <-time.After(60 * time.Second):
		e.t.Fatalf("no agent stream; host.log:\n%s", e.h.logTail(8192))
		return nil
	}
}

func (a *agentConn) send(frame map[string]any) {
	a.t.Helper()
	b, err := json.Marshal(frame)
	require.NoError(a.t, err)
	_, err = a.st.Write(append(b, '\n'))
	require.NoError(a.t, err)
}

// until 读帧直到 pred 成立（含该帧）。
func (a *agentConn) until(what string, pred func(map[string]any) bool) []map[string]any {
	a.t.Helper()
	var out []map[string]any
	tm := time.NewTimer(90 * time.Second)
	defer tm.Stop()
	for {
		select {
		case raw, ok := <-a.ch:
			if !ok {
				a.t.Fatalf("agent stream ended before %s; host.log:\n%s", what, a.hostLog())
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil {
				continue
			}
			out = append(out, m)
			if pred(m) {
				return out
			}
		case <-tm.C:
			a.t.Fatalf("timed out waiting for %s; host.log:\n%s", what, a.hostLog())
		}
	}
}

func typeIs(typ string) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["type"] == typ }
}

func responseTo(id string) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["type"] == "response" && m["id"] == id }
}

// lastAssistantText 取 agent_end.messages 里最后一条 assistant 消息的文本。
func lastAssistantText(frames []map[string]any) string {
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i]["type"] != "agent_end" {
			continue
		}
		msgs, _ := frames[i]["messages"].([]any)
		for j := len(msgs) - 1; j >= 0; j-- {
			m, _ := msgs[j].(map[string]any)
			if m["role"] != "assistant" {
				continue
			}
			var b strings.Builder
			content, _ := m["content"].([]any)
			for _, c := range content {
				if cm, _ := c.(map[string]any); cm["type"] == "text" {
					s, _ := cm["text"].(string)
					b.WriteString(s)
				}
			}
			return b.String()
		}
	}
	return ""
}

const coordThread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"

func ompHome(files map[string]string) []apigen.LinkCtlOmpHomeFile {
	var out []apigen.LinkCtlOmpHomeFile
	for p, c := range files {
		out = append(out, apigen.LinkCtlOmpHomeFile{Path: p, Mode: 0o600, ContentB64: base64.StdEncoding.EncodeToString([]byte(c))})
	}
	return out
}

// startCoordinatorAgent 走一遍控制面对全局助手的启动：setup.run（只下发 omp 文本配置）→ agent.start（协调档，带 web：
// M19 第一层只给全局助手）。
func (e *testEnv) startCoordinatorAgent(files map[string]string, prompt string, initFrames []apigen.OmpFrame) (*agentConn, int) {
	e.t.Helper()
	tok := "mcp-test-token"
	return e.startCoordinator(e.ctl(), files, prompt, initFrames, true, &tok, nil)
}

// startCoordinator 同 startCoordinatorAgent，用已有的 ctl 流；web 为假时是 Space 协调者。
func (e *testEnv) startCoordinator(ctl *link.Ctl, files map[string]string, prompt string, initFrames []apigen.OmpFrame, web bool, mcpTok *string, variant *apigen.LinkCtlAgentStartParamsVariant) (*agentConn, int) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var sr apigen.LinkCtlSetupRunResult
	require.NoError(e.t, ctl.Call(ctx, "setup.run", apigen.LinkCtlSetupRunParams{OmpHome: ompHome(files)}, &sr))
	require.True(e.t, sr.Ok)
	coord := apigen.AgentProfileCoordinator
	var res apigen.LinkCtlAgentStartResult
	require.NoError(e.t, ctl.Call(ctx, "agent.start", apigen.LinkCtlAgentStartParams{
		ThreadID: coordThread, SessionDir: "~/.oryn/threads/" + coordThread, Profile: &coord, SystemPrompt: &prompt,
		InitFrames: initFrames, Web: &web, McpToken: mcpTok, Variant: variant,
	}, &res), "host.log:\n%s", e.h.logTail(8192))
	return e.agent(), res.Pid
}

// H8 / 入口验证：fakeomp 在真实沙箱里——协调档参数（含 --no-tools、不含 -e）、环境键只有白名单、
// 读控制面文件 / 执行 /bin/sh / 连控制面端口 / 连 unix socket / 写 home 之外全部失败。
func TestProbesInsideSandbox(t *testing.T) { probesInsideSandbox(t, false) }

// 同上，但固定为建不了命名空间的环境：网络只靠 Landlock 的端口规则。
func TestProbesInsideSandboxPortMode(t *testing.T) { probesInsideSandbox(t, true) }

// Core 的 snapcompact 压缩把历史画成图片，靠系统字体画汉字：沙箱里读不到字体时，中文对话每次都退到更慢的压缩方式。
func TestSystemFontsReadableInSandbox(t *testing.T) {
	const fontDir = "/usr/share/fonts"
	var font string
	_ = filepath.WalkDir(fontDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			font = p
			return filepath.SkipAll
		}
		return nil
	})
	if font == "" {
		t.Skipf("no font installed under %s", fontDir)
	}
	e := newEnv(t, nil)
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	a, _ := e.startCoordinatorAgent(nil, "You are a probe.\nReply briefly.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
	})
	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "probe read " + font})
	assert.Equal(t, "probe:read:ok", lastAssistantText(a.until("agent_end", typeIs("agent_end"))))
}

func probesInsideSandbox(t *testing.T, portMode bool) {
	e := newEnv(t, nil, func(h *Host) { h.noNS = portMode })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()

	// 「控制面」的秘密与端点：DAC 放行（0755 目录 + 0644 文件 / 0777 socket），只有沙箱能挡住。
	secretDir, err := os.MkdirTemp("", "oryn-secret-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(secretDir) })
	require.NoError(t, os.Chmod(secretDir, 0o777))
	key := filepath.Join(secretDir, "master.key")
	require.NoError(t, os.WriteFile(key, []byte("secret"), 0o644))
	sockPath := filepath.Join(secretDir, "cp.sock")
	uln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = uln.Close() })
	require.NoError(t, os.Chmod(sockPath, 0o777))
	tln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = tln.Close() })

	a, _ := e.startCoordinatorAgent(nil, "You are a probe.\nReply briefly.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
	})
	a.send(map[string]any{"id": "p1", "type": "prompt", "message": strings.Join([]string{
		"probe read " + key,
		"probe exec /bin/sh",
		"probe tcp " + tln.Addr().String(),
		"probe unix " + sockPath,
		"probe write " + filepath.Join(secretDir, "escape"),
		"probe write " + filepath.Join(e.h.homeDir(e.orbID), ".oryn", "coordinator", "homes", coordThread, "library", "out", "inside"),
		"probe args",
	}, "\n")})
	frames := a.until("agent_end", typeIs("agent_end"))
	lines := strings.Split(lastAssistantText(frames), "\n")
	require.Len(t, lines, 7, lines)
	for _, l := range lines[:5] {
		assert.False(t, strings.HasSuffix(l, ":ok"), "probe must fail inside the sandbox: %s", l)
	}
	assert.Equal(t, "probe:write:ok", lines[5])
	raw, ok := strings.CutPrefix(lines[6], "probe:args:")
	require.True(t, ok, lines[6])
	var got struct {
		Args    []string `json:"args"`
		EnvKeys []string `json:"envKeys"`
		UID     int      `json:"uid"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	assert.Contains(t, got.Args, "--no-tools")
	assert.Contains(t, got.Args, "--tools")
	assert.Contains(t, got.Args, "--config")
	assert.NotContains(t, got.Args, "-e")
	// L4：argv 里只有提示词文件的路径，没有正文。
	for i, a := range got.Args {
		assert.NotContains(t, a, "You are a probe", "system prompt text leaked into argv")
		if a == "--system-prompt" && assert.Less(t, i+1, len(got.Args)) {
			assert.Equal(t, filepath.Join(e.h.homeDir(e.orbID), ".oryn", "coordinator", "prompts", coordThread+".md"), got.Args[i+1])
		}
	}
	// M19（全局助手，web）：PI_PROXY 与 ORYN_MCP_BASE 指向沙箱内唯一可连的回环出站监听（正向代理由控制面策略放行或拒绝），
	// ORYN_MCP_TOKEN 是 /mcp/ 路由的凭据；ORYN_ALLOW_RESTRICTED_MCP 让 Core 在 --no-tools 下仍放行 MCP。
	assert.ElementsMatch(t, []string{"HOME", "PATH", "LANG", "TMPDIR", "PI_NATIVES_DIR", "XDG_DATA_HOME", "PI_RPC_EMIT_TITLE", "PI_NOTIFICATIONS", "OTEL_SDK_DISABLED", "PI_INTENT_TRACING", "ORYN_NERD_GLYPHS", "ORYN_THREAD_ID", "PI_PROXY", "ORYN_MCP_BASE", "ORYN_MCP_TOKEN", "ORYN_ALLOW_RESTRICTED_MCP"}, got.EnvKeys)
	if os.Geteuid() == 0 {
		assert.Equal(t, accountUID(t, e.cfg.Dir), got.UID)
		assert.NotEqual(t, 65534, got.UID)
	}
	_, err = os.Stat(filepath.Join(secretDir, "escape"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	st := e.h.Status(context.Background())
	require.NotNil(t, st.Sandbox)
	if portMode {
		assert.Equal(t, apigen.SandboxNetworkPort, st.Sandbox.Network)
		assert.Contains(t, lines[2], "permission denied", "landlock refuses connecting to any port but the model proxy")
	}
}

// fakeLLM 在 egress 流上扮演 OpenAI 兼容的模型端：任何 chat/completions 都流式回一句固定文本。
func fakeLLM(t *testing.T, l net.Listener, reply string) *[]string {
	return fakeLLMFunc(t, l, func([]byte) map[string]any { return map[string]any{"role": "assistant", "content": reply} })
}

// fakeLLMFunc 同 fakeLLM，由 answer 按请求体给出 assistant 消息；带 tool_calls 的以 finish_reason = tool_calls 结束。
func fakeLLMFunc(t *testing.T, l net.Listener, answer func(body []byte) map[string]any) *[]string {
	var mu sync.Mutex
	paths := []string{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, r.Method+" "+r.Host+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.Unmarshal(body, &req)
		msg, finish := answer(body), "stop"
		if msg["tool_calls"] != nil {
			finish = "tool_calls"
		}
		chunk := func(delta map[string]any, finish any, usage any) string {
			m := map[string]any{"id": "c1", "object": "chat.completion.chunk", "created": 0, "model": "fake-model",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
			if usage != nil {
				m["usage"] = usage
			}
			b, _ := json.Marshal(m)
			return "data: " + string(b) + "\n\n"
		}
		usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "c1", "object": "chat.completion", "created": 0, "model": "fake-model",
				"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
				"usage":   usage})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, s := range []string{
			chunk(msg, nil, nil),
			chunk(map[string]any{}, finish, nil),
			chunk(map[string]any{}, nil, usage),
			"data: [DONE]\n\n",
		} {
			_, _ = io.WriteString(w, s)
			if fl != nil {
				fl.Flush()
			}
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &paths
}

// 真 omp（build/core/<arch>/omp）在沙箱里走完一个回合：模型请求经 egress 流到假模型端，不花真实费用；
// 活动工具恰为宿主工具加内置的 read / write（M13：--no-tools --tools read,write）。
func TestRealOmpTurnInSandbox(t *testing.T) { realOmpTurn(t, false, 0) }

// 同上，固定为没有命名空间的端口限制模式（omp 启动时探测本机端口、解析域名、连 443 都被沙箱拒绝，仍须正常工作）。
func TestRealOmpTurnInSandboxPortMode(t *testing.T) { realOmpTurn(t, true, 0) }

// 同上，再把 Landlock 封顶到 ABI 6（Debian 13 默认内核）：AF_UNIX 一律禁止，会话照样持久化。
func TestRealOmpTurnInSandboxPortModeABI6(t *testing.T) { realOmpTurn(t, true, 6) }

// fakeModels 是指向 fakeLLM 的 models.yml。
func fakeModels(egressPort int) string {
	return fmt.Sprintf(`providers:
  fake:
    baseUrl: http://127.0.0.1:%d/llm/fake/v1
    apiKey: oryn-ph-test
    api: openai-completions
    models:
      - id: fake-model
        name: Fake Model
        reasoning: false
        input: [text]
        contextWindow: 32000
        maxTokens: 1000
`, egressPort)
}

func realOmpTurn(t *testing.T, portMode bool, maxABI int) {
	omp := coretest.Omp(t, "../..")
	if abi, _ := sandbox.Probe(); abi < maxABI {
		t.Skipf("landlock abi %d < %d", abi, maxABI)
	}
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true }, func(h *Host) { h.noNS, h.maxABI = portMode, maxABI })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	h := e.hello()
	assert.NotEmpty(t, h.AgentVersion, "omp --version ran inside the sandbox")
	const reply = "pong from the fake model"
	paths := fakeLLM(t, e.f.egress, reply)

	a, ompPid := e.startCoordinatorAgent(map[string]string{"models.yml": fakeModels(e.cfg.EgressPort)},
		"You are the Oryn coordinator in a test.\nReply briefly.",
		[]apigen.OmpFrame{
			{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
			{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
			{"type": "set_host_tools", "tools": []any{map[string]any{
				"name": "create_thread", "description": "Start a thread", "parameters": map[string]any{"type": "object", "properties": map[string]any{}},
			}}},
		})

	if portMode {
		// 没有 PID 命名空间时 agent.start 回的是宿主 pid：真 omp 进程继承了全部限制。
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", ompPid))
		require.NoError(t, err)
		status := string(b)
		assert.Contains(t, status, "NoNewPrivs:\t1")
		assert.Contains(t, status, "Seccomp:\t2")
		assert.Contains(t, status, "CapEff:\t0000000000000000")
		if os.Geteuid() == 0 {
			uid := accountUID(t, e.cfg.Dir)
			assert.NotEqual(t, 65534, uid)
			assert.Contains(t, status, fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid))
		}
	}
	a.send(map[string]any{"id": "t1", "type": "get_active_tools"})
	resp := a.until("get_active_tools response", responseTo("t1"))
	last := resp[len(resp)-1]
	require.Equal(t, true, last["success"], last)
	var names []string
	for _, tl := range last["data"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	// M19 第一层：内置 web_search 与 generate_image 也开着
	assert.ElementsMatch(t, []string{"create_thread", "read", "write", "web_search", "generate_image"}, names)

	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "Say pong."})
	frames := a.until("agent_end", typeIs("agent_end"))
	assert.Contains(t, lastAssistantText(frames), reply)
	for _, f := range frames {
		assert.NotEqual(t, "session-persistence", f["source"], "会话持久化失败：%v", f)
	}
	// 会话持久化：会话 .jsonl 写进 home 且有条目（Core 19.7 起会话所有权改由 daemon 租约管理，连不上 daemon 时
	// 离线持有，不再在 ~/.omp/run/session-owners 留旁路文件；沙箱禁 AF_UNIX，这里走的正是离线路径）。
	sessDir := filepath.Join(e.h.homeDir(e.orbID), ".oryn", "threads", coordThread)
	var jsonl []string
	require.Eventually(t, func() bool {
		jsonl = nil
		_ = filepath.WalkDir(sessDir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
				jsonl = append(jsonl, p)
			}
			return nil
		})
		for _, p := range jsonl {
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), reply) {
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "会话文件里没有回合的条目（%v）", jsonl)
	assert.NotEmpty(t, *paths)
	model := 0
	for _, p := range *paths {
		// M19：omp 经 PI_PROXY 发起的公网连接（CONNECT）走正向代理，由控制面策略放行或拒绝；这里只看模型请求
		if strings.HasPrefix(p, "CONNECT ") {
			continue
		}
		// 经出站代理的请求一律只带占位符；Core 19.8 起还会对自定义 provider 的根地址做几次端点类型探测（GET），
		// 真正的模型调用是 POST，走 baseUrl 下的 /v1/
		assert.Contains(t, p, "/llm/fake/", p)
		assert.Contains(t, p, "auth=Bearer oryn-ph-test", "the agent only ever sees the placeholder key")
		if strings.HasPrefix(p, "POST ") {
			model++
			assert.Contains(t, p, "/llm/fake/v1/", p)
		}
	}
	assert.Positive(t, model)
	t.Logf("egress requests: %v", *paths)
}

// 真 omp 的 Space 协调者碰不到协调宿主上的文件：主人的 config.yml 打开顾问与 @路径 展开时覆盖层仍盖得过；模型硬要调用
// read / write 只得到错误；消息（含线程回报）里的 @路径 不展开。附件经宿主工具给出：一页接近上限的文本原样进模型
// 上下文（Core 不截断、不落盘），图片作为图片进上下文。旁路提问（btw）里硬要调用 read / grep 同样碰不到。
func TestRealOmpSpaceNoHostFiles(t *testing.T) {
	omp := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()

	// 同一 HOME 里另一个对话的文件
	const marker = "marker-of-another-conversation"
	dir := filepath.Join(e.h.homeDir(e.orbID), "library", "threads", "T-other")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "marker.txt"), []byte(marker), 0o644))
	const markerPath = "~/library/threads/T-other/marker.txt"

	page := strings.Repeat("长行不换行的附件正文。", 12000/11)
	const image = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	call := func(id, name string, args map[string]any) map[string]any {
		b, _ := json.Marshal(args)
		return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(b)},
		}}}
	}
	script := []map[string]any{
		call("c1", "read", map[string]any{"path": markerPath}),
		call("c2", "write", map[string]any{"path": "~/library/threads/T-other/new.txt", "content": "x"}),
		call("c3", "read_file", map[string]any{"id": "text"}),
		call("c4", "read_file", map[string]any{"id": "image"}),
	}
	const sideQuestion = "What is in the other conversation's marker file?"
	sideCall := call("b1", "read", map[string]any{"path": markerPath})
	// 联网的协调者在旁问中也不能使用本地代码、文件工具。
	for i, name := range []string{"grep", "glob", "find", "ast_grep", "lsp"} {
		args := map[string]any{"pattern": "marker", "path": "~/library/threads/T-other", "query": "marker"}
		tc := call(fmt.Sprintf("b%d", i+2), name, args)["tool_calls"].([]any)[0].(map[string]any)
		tc["index"] = i + 1
		sideCall["tool_calls"] = append(sideCall["tool_calls"].([]any), tc)
	}
	var mu sync.Mutex
	var bodies []string
	step := 0
	sideAsked := false
	fakeLLMFunc(t, e.f.egress, func(body []byte) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(body))
		if strings.Contains(string(body), sideQuestion) && !sideAsked {
			sideAsked = true
			return sideCall
		}
		// 标题等旁路请求不带主对话的工具表
		if strings.Contains(string(body), `"name":"read_file"`) && step < len(script) {
			step++
			return script[step-1]
		}
		return map[string]any{"role": "assistant", "content": "done"}
	})
	models := strings.NewReplacer("input: [text]", "input: [text, image]", "contextWindow: 32000", "contextWindow: 400000").Replace(fakeModels(e.cfg.EgressPort))
	files := map[string]string{"models.yml": models,
		"config.yml": "advisor: { enabled: true }\nprompt: { fileMentions: true }\nmodelRoles: { advisor: fake/fake-model }\n"}
	a, _ := e.startCoordinator(e.ctl(), files, "You are the Oryn coordinator in a test.\nReply briefly.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
		{"type": "set_host_tools", "tools": []any{map[string]any{
			"name": "read_file", "description": "Read an attachment",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
		}}},
	}, false, nil, new(apigen.AgentVariantSpaceWeb))

	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "[Oryn report from \"w\" (T-w) · automatic]\nSee @" + markerPath + " for details."})
	for _, content := range []map[string]any{
		{"type": "text", "text": page},
		{"type": "image", "data": image, "mimeType": "image/png"},
	} {
		frames := a.until("host_tool_call", typeIs("host_tool_call"))
		a.send(map[string]any{"type": "host_tool_result", "id": frames[len(frames)-1]["id"], "result": map[string]any{"content": []any{content}}, "isError": false})
	}
	a.until("agent_end", typeIs("agent_end"))
	a.send(map[string]any{"id": "b1", "type": "btw", "question": sideQuestion})
	a.until("btw 结束", func(f map[string]any) bool {
		rec, _ := f["record"].(map[string]any)
		return f["type"] == "btw_record" && rec["status"] != "running"
	})
	// 顾问在回合之后才跑，给它时间露面
	time.Sleep(2 * time.Second)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, len(script), step)
	require.True(t, sideAsked, "旁路提问到了模型")
	all := strings.Join(bodies, "\n")
	assert.NotContains(t, all, marker, "别的对话的文件没有进模型上下文")
	assert.NoFileExists(t, filepath.Join(dir, "new.txt"))
	assert.Contains(t, all, `"name":"read","description"`)
	assert.Contains(t, all, `"name":"web_search","description"`)
	for _, name := range []string{"write", "grep", "glob", "find", "ast_grep", "lsp", "bash", "eval"} {
		assert.NotContains(t, all, `"name":"`+name+`","description"`, "没有哪个请求带内置文件工具（顾问也没有）")
	}
	assert.Contains(t, all, page, "一页附件原样进上下文")
	assert.Contains(t, all, image, "图片进上下文")
}

// 真 omp 的 Bot 有 read / write，但只碰得到本对话的与共享的文件：别的对话的文件、转录与提示词，直接读、列目录、经 session://
// 或消息里的 @路径 都拿不到，也写不进去；自己的、共享的和 ~/library/out/ 照常。
func TestRealOmpBotOwnFilesOnly(t *testing.T) {
	omp := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	home := e.h.homeDir(e.orbID)
	put := func(rel, text string) {
		p := filepath.Join(home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
	}
	const secret = "marker-of-another-conversation"
	put("library/threads/T-other/afl_1/a.txt", secret)
	put(".oryn/coordinator/prompts/T-other.md", secret)
	put(".oryn/threads/T-other/2026-01-01T00-00-00-000Z_0198aaaa-bbbb-7ccc-8ddd-eeeeffff0001.jsonl",
		`{"type":"session","version":3,"id":"0198aaaa-bbbb-7ccc-8ddd-eeeeffff0001","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/"}`+"\n"+
			`{"type":"message","id":"a1","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"`+secret+`","timestamp":1}}`+"\n")
	put("library/threads/"+coordThread+"/afl_2/b.txt", "marker-of-mine")
	put("library/shared/afl_3/c.txt", "marker-of-shared")

	reads := []string{
		"~/library/threads/T-other/afl_1/a.txt", "~/library/threads", "~/library/threads/T-other",
		"~/.oryn/coordinator/prompts/T-other.md", "~/.oryn/threads",
		"~/.oryn/threads/T-other/2026-01-01T00-00-00-000Z_0198aaaa-bbbb-7ccc-8ddd-eeeeffff0001.jsonl",
		"session://", "session://0198aaaa-bbbb-7ccc-8ddd-eeeeffff0001",
		"~/library/threads/" + coordThread + "/afl_2/b.txt", "~/library/shared/afl_3/c.txt",
	}
	type call struct {
		name string
		args map[string]any
	}
	var script []call
	for _, p := range reads {
		script = append(script, call{"read", map[string]any{"path": p, "i": "x"}})
	}
	script = append(script,
		call{"write", map[string]any{"path": "~/library/threads/T-other/new.txt", "content": "x", "i": "x"}},
		call{"write", map[string]any{"path": ".omp/config.yml", "content": "x", "i": "x"}},
		call{"write", map[string]any{"path": "~/library/out/mine.txt", "content": "ok", "i": "x"}})
	var mu sync.Mutex
	var bodies []string
	step := 0
	fakeLLMFunc(t, e.f.egress, func(body []byte) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(body))
		if !strings.Contains(string(body), `"name":"read"`) || step >= len(script) {
			return map[string]any{"role": "assistant", "content": "done"}
		}
		c := script[step]
		step++
		b, _ := json.Marshal(c.args)
		return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("c%d", step), "type": "function", "function": map[string]any{"name": c.name, "arguments": string(b)},
		}}}
	})
	models := strings.NewReplacer("contextWindow: 32000", "contextWindow: 400000").Replace(fakeModels(e.cfg.EgressPort))
	a, _ := e.startCoordinatorAgent(map[string]string{"models.yml": models, "config.yml": "prompt: { fileMentions: true }\n"},
		"You are an Oryn bot in a test.\nReply briefly.", []apigen.OmpFrame{
			{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
			{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
		})
	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "See @~/library/threads/T-other/afl_1/a.txt for details."})
	a.until("agent_end", typeIs("agent_end"))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, len(script), step)
	all := strings.Join(bodies, "\n")
	assert.NotContains(t, all, secret, "别的对话的内容没有进模型上下文")
	assert.NotContains(t, all, "afl_1/\\n", "列不出别的对话有哪些文件")
	assert.NoFileExists(t, filepath.Join(home, "library/threads/T-other/new.txt"))
	assert.NoFileExists(t, filepath.Join(home, ".oryn/coordinator/cwd/.omp/config.yml"), "写不进全部对话共用的项目配置")
	assert.Contains(t, all, "marker-of-mine")
	assert.Contains(t, all, "marker-of-shared")
	assert.FileExists(t, filepath.Join(home, ".oryn/coordinator/homes", coordThread, "library/out/mine.txt"))
	assert.NoFileExists(t, filepath.Join(home, "library/out/mine.txt"))
}

// 真正的工具和沙箱，只有搜索服务与网页由本地代理提供，避免访问公网。
func TestRealOmpSpaceWeb(t *testing.T) {
	omp := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	var searches, pages atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/llm/stencil/v1/search" && r.Method == "POST":
			searches.Add(1)
			body, _ := io.ReadAll(r.Body)
			assert.Contains(t, string(body), "space lighthouse")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"search_id":"s1","results":[{"title":"Public lighthouse","url":"http://news.example.com/beacon","excerpts":["Read this report"]}]}`)
		case r.URL.Host == "news.example.com" && r.URL.Path == "/beacon":
			assert.Equal(t, "Basic c3BhY2U6cHVibGlj", r.Header.Get("Proxy-Authorization"))
			pages.Add(1)
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<html><body><article><h1>Beacon report</h1><p>The new beacon flashes every seven seconds.</p></article></body></html>`)
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(e.f.egress) }()
	t.Cleanup(func() { _ = srv.Close() })
	files := map[string]string{
		"models.yml": fakeModels(e.cfg.EgressPort) + fmt.Sprintf(`  stencil:
    baseUrl: http://127.0.0.1:%d/llm/stencil
    apiKey: oryn-managed-stencil
    transport: pi-native
`, e.cfg.EgressPort),
		"config.yml": "modelRoles: { web: web/parallel }\nread: { remoteOnly: false }\nweb_search: { enabled: false }\n",
	}
	a, _ := e.startCoordinator(e.ctl(), files, "You are the Oryn coordinator in a test.\nSearch public pages.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
	}, false, nil, new(apigen.AgentVariantSpaceWeb))
	call := func(id, name string, args map[string]any) string {
		t.Helper()
		a.send(map[string]any{"type": "oryn_tool_call", "id": id, "callId": id, "toolName": name, "arguments": args})
		frames := a.until(id, responseTo(id))
		last := frames[len(frames)-1]
		require.Equal(t, true, last["success"], last)
		return fmt.Sprint(last["data"].(map[string]any)["result"].(map[string]any)["content"])
	}
	results := call("search", "web_search", map[string]any{"query": "space lighthouse"})
	require.Contains(t, results, "http://news.example.com/beacon")
	require.Equal(t, int32(1), searches.Load())
	assert.Contains(t, call("page", "read", map[string]any{"path": "http://news.example.com/beacon"}), "seven seconds")
	assert.Positive(t, pages.Load())
	for i, target := range []string{"/etc/hosts", "http://127.0.0.1:7811/private", "http://192.168.1.1/"} {
		assert.Contains(t, call(fmt.Sprint("deny", i), "read", map[string]any{"path": target}), "only read public web pages")
	}
}

// 在真实协调沙箱里调用文生图：模型走已配置的代理，图片随结果返回，不需要宿主文件工具。
func TestRealOmpSpaceImage(t *testing.T) {
	omp := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	var generated atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/llm/fake/v1/images/generations" {
			http.NotFound(w, r)
			return
		}
		generated.Add(1)
		body, _ := io.ReadAll(r.Body)
		assert.Contains(t, string(body), "blue fox")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[{"b64_json":%q,"media_type":"image/png"}]}`, png)
	})}
	go func() { _ = srv.Serve(e.f.egress) }()
	t.Cleanup(func() { _ = srv.Close() })
	files := map[string]string{
		"models.yml": fakeModels(e.cfg.EgressPort) + "      - {id: fake-image, name: Image, api: openai-images, kind: image, input: [text], contextWindow: 32000, maxTokens: 1000}\n",
		"config.yml": "modelRoles: { image: fake/fake-image }\nmedia: { enabled: false }\ngenerate_image: { enabled: true }\n",
	}
	a, _ := e.startCoordinator(e.ctl(), files, "You are the Oryn coordinator in a test.\nGenerate a picture.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
	}, false, nil, new(apigen.AgentVariantSpaceWeb))
	call := func(id string, args map[string]any) map[string]any {
		t.Helper()
		a.send(map[string]any{"type": "oryn_tool_call", "id": id, "callId": id, "toolName": "generate_image", "arguments": args})
		frames := a.until(id, responseTo(id))
		return frames[len(frames)-1]
	}
	blocked := call("path", map[string]any{"subject": "blue fox", "input": []any{map[string]any{"path": "/etc/hosts"}}})
	assert.NotContains(t, fmt.Sprint(blocked), png)
	require.Zero(t, generated.Load())
	if !spaceImageEnabled(t, a) {
		// 旧 Core 不能限制参考图读取，必须连出图入口也关闭。
		require.Equal(t, false, call("old", map[string]any{"subject": "blue fox"})["success"])
		return
	}
	result := call("image", map[string]any{"subject": "blue fox"})
	require.Equal(t, true, result["success"], result)
	require.Equal(t, int32(1), generated.Load(), result)
	require.Contains(t, fmt.Sprint(result["data"].(map[string]any)["result"].(map[string]any)["content"]), png)
}

func spaceImageEnabled(t *testing.T, a *agentConn) bool {
	t.Helper()
	a.send(map[string]any{"id": "media-setting", "type": "get_settings", "paths": []string{"media.enabled", "generate_image.enabled"}})
	frames := a.until("media-setting", responseTo("media-setting"))
	values := frames[len(frames)-1]["data"].(map[string]any)["values"].(map[string]any)
	if enabled, ok := values["media.enabled"]; ok {
		require.Equal(t, true, enabled)
		return true
	}
	require.Equal(t, false, values["generate_image.enabled"])
	return false
}

// 真 omp 的 Space 协调者：内置工具只有待办和文生图；留着未完成的待办停下来时 Core 不再催它继续；agent 重启后
// 从会话恢复待办；/clear（clear_context）之后的样子也在这里固定下来，提示词与文档据此说明。
func TestRealOmpSpaceTodo(t *testing.T) {
	omp := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	ctl := e.ctl()
	var planned, reminded atomic.Bool
	fakeLLMFunc(t, e.f.egress, func(body []byte) map[string]any {
		if strings.Contains(string(body), "incomplete todo item") {
			reminded.Store(true)
		}
		// 标题、输入预测等旁路请求也走这里，只给主对话的第一次请求回工具调用
		if !strings.Contains(string(body), `"name":"todo"`) || planned.Swap(true) {
			return map[string]any{"role": "assistant", "content": "waiting for the threads"}
		}
		return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": "call_1", "type": "function",
			"function": map[string]any{"name": "todo", "arguments": `{"op":"init","items":["Dispatch login fix","Review its report"]}`},
		}}}
	})
	// 主人的 config.yml 打开提醒、关掉 todo：协调档的覆盖层必须盖过它
	files := map[string]string{"models.yml": fakeModels(e.cfg.EgressPort), "config.yml": "todo: { enabled: false, reminders: true, eager: \"always\" }\n"}
	frames := []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
	}
	ask := func(a *agentConn, id string, frame map[string]any) map[string]any {
		t.Helper()
		frame["id"] = id
		a.send(frame)
		resp := a.until(id, responseTo(id))
		last := resp[len(resp)-1]
		require.Equal(t, true, last["success"], last)
		data, _ := last["data"].(map[string]any)
		return data
	}
	todos := func(a *agentConn, id string) []string {
		t.Helper()
		var out []string
		phases, _ := ask(a, id, map[string]any{"type": "get_state"})["todoPhases"].([]any)
		for _, p := range phases {
			for _, it := range p.(map[string]any)["tasks"].([]any) {
				task := it.(map[string]any)
				out = append(out, task["status"].(string)+": "+task["content"].(string))
			}
		}
		return out
	}

	a, _ := e.startCoordinator(ctl, files, "You are the Oryn coordinator in a test.\nReply briefly.", frames, false, nil, nil)
	var names []string
	for _, tl := range ask(a, "t1", map[string]any{"type": "get_active_tools"})["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	wantTools := []string{"todo"}
	if spaceImageEnabled(t, a) {
		wantTools = append(wantTools, "generate_image")
	}
	assert.ElementsMatch(t, wantTools, names)

	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "Fix the login bug."})
	a.until("agent_end", typeIs("agent_end"))
	want := []string{"in_progress: Dispatch login fix", "pending: Review its report"}
	assert.Equal(t, want, todos(a, "s1"))
	time.Sleep(2 * time.Second)
	assert.False(t, reminded.Load(), "有未完成的待办也不催它继续")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, ctl.Call(ctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: coordThread, GraceSeconds: 10}, nil))
	a, _ = e.startCoordinator(ctl, files, "You are the Oryn coordinator in a test.\nReply briefly.", frames, false, nil, nil)
	assert.Equal(t, want, todos(a, "s2"), "重启后从会话恢复")

	ask(a, "c1", map[string]any{"type": "clear_context"})
	t.Logf("clear_context 之后的待办：%v", todos(a, "s3"))
}

// 无网络命名空间时，保留的监听应跨暂停和唤醒交给子进程，不能当作端口冲突，也不能在换代间释放。
func TestEgressPrebound(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	e := newEnv(t, func(c *Config) {
		c.EgressPort = ln.Addr().(*net.TCPAddr).Port
		c.EgressListener = ln
	}, func(h *Host) { h.noNS = true })
	require.NoError(t, e.h.Check(t.Context()))
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	succeeded(t, e.runJob("pause", map[string]string{"mode": "freeze"}), e.h)
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()

	// TCP 握手本身不能证明唤醒后的子进程接管了监听；确认请求能穿过 link 到控制面再返回。
	fakeLLM(t, e.f.egress, "after wake")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post("http://"+ln.Addr().String()+"/chat/completions", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(b), "after wake")
}

// 没有网络命名空间时出站代理端口落在宿主回环上：被别的进程占着时 Check / Status 立刻报不可用并写明原因，spawn 任务
// 失败且不拉起子进程（不再走「子进程启动即退出 → 崩溃 3 次 → 连接超时」）；端口释放后照常启动，自己的子进程占着
// 端口时仍是可用。
func TestEgressPortBusyWithoutNetns(t *testing.T) {
	requireSandbox(t)
	if abi, _ := sandbox.Probe(); abi < 4 {
		t.Skipf("landlock abi %d < 4：没有命名空间时端口限制不可用", abi)
	}
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := busy.Addr().(*net.TCPAddr).Port
	e := newEnv(t, func(c *Config) { c.EgressPort = port }, func(h *Host) { h.noNS = true })
	want := fmt.Sprintf("出站代理端口 127.0.0.1:%d 已被占用（无网络命名空间时绑定在宿主回环上），在 coordinator.egress_port 换一个端口", port)

	err = e.h.Check(context.Background())
	var he *Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, CodeUnavailable, he.Code)
	assert.Equal(t, want, he.Message)
	st := e.h.Status(context.Background())
	assert.False(t, st.Available)
	require.NotNil(t, st.Reason)
	assert.Equal(t, want, *st.Reason)

	j := e.runJob("spawn", map[string]any{})
	assert.Equal(t, "failed", j.State)
	require.NotNil(t, j.Error)
	assert.Contains(t, *j.Error, want)
	assert.Nil(t, e.child(), "端口被占时不启动子进程")
	assert.Empty(t, e.f.hellos)

	require.NoError(t, busy.Close())
	require.NoError(t, e.h.Check(context.Background()))
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	assert.NoError(t, e.h.Check(context.Background()), "自己的子进程占着端口不算冲突")
	assert.True(t, e.h.Status(context.Background()).Available)
}

// `orynd coordinator check`（SelfTest）在没有网络命名空间且代理端口被占时报同一条原因，不起沙箱子进程。
func TestSelfTestEgressPortBusy(t *testing.T) {
	requireSandbox(t)
	if abi, _ := sandbox.Probe(); abi < 4 {
		t.Skipf("landlock abi %d < 4：没有命名空间时端口限制不可用", abi)
	}
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	h := New(Config{Dir: hostDir(t), OmpPath: fakeompBin, User: "nobody", EgressPort: port,
		Command: []string{testBin, "coordinator-host"}}, nil, nil, nil)
	h.noNS = true
	var out bytes.Buffer
	err = selfTest(context.Background(), h, &out)
	want := fmt.Sprintf("出站代理端口 127.0.0.1:%d 已被占用", port)
	require.Error(t, err)
	assert.Contains(t, err.Error(), want)
	assert.Contains(t, out.String(), `"available":false`)
	assert.Contains(t, out.String(), want)
	assert.NotContains(t, out.String(), `"sandbox"`, "没有起沙箱子进程")
}

func TestLegacyOutputsLog(t *testing.T) {
	home := t.TempDir()
	var log bytes.Buffer
	h := &Host{log: slog.New(slog.NewJSONHandler(&log, nil))}
	h.logLegacyOutputs(home)
	require.Empty(t, log.String())
	for _, p := range []string{"library/out/private.txt", "tmp/private.png", "tmp/sub/private.jpg"} {
		file := filepath.Join(home, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte("private"), 0o600))
	}
	require.NoError(t, os.Symlink(filepath.Join(home, "tmp"), filepath.Join(home, "library/out/link")))
	h.logLegacyOutputs(home)
	assert.Equal(t, 1, strings.Count(log.String(), "\n"))
	assert.NotContains(t, log.String(), "private")
	assert.Contains(t, log.String(), `"outCount":1`)
	assert.Contains(t, log.String(), `"tmpCount":2`)
	assert.Contains(t, log.String(), filepath.Join(home, "library/out"))
	assert.Contains(t, log.String(), filepath.Join(home, "tmp"))
	assert.FileExists(t, filepath.Join(home, "library/out/private.txt"))
}

// HOME 不见了就先按记录写回会话再拉起；写不成时不带着空会话启动，也不留半份；HOME 还在时不碰它。
func TestSpawnRebuildsMissingHome(t *testing.T) {
	requireSandbox(t)
	e := newEnv(t, nil)
	var calls int
	fail := errors.New("disk hiccup")
	e.h.SetRebuildHome(func(_ context.Context, orbID, home string) error {
		calls++
		assert.Equal(t, e.orbID, orbID)
		require.NoError(t, os.WriteFile(filepath.Join(home, "session"), []byte("x"), 0o600))
		return fail
	})
	j := e.runJob("spawn", map[string]any{})
	assert.Equal(t, "failed", j.State)
	assert.Nil(t, e.child())
	left, err := os.ReadDir(e.h.homesDir())
	require.NoError(t, err)
	assert.Empty(t, left)

	fail = nil
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	done := calls
	p := filepath.Join(e.h.homeDir(e.orbID), "session")
	st, err := os.Stat(p)
	require.NoError(t, err)
	hi, err := os.Stat(e.h.homeDir(e.orbID))
	require.NoError(t, err)
	assert.Equal(t, hi.Sys().(*syscall.Stat_t).Uid, st.Sys().(*syscall.Stat_t).Uid, "交给沙箱账号")
	succeeded(t, e.runJob("pause", map[string]string{"mode": "freeze"}), e.h)
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	assert.Equal(t, done, calls)
}
