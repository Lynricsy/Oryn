package library

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbdrt"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

const hostOrb = "orb-coord"

// testHost 扮演控制面的 orbs.Service：一条经 net.Pipe 的 link，对端是真实的协调宿主运行时（orbdrt，协调宿主模式）。
type testHost struct {
	sess *link.Session
	ctl  *link.Ctl

	mu      sync.Mutex
	feats   []string
	streams map[string]orbs.StreamFunc

	onOpen   func(path string) // 即将把这个文件写到宿主
	failOpen string            // 这个文件第一次写失败
}

func (h *testHost) Ctl(string) (*link.Ctl, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ctl, h.ctl != nil
}

func (h *testHost) HasFeature(_, feature string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.feats, feature)
}

func (h *testHost) OpenStream(ctx context.Context, _, _ string, hd link.StreamHeader) (*link.Stream, error) {
	h.mu.Lock()
	sess, onOpen, fail := h.sess, h.onOpen, h.failOpen == hd.Path
	if fail {
		h.failOpen = ""
	}
	h.mu.Unlock()
	if onOpen != nil {
		onOpen(hd.Path)
	}
	if fail {
		return nil, errors.New("host refused")
	}
	return sess.Open(ctx, hd)
}

func (h *testHost) HandleStream(t string, fn orbs.StreamFunc) {
	h.mu.Lock()
	h.streams[t] = fn
	h.mu.Unlock()
}

// startHost 起一个协调宿主运行时并等它 hello；返回假控制面一侧与宿主的 $HOME。
func startHost(t *testing.T) (*testHost, string) {
	t.Helper()
	home := t.TempDir()
	h := &testHost{streams: map[string]orbs.StreamFunc{}}
	a, b := net.Pipe()
	ready := make(chan struct{})
	hello := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		sess, err := link.NewConnSession(b, false)
		if err != nil {
			return
		}
		st, err := sess.AcceptStream(ctx)
		if err != nil {
			return
		}
		ctl := link.NewCtl(st, link.CtlHandlers{OnNotify: func(_ context.Context, method string, params json.RawMessage) {
			if method != string(apigen.MethodHello) {
				return
			}
			var p apigen.LinkCtlHelloParams
			_ = json.Unmarshal(params, &p)
			h.mu.Lock()
			h.feats = p.Features
			h.mu.Unlock()
			close(hello)
		}})
		h.mu.Lock()
		h.sess, h.ctl = sess, ctl
		h.mu.Unlock()
		go func() {
			select {
			case <-hello:
				close(ready)
			case <-ctx.Done():
			}
		}()
		for {
			st, err := sess.AcceptStream(ctx)
			if err != nil {
				return
			}
			h.mu.Lock()
			fn := h.streams[st.Header.T]
			h.mu.Unlock()
			if fn == nil {
				_ = st.Close()
				continue
			}
			go func() {
				defer st.Close()
				fn(ctx, hostOrb, st.Header, st)
			}()
		}
	}()
	dialed := false
	bin, err := threadstest.BuildFakeOmp(t.TempDir())
	require.NoError(t, err)
	rt, err := orbdrt.New(orbdrt.Config{
		Coordinator: true, OrbID: hostOrb, Home: home, AgentBin: bin, EgressAddr: "127.0.0.1:0", Version: "test",
		Connect: func(context.Context) (*link.Session, error) {
			if dialed {
				return nil, orbdrt.ErrNoRedial
			}
			dialed = true
			return link.NewConnSession(a, true)
		},
	})
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rt.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		h.mu.Lock()
		sess := h.sess
		h.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
		_ = a.Close()
		<-done
	})
	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		t.Fatal("coordinator host did not say hello")
	}
	return h, home
}

// hostFiles 列出宿主 ~/library/{shared,threads} 下的全部文件（相对 $HOME，`~/` 形式）→ 内容。
func hostFiles(t *testing.T, home string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, top := range []string{"shared", "threads"} {
		err := filepath.WalkDir(filepath.Join(home, "library", top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(home, p)
			b, rerr := os.ReadFile(p)
			require.NoError(t, rerr)
			out["~/"+filepath.ToSlash(rel)] = string(b)
			return nil
		})
		require.NoError(t, err)
	}
	return out
}

func registerCoordinator(t *testing.T, st *store.Store) {
	t.Helper()
	_, err := st.DB.Exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('local', 'local', 'h', 1)`)
	require.NoError(t, err)
	require.NoError(t, st.Q.CreateOrb(t.Context(), db.CreateOrbParams{ID: hostOrb, Coordinator: true, Type: "host", State: "ready", CreatedAt: 1, ProviderID: "local"}))
}

// 收回文件不能排在大文件传输后面；中止旧清单后，下一轮按最新范围清理。
func TestRevokeInterruptsOldSync(t *testing.T) {
	for _, action := range []string{"撤销共享", "删除", "打码"} {
		t.Run(action, func(t *testing.T) {
			s, st, _, _ := newSvc(t)
			registerCoordinator(t, st)
			mkThread(t, st, "T-1")
			host, home := startHost(t)
			y := NewSyncer(s, host)
			f, err := s.Put(t.Context(), PutParams{Name: "a", ThreadID: "T-1", Scope: ScopeShared, Source: SourceAssistant, R: strings.NewReader("a")})
			require.NoError(t, err)
			require.NoError(t, y.Sync(t.Context(), hostOrb))
			started := make(chan struct{})
			var interrupted atomic.Bool
			syncOnce := y.runSync
			y.runSync = func(ctx context.Context, orb string) error {
				select {
				case <-started:
					return syncOnce(ctx, orb)
				default:
					close(started)
				}
				select {
				case <-ctx.Done():
					interrupted.Store(true)
					return ctx.Err()
				case <-time.After(3 * time.Second):
					return errors.New("旧清单没有中止")
				}
			}
			done := make(chan error, 1)
			go func() { done <- y.Sync(t.Context(), hostOrb) }()
			<-started
			switch action {
			case "撤销共享":
				require.NoError(t, s.SetScope(t.Context(), f.ID, ScopeConversation))
			case "删除":
				require.NoError(t, s.Delete(t.Context(), f.ID))
			case "打码":
				o, err := threadstest.NewOrbs(st, "", t.TempDir())
				require.NoError(t, err)
				t.Cleanup(o.Close)
				th := threads.New(threads.Config{}, st, o)
				t.Cleanup(th.Close)
				th.SetLibrary(ThreadFiles{S: s, Sync: y})
				_, err = th.SetWithheld(t.Context(), "T-1", threads.WithheldInput{
					Device: "test", Refs: []string{f.ID}, Marks: []string{"m1"},
				})
				require.NoError(t, err)
			}
			// 打码会主动再同步一轮，等待方也可能已拿到下一轮的成功结果。
			if err := <-done; err != nil {
				require.ErrorIs(t, err, context.Canceled)
			}
			require.True(t, interrupted.Load(), "旧清单没有中止")
			require.NoError(t, y.Sync(t.Context(), hostOrb))
			assert.NotContains(t, hostFiles(t, home), SandboxPath(f))
		})
	}
}

// 文件行仍在但磁盘字节丢失不能算同步成功。相同错误的多轮尝试只报一次，恢复后再失败要重新报。
func TestSyncFailureTransitions(t *testing.T) {
	ctx := t.Context()
	s, st, _, _ := newSvc(t)
	mkThread(t, st, "T-1")
	host, home := startHost(t)
	y := NewSyncer(s, host)
	f, err := s.Put(ctx, PutParams{Name: "a", ThreadID: "T-1", Source: SourceAssistant, R: strings.NewReader("a")})
	require.NoError(t, err)
	logs, err := os.CreateTemp(t.TempDir(), "log")
	require.NoError(t, err)
	t.Cleanup(func() { logs.Close() })
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	require.NoError(t, os.Remove(s.path(f.ID)))
	for _, orb := range []string{hostOrb, hostOrb, "other", hostOrb} {
		require.ErrorIs(t, y.Sync(ctx, orb), ErrNotFound)
	}
	require.NoError(t, os.WriteFile(s.path(f.ID), []byte("a"), 0600))
	host.failOpen = SandboxPath(f)
	require.ErrorContains(t, y.Sync(ctx, hostOrb), "host refused")
	require.NoError(t, y.Sync(ctx, hostOrb))
	require.NoError(t, y.Sync(ctx, hostOrb))
	require.Equal(t, "a", hostFiles(t, home)[SandboxPath(f)])
	require.NoError(t, os.Remove(filepath.Join(home, strings.TrimPrefix(SandboxPath(f), "~/"))))
	require.NoError(t, os.Remove(s.path(f.ID)))
	require.ErrorIs(t, y.Sync(ctx, hostOrb), ErrNotFound)

	b, err := os.ReadFile(logs.Name())
	require.NoError(t, err)
	events := map[string][]string{}
	for line := range strings.Lines(string(b)) {
		var record struct{ Orb, Level string }
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		events[record.Orb] = append(events[record.Orb], record.Level)
	}
	assert.Equal(t, []string{"WARN", "WARN", "INFO", "WARN"}, events[hostOrb], "%s", b)
	assert.Equal(t, []string{"WARN"}, events["other"])
}

// 控制面重启时没有新文件事件。首轮推送失败后仍须补齐；撤销共享时清理失败也应自动重试。
func TestSyncRestartsAndRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s, st, _, _ := newSvc(t)
	mkThread(t, st, "T-1")
	registerCoordinator(t, st)
	f, err := s.Put(ctx, PutParams{Name: "notes.txt", ThreadID: "T-1", Scope: ScopeShared, Source: SourceAssistant, R: strings.NewReader("saved")})
	require.NoError(t, err)
	host, home := startHost(t)
	y := NewSyncer(s, host)
	shared := SandboxPath(f)
	local := func(p string) string { return filepath.Join(home, strings.TrimPrefix(p, "~/")) }
	host.failOpen = shared
	var failScan atomic.Bool
	syncOnce := y.runSync
	y.runSync = func(ctx context.Context, orb string) error {
		if failScan.Swap(false) {
			return errors.New("failed before pruning")
		}
		return syncOnce(ctx, orb)
	}
	done := make(chan struct{})
	go func() { defer close(done); y.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	ready := func(p string) bool {
		data, err := os.ReadFile(local(p))
		return err == nil && string(data) == "saved"
	}
	require.Eventually(t, func() bool { return ready(shared) }, 5*time.Second, 10*time.Millisecond, "没有新事件也要重试")
	failScan.Store(true)
	require.NoError(t, s.SetScope(ctx, f.ID, ScopeConversation))
	f.Scope = ScopeConversation
	require.Eventually(t, func() bool {
		_, err := os.Stat(local(shared))
		return errors.Is(err, fs.ErrNotExist) && ready(SandboxPath(f))
	}, 5*time.Second, 10*time.Millisecond, "改回私有后清掉旧共享副本")
}

// M13 4.3：同步之后协调宿主 ~/library 与清单（共享文件 + 属于某个对话的文件）一致；删掉库文件、改 scope 之后再同步，
// 宿主上随之清理 / 换位置。
func TestSyncIntoCoordinatorHost(t *testing.T) {
	ctx := context.Background()
	s, st, _, _ := newSvc(t)
	mkThread(t, st, "T-1")
	mkThread(t, st, "T-2")
	host, home := startHost(t)
	y := NewSyncer(s, host)

	conv, err := s.Put(ctx, PutParams{Name: "notes.md", ThreadID: "T-1", Source: SourceAssistant, R: strings.NewReader("# notes\n")})
	require.NoError(t, err)
	shared, err := s.Put(ctx, PutParams{Name: "data.csv", Scope: ScopeShared, Source: SourceOrb, SourceThreadID: "T-2", R: strings.NewReader("a,b\n1,2\n")})
	require.NoError(t, err)
	pending, err := s.Upload(ctx, "draft.txt", "T-2", strings.NewReader("draft"))
	require.NoError(t, err)
	_, err = s.Upload(ctx, "orphan.txt", "", strings.NewReader("no conversation yet"))
	require.NoError(t, err)

	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Equal(t, map[string]string{
		SandboxPath(conv):   "# notes\n",
		SandboxPath(shared): "a,b\n1,2\n",
	}, hostFiles(t, home), "有对话归属但尚未发送的上传也不同步")
	require.NoError(t, s.Bind(ctx, "T-2", []string{pending.ID}))
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Equal(t, "draft", hostFiles(t, home)[SandboxPath(pending)], "随消息发出后同步")

	require.NoError(t, s.Delete(ctx, conv.ID))
	require.NoError(t, s.SetScope(ctx, pending.ID, ScopeShared))
	pending.Scope = ScopeShared
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Equal(t, map[string]string{
		SandboxPath(shared):  "a,b\n1,2\n",
		SandboxPath(pending): "draft",
	}, hostFiles(t, home), "删除的文件被清理，改为共享的文件换到 shared/")
}

// M13 4.3 / 4.4：取回只服务 ~/library/out/；PutFrom 把取回的字节存进库，摘要一致。
func TestFetchFromCoordinatorHost(t *testing.T) {
	ctx := context.Background()
	s, st, _, _ := newSvc(t)
	mkThread(t, st, "T-1")
	host, home := startHost(t)
	y := NewSyncer(s, host)
	shared, err := s.Put(ctx, PutParams{Name: "data.csv", Scope: ScopeShared, Source: SourceOrb, R: strings.NewReader("secret")})
	require.NoError(t, err)
	require.NoError(t, y.Sync(ctx, hostOrb))

	for _, p := range []string{"../shared/" + shared.ID + "/data.csv", "~/library/out/../shared/" + shared.ID + "/data.csv", SandboxPath(shared)} {
		_, _, err := y.Fetch(ctx, hostOrb, "T-1", p)
		var ce *link.CtlError
		require.ErrorAs(t, err, &ce, p)
		assert.Equal(t, link.CodeInvalidParams, ce.Code, p)
	}

	out := filepath.Join(home, ".oryn", "coordinator", "homes", "T-1", "library", "out", "report.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o700))
	content := "# Q3 report\n"
	require.NoError(t, os.WriteFile(out, []byte(content), 0o644))
	f, err := y.PutFrom(ctx, hostOrb, "~/library/out/report.md", PutParams{Name: "report.md", ThreadID: "T-1", Source: SourceAssistant})
	require.NoError(t, err)
	assert.Equal(t, SourceAssistant, f.Source)
	assert.Equal(t, "T-1", f.ThreadID)
	assert.Equal(t, sum([]byte(content)), f.Sha256)
	assert.Equal(t, content, string(readAll(t, s, f.ID)))
	_, _, err = y.Fetch(ctx, hostOrb, "T-2", "~/library/out/report.md")
	require.Error(t, err, "同名路径不代表同一份文件")
	host.mu.Lock()
	host.feats = []string{"coordinator", "library"}
	host.mu.Unlock()
	_, _, err = y.Fetch(ctx, hostOrb, "T-1", "~/library/out/report.md")
	require.ErrorIs(t, err, ErrHostUnavailable, "旧宿主不认 threadId，不能请求它从共用目录取回")
}

// 宿主没有 library 特性（旧版 orbd）时同步什么也不做。
func TestSyncSkipsHostWithoutFeature(t *testing.T) {
	s, _, _, _ := newSvc(t)
	h := &testHost{streams: map[string]orbs.StreamFunc{}, feats: []string{"coordinator", "omphome-apply"}}
	y := NewSyncer(s, h)
	assert.NoError(t, y.Sync(context.Background(), hostOrb))
	assert.NotNil(t, h.streams[link.StreamLibrary], "注册了 library 流的处理器")
}

// 同一宿主同一时刻只跑一轮同步：轮次进行中到达的请求合并成下一轮；调用方超时只撤销自己的等待，不会让宿主那边叠出新的一轮。
func TestSyncCoalescesPerHost(t *testing.T) {
	s, _, _, _ := newSvc(t)
	h := &testHost{streams: map[string]orbs.StreamFunc{}, feats: []string{orbs.FeatureLibrary}}
	y := NewSyncer(s, h)
	var runs, inFlight, maxInFlight atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	y.runSync = func(ctx context.Context, _ string) error {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		if n > maxInFlight.Load() {
			maxInFlight.Store(n)
		}
		runs.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}
	ctx := context.Background()

	first := make(chan error, 1)
	go func() { first <- y.Sync(ctx, hostOrb) }()
	<-started // 第一轮在跑

	// 调用方超时：返回自己的 ctx 错误，第一轮不受影响
	tctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	assert.ErrorIs(t, y.Sync(tctx, hostOrb), context.DeadlineExceeded)
	cancel()

	// 第一轮进行中又来三个请求：合并成一轮
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Go(func() { errs <- y.Sync(ctx, hostOrb) })
	}
	require.Eventually(t, func() bool {
		y.smu.Lock()
		defer y.smu.Unlock()
		return y.hosts[hostOrb] != nil && y.hosts[hostOrb].reqGen == 5
	}, 5*time.Second, 5*time.Millisecond)
	close(release)
	require.NoError(t, <-first)
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
	assert.EqualValues(t, 2, runs.Load(), "第一轮 + 合并后的一轮")
	assert.EqualValues(t, 1, maxInFlight.Load(), "同一宿主同一时刻只有一轮")
}

// 不可发送的库文件从宿主上删掉之后才算删掉：宿主没连上时同步不报错，也不能记成已删除；主人确认之后写回去，再打码要再删。
func TestWithheldFileLeavesHost(t *testing.T) {
	ctx := context.Background()
	s, st, _, _ := newSvc(t)
	mkThread(t, st, "T-1")
	host, home := startHost(t)
	y := NewSyncer(s, host)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := st.DB.Exec(q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('local', 'local', 'h', 1)`)
	require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: hostOrb, Type: "small", State: "ready", CreatedAt: 1, ProviderID: "local"}))
	shot, err := s.Put(ctx, PutParams{Name: "shot.png", ThreadID: "T-1", Source: SourceUpload, R: strings.NewReader("shot")})
	require.NoError(t, err)
	cat, err := s.Put(ctx, PutParams{Name: "shot.png", ThreadID: "T-1", Source: SourceUpload, R: strings.NewReader("cat")})
	require.NoError(t, err)
	require.NoError(t, y.Sync(ctx, hostOrb))
	require.Len(t, hostFiles(t, home), 2)

	left := func() []string {
		refs, err := st.Q.ListWithheldOnHost(ctx, hostOrb)
		require.NoError(t, err)
		return refs
	}
	exec(`INSERT INTO withheld_attachments (scope, thread_id, ref, mark, rev, created_at, updated_at) VALUES ('T-1', 'T-1', ?, 'm1', 1, 1, 1)`, shot.ID)
	host.mu.Lock()
	ctl, feats := host.ctl, host.feats
	host.ctl, host.feats = nil, nil
	host.mu.Unlock()
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Equal(t, []string{shot.ID}, left(), "没连上，文件还在宿主上")
	require.Len(t, hostFiles(t, home), 2)

	host.mu.Lock()
	host.ctl, host.feats = ctl, feats
	host.mu.Unlock()
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Empty(t, left())
	assert.Equal(t, map[string]string{SandboxPath(cat): "cat"}, hostFiles(t, home))

	exec(`UPDATE withheld_attachments SET released = 1`)
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Len(t, hostFiles(t, home), 2, "确认之后写回去")
	exec(`UPDATE withheld_attachments SET released = 0`)
	assert.Equal(t, []string{shot.ID}, left(), "上一次的删除不能算数")
	require.NoError(t, y.Sync(ctx, hostOrb))
	assert.Equal(t, map[string]string{SandboxPath(cat): "cat"}, hostFiles(t, home))
}

// 同步读完清单、还没写到宿主时又打了码：这一轮不能把没遮的图写回去、或留在宿主上还算作已删除。别的文件、已确认的照常同步。
func TestWithheldAgainWhileSyncing(t *testing.T) {
	for _, step := range []string{"读完清单", "正在写别的文件", "正在写这一个", "另一个文件写失败"} {
		t.Run(step, func(t *testing.T) {
			ctx := context.Background()
			s, st, _, _ := newSvc(t)
			mkThread(t, st, "T-1")
			host, home := startHost(t)
			y := NewSyncer(s, host)
			exec := func(q string, args ...any) {
				_, err := st.DB.Exec(q, args...)
				assert.NoError(t, err)
			}
			exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('local', 'local', 'h', 1)`)
			require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: hostOrb, Type: "small", State: "ready", CreatedAt: 1, ProviderID: "local"}))
			put := func(name string) File {
				f, err := s.Put(ctx, PutParams{Name: name, ThreadID: "T-1", Source: SourceUpload, R: strings.NewReader(name)})
				require.NoError(t, err)
				return f
			}
			shot := put("shot.png")
			exec(`INSERT INTO withheld_attachments (scope, thread_id, ref, mark, rev, created_at, updated_at) VALUES ('T-1', 'T-1', ?, 'm1', 1, 1, 1)`, shot.ID)
			require.NoError(t, y.Sync(ctx, hostOrb))
			require.Empty(t, hostFiles(t, home))

			cat := put("cat.png")
			exec(`UPDATE withheld_attachments SET released = 1`) // 主人确认：该写回去了
			again := sync.OnceFunc(func() { exec(`UPDATE withheld_attachments SET released = 0`) })
			switch step {
			case "读完清单":
				y.afterManifest = again
			case "正在写别的文件":
				host.onOpen = func(p string) {
					if p == SandboxPath(cat) {
						again()
					}
				}
			case "正在写这一个":
				host.onOpen = func(p string) {
					if p == SandboxPath(shot) {
						again()
					}
				}
			case "另一个文件写失败":
				y.afterManifest = again
				host.failOpen = SandboxPath(cat)
			}
			_ = y.Sync(ctx, hostOrb)
			left, err := st.Q.ListWithheldOnHost(ctx, hostOrb)
			require.NoError(t, err)
			assert.Empty(t, left)
			assert.NotContains(t, hostFiles(t, home), SandboxPath(shot))
			require.NoError(t, y.Sync(ctx, hostOrb))
			assert.Equal(t, map[string]string{SandboxPath(cat): "cat.png"}, hostFiles(t, home))

			exec(`UPDATE withheld_attachments SET released = 1`)
			require.NoError(t, y.Sync(ctx, hostOrb))
			assert.Len(t, hostFiles(t, home), 2, "确认之后照常写回")
		})
	}
}
