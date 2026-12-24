package wsarchive

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbdrt"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M39 S3：归档服务的写盘、读盘、比对、释放与用量（docs/plan-m39.md 步骤 S3）。假 orbs 经 net.Pipe 的 link 连着真实的
// orbdrt 运行时（S1 的 /workspace/* 路由），归档流的是 S1 真实打出的 tar。

const (
	srcOrb = "orb-src"
	dstOrb = "orb-dst"
	// marker 只出现在源端的未跟踪文件里：落盘的密文不能含它。
	marker = "PLAINTEXT-MARKER-4f1d2c"
)

var testThreads = []string{"T-0000000000000000000000000000000a", "T-0000000000000000000000000000000b"}

// ---- 真实 orbd 与假 orbs ----

// startOrbd 起一个普通模式的 orbdrt 运行时（$HOME = home），link 经 net.Pipe 接到返回的会话（控制面一侧），等它 hello。
func startOrbd(t *testing.T, orbID, home string) *link.Session {
	t.Helper()
	a, b := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	hello := make(chan struct{})
	var once sync.Once
	sessCh := make(chan *link.Session, 1)
	go func() {
		sess, err := link.NewConnSession(b, false)
		if err != nil {
			return
		}
		sessCh <- sess
		st, err := sess.AcceptStream(ctx)
		if err != nil {
			return
		}
		link.NewCtl(st, link.CtlHandlers{OnNotify: func(_ context.Context, method string, params json.RawMessage) {
			if method != string(apigen.MethodHello) {
				return
			}
			var p apigen.LinkCtlHelloParams
			_ = json.Unmarshal(params, &p)
			for _, f := range p.Features {
				if f == orbs.FeatureWorkspaceArchive {
					once.Do(func() { close(hello) })
				}
			}
		}})
		<-ctx.Done()
	}()
	dialed := false
	rt, err := orbdrt.New(orbdrt.Config{
		URL: "http://control-plane.invalid", OrbID: orbID, Token: "oot_wsarchive_test", Home: home, AgentBin: "/bin/false",
		EgressAddr: "127.0.0.1:0", SSHAddr: "127.0.0.1:0", BrowserProxyAddr: "127.0.0.1:0", Version: "test",
		MetricsInterval: time.Hour, HomeOnly: true,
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
	var sess *link.Session
	select {
	case sess = <-sessCh:
	case <-time.After(20 * time.Second):
		t.Fatal("orbd did not connect")
	}
	t.Cleanup(func() {
		cancel()
		_ = sess.Close()
		_ = a.Close()
		<-done
	})
	select {
	case <-hello:
	case <-time.After(20 * time.Second):
		t.Fatal("orbd did not say hello with workspace-archive")
	}
	return sess
}

// fakeOrbs 实现 Orbs：请求经 link 的 fs 流发给真实 orbd。wrapExport 非 nil 时包住导出响应体（中断测试）；beforeImport
// 返回的错误代替导入的结果；afterImport 非 nil 时在导入成功之后调用。
type fakeOrbs struct {
	mu           sync.Mutex
	sess         map[string]*link.Session
	wrapExport   func(io.ReadCloser) io.ReadCloser
	wrapImport   func(io.Reader) io.Reader
	beforeImport func(orbID string) error
	afterImport  func(orbID string)
	exports      atomic.Int32
	host         func() orbs.HostDisk // nil = provider 没有上报
	opts         []orbs.ImportOptions // 各次导入的参数
}

func (f *fakeOrbs) do(ctx context.Context, orbID string, req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	sess := f.sess[orbID]
	f.mu.Unlock()
	if sess == nil {
		return nil, orbs.ErrOrbNotReady
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return sess.Open(ctx, link.StreamHeader{T: link.StreamFS})
	}}
	resp, err := tr.RoundTrip(req.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if _, err := orbs.ReadReport(b); resp.StatusCode == http.StatusConflict && err != nil && bytes.Contains(b, []byte(`"issues"`)) {
			return nil, err
		}
		var e apigen.Error
		if json.Unmarshal(b, &e) != nil || e.Code == "" {
			e = apigen.Error{Code: "failed", Message: string(b)}
		}
		return nil, orbs.ImportError(&orbs.OrbdError{Status: resp.StatusCode, Code: e.Code, Message: e.Message})
	}
	return resp, nil
}

func (f *fakeOrbs) WorkspaceExport(ctx context.Context, orbID string, threads []string) (*http.Response, error) {
	f.exports.Add(1)
	req, _ := http.NewRequest(http.MethodGet, "http://orbd/workspace/export?"+url.Values{"thread": threads}.Encode(), nil)
	resp, err := f.do(ctx, orbID, req)
	if err == nil && f.wrapExport != nil {
		resp.Body = f.wrapExport(resp.Body)
	}
	return resp, err
}

func (f *fakeOrbs) WorkspaceExportFailure(ctx context.Context, orbID string) (failure, err error) {
	req, _ := http.NewRequest(http.MethodGet, "http://orbd/workspace/export/failure", nil)
	resp, err := f.do(ctx, orbID, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode == http.StatusNotFound {
		return nil, err
	}
	return orbs.ReadFailure(b)
}

func (f *fakeOrbs) WorkspaceUnchanged(ctx context.Context, orbID string) error {
	req, _ := http.NewRequest(http.MethodPost, "http://orbd/workspace/export/check", nil)
	resp, err := f.do(ctx, orbID, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	_, err = orbs.ReadReport(b)
	return err
}

func (f *fakeOrbs) WorkspaceHostDisk(context.Context, string) (orbs.HostDisk, error) {
	if f.host == nil {
		return orbs.HostDisk{Free: -1}, nil
	}
	return f.host(), nil
}

func (f *fakeOrbs) WorkspaceImport(ctx context.Context, orbID string, opts orbs.ImportOptions, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	f.mu.Lock()
	f.opts = append(f.opts, opts)
	f.mu.Unlock()
	if f.beforeImport != nil {
		if err := f.beforeImport(orbID); err != nil {
			_, _ = io.Copy(io.Discard, body)
			return res, err
		}
	}
	if f.wrapImport != nil {
		body = f.wrapImport(body)
	}
	req, _ := http.NewRequest(http.MethodPut, "http://orbd/workspace/import?"+opts.Query(), body)
	req.ContentLength = -1
	resp, err := f.do(ctx, orbID, req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return res, err
	}
	if f.afterImport != nil {
		f.afterImport(orbID)
	}
	return res, nil
}

// ---- 夹具 ----

type env struct {
	t      *testing.T
	st     *store.Store
	box    *secrets.Box
	dir    string
	o      *fakeOrbs
	svc    *Service
	homes  map[string]string
	now    atomic.Int64
	limit  atomic.Int64
	disk   atomic.Int64  // 数据盘在留空下限之上的余量
	looks  atomic.Int64  // 数据盘被查过几次
	floor  atomic.Int64  // 留空下限
	onDisk func(n int64) // 每次查数据盘时调用（第 n 次）
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "HOME="+dir)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func writeFile(t *testing.T, p, data string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), mode))
}

// buildSource 在 home 下建一个有提交、部分暂存、未跟踪文件（含 marker）与被忽略目录的仓库，外加两个会话目录与备份目录。
func buildSource(t *testing.T, home string) {
	t.Helper()
	repo := filepath.Join(home, "workspace", "repo")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	gitRun(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n", 0o644)
	writeFile(t, filepath.Join(repo, "a.txt"), "one\ntwo\nthree\n", 0o644)
	writeFile(t, filepath.Join(repo, "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "base")
	gitRun(t, repo, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n", 0o644)
	gitRun(t, repo, "add", "a.txt")
	writeFile(t, filepath.Join(repo, "a.txt"), "one\nTWO\nTHREE\n", 0o644)
	writeFile(t, filepath.Join(repo, "u.txt"), marker+"\n", 0o644)
	writeFile(t, filepath.Join(repo, "node_modules", "x"), "ignored\n", 0o644)
	// 不可压缩的大文件：流过多个加密帧
	big := make([]byte, 1<<20)
	for i := range big {
		big[i] = byte(i*131 + i>>8)
	}
	writeFile(t, filepath.Join(repo, "big.bin"), string(big), 0o644)
	for _, id := range testThreads {
		dir := filepath.Join(home, ".oryn", "threads", id)
		writeFile(t, filepath.Join(dir, "2026-01-01T00-00-00_main.jsonl"), `{"type":"session","id":"`+id+`"}`+"\n", 0o644)
		writeFile(t, filepath.Join(dir, "2026-01-01T00-00-00_main", "task-1.jsonl"), `{"type":"subagent"}`+"\n", 0o644)
	}
	writeFile(t, filepath.Join(home, "orb-backup", "notes.txt"), "keep me\n", 0o644)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, err := store.Open(ctx, data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.LoadOrCreate(data)
	require.NoError(t, err)
	e := &env{t: t, st: st, box: box, dir: filepath.Join(data, DirName), o: &fakeOrbs{sess: map[string]*link.Session{}}, homes: map[string]string{}}
	e.now.Store(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prv_a", Name: "a", TokenHash: "hp_a", CreatedAt: 1}))
	for _, id := range []string{srcOrb, dstOrb} {
		require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{
			ID: id, ProviderID: "prv_a", Type: "default", Cpus: 2, MemoryMb: 1024, Image: "img",
			State: orbs.StateReady, StateChangedAt: 1, TokenHash: "h_" + id, CreatedAt: 1,
		}))
		home := t.TempDir()
		e.homes[id] = home
		e.o.sess[id] = startOrbd(t, id, home)
	}
	buildSource(t, e.homes[srcOrb])
	e.disk.Store(1 << 40)
	e.svc = e.newService()
	require.NoError(t, e.svc.Recover(ctx))
	return e
}

// newService 建一个新的服务实例（同一目录与库，模拟控制面重启）。
func (e *env) newService() *Service {
	e.t.Helper()
	svc, err := New(Config{
		Dir: e.dir, Box: e.box,
		Now:           func() time.Time { return time.UnixMilli(e.now.Add(1000)) },
		MaxTotalBytes: func() int64 { return e.limit.Load() },
		DiskFree: func() (int64, error) {
			if n := e.looks.Add(1); e.onDisk != nil {
				e.onDisk(n)
			}
			return e.disk.Load() + e.floor.Load(), nil
		},
		MinFree: e.floor.Load,
	}, e.st, e.o)
	require.NoError(e.t, err)
	return svc
}

// waitIdle 等 orbd 上一次被中止的导出 / 导入结束（它在发现连接断开后才释放单飞锁，期间回 409 busy）：
// 空的导入请求在锁空闲时是 400（不动目标），被占用时是 409。
func (e *env) waitIdle(orbID string) { e.t.Helper(); e.waitIdleWithin(orbID, 10*time.Second) }

// waitIdleWithin 同 waitIdle，限定等待时长。
func (e *env) waitIdleWithin(orbID string, d time.Duration) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		_, err := e.o.WorkspaceImport(context.Background(), orbID, orbs.ImportOptions{Version: 1}, strings.NewReader(""))
		var oe *orbs.OrbdError
		return errors.As(err, &oe) && oe.Status != http.StatusConflict
	}, d, 20*time.Millisecond)
}

// dirFiles 列出归档目录里的文件名。
func (e *env) dirFiles() []string {
	e.t.Helper()
	ents, err := os.ReadDir(e.dir)
	require.NoError(e.t, err)
	var out []string
	for _, x := range ents {
		out = append(out, x.Name())
	}
	return out
}

// plaintext 解密归档文件，返回明文 tar。
func (e *env) plaintext(id string) []byte {
	e.t.Helper()
	f, err := os.Open(filepath.Join(e.dir, id+".oss"))
	require.NoError(e.t, err)
	defer f.Close()
	r, err := e.box.OpenStream(f, "workspace-archive/"+id)
	require.NoError(e.t, err)
	b, err := io.ReadAll(r)
	require.NoError(e.t, err)
	return b
}

// listing 是 orb 的 $HOME 的逐项清单：路径 → 类型、权限、修改时间、内容哈希或链接目标；不含归 orbd 管的部分。
func (e *env) listing(orbID string) map[string]string {
	e.t.Helper()
	home := e.homes[orbID]
	out := map[string]string{}
	require.NoError(e.t, filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		require.NoError(e.t, err)
		rel, _ := filepath.Rel(home, p)
		switch {
		case rel == "." || rel == ".oryn" || rel == ".cache" || rel == ".agents" || rel == ".agents/skills" || rel == ".themes" || rel == ".oryn/threads":
			return nil // orbd 自己也往里写：只看其中的内容
		case strings.HasPrefix(rel, ".oryn/") && !strings.HasPrefix(rel, ".oryn/threads/") && rel != ".oryn/desktop/profile" && !strings.HasPrefix(rel, ".oryn/desktop/profile/"),
			strings.HasPrefix(rel, ".agents/skills/oryn-"), rel == ".cache/oryn", rel == ".themes/Oryn":
			if d.IsDir() && rel != ".oryn/desktop" {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := os.Lstat(p)
		require.NoError(e.t, err)
		line := fmt.Sprintf("%v %d", fi.Mode(), fi.ModTime().UnixNano())
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			require.NoError(e.t, err)
			line += " -> " + target
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			require.NoError(e.t, err)
			// git 工作树互指的绝对路径随家目录改写（process 驱动每台 orb 的家目录不同）
			sum := sha256.Sum256(bytes.ReplaceAll(b, []byte(home), []byte("$HOME")))
			line += " " + hex.EncodeToString(sum[:])
			if bytes.Contains(b, []byte(home)) {
				line = strings.Replace(line, strconv.FormatInt(fi.ModTime().UnixNano(), 10), "rewritten", 1)
			}
		}
		out[rel] = line
		return nil
	}))
	return out
}

func (e *env) addThread(id, orbID string) {
	e.t.Helper()
	orb := orbID
	require.NoError(e.t, e.st.Q.CreateThread(context.Background(), db.CreateThreadParams{
		ID: id, OrbID: &orb, Title: id, TitleSource: "auto", State: "idle", SessionDir: "~/.oryn/threads/" + id,
		CreatedAt: 1, UpdatedAt: 1, Kind: "work",
	}))
}

// ---- 用例 ----

// 写盘：密文、0600、sha256 与大小、manifest；读盘：导入后两端比对一致；比对能报出 tree 的首个差异路径。
func TestExportImportRoundTrip(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	a, err := e.svc.Export(ctx, srcOrb, []string{testThreads[1], testThreads[0], testThreads[1]}, PurposeReclaim)
	require.NoError(t, err)
	assert.Equal(t, StateVerifying, a.State, "reclaim 导出后等删盘前验收")
	assert.True(t, strings.HasPrefix(a.ID, "wsa_"))
	assert.Equal(t, []string{a.ID + ".oss"}, e.dirFiles(), "只有归档文件，没有临时文件")

	p := e.svc.Path(a.ID)
	fi, err := os.Stat(p)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	assert.Equal(t, fi.Size(), a.SizeBytes, "size_bytes 是密文字节数")
	raw, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(raw, []byte("OSS1")))
	for _, plain := range []string{marker, "refs/heads", "manifest.json", "keep me", `"type":"session"`} {
		assert.NotContains(t, string(raw), plain, "落盘文件是密文")
	}

	plain := e.plaintext(a.ID)
	sum := sha256.Sum256(plain)
	require.NotNil(t, a.ContentSha256)
	assert.Equal(t, hex.EncodeToString(sum[:]), *a.ContentSha256, "content_sha256 是明文 tar 的 sha256")
	assert.Contains(t, string(plain), marker)
	tr := tar.NewReader(bytes.NewReader(plain))
	var last string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		last = hdr.Name
	}
	assert.Equal(t, "manifest.json", last)

	man, err := Manifest(a)
	require.NoError(t, err)
	assert.Equal(t, []apigen.ThreadID{apigen.ThreadID(testThreads[0]), apigen.ThreadID(testThreads[1])}, man.Threads)
	assert.NoError(t, fsarchive.Complete(a.Manifest))
	desk, err := Desktop(a)
	require.NoError(t, err)
	assert.Equal(t, DesktopState{}, desk, "没有桌面行 = 显式无 Profile")
	assert.Equal(t, "prv_a", a.ProviderID)
	assert.Equal(t, "default", a.Type)

	// 同一 orb 已有进行中的归档
	_, err = e.svc.Begin(ctx, srcOrb, PurposeTransfer)
	assert.ErrorIs(t, err, ErrBusy)
	_, err = e.svc.Begin(ctx, "orb-none", PurposeTransfer)
	assert.ErrorIs(t, err, ErrOrbGone)

	res, err := e.svc.Import(ctx, a.ID, dstOrb)
	require.NoError(t, err)
	assert.Positive(t, res.Files)
	assert.Equal(t, e.listing(srcOrb), e.listing(dstOrb))

	// transfer：导出即 ready
	require.NoError(t, e.svc.Release(ctx, a.ID))
	b2, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.NoError(t, err)
	assert.Equal(t, StateReady, b2.State)
	assert.NotNil(t, b2.ReadyAt)
	assert.Equal(t, []string{b2.ID + ".oss"}, e.dirFiles())
}

// 篡改一个密文字节 → 导入失败（ErrCorrupt）；末尾截断、记录的 sha256 不符同样失败。文件完好时重试成功。
func TestExportImportTamper(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.NoError(t, err)

	p := e.svc.Path(a.ID)
	orig, err := os.ReadFile(p)
	require.NoError(t, err)
	bad := bytes.Clone(orig)
	bad[len(bad)/2] ^= 0x01
	require.NoError(t, os.WriteFile(p, bad, 0o600))
	_, err = e.svc.Import(ctx, a.ID, dstOrb)
	require.ErrorIs(t, err, ErrCorrupt)
	e.waitIdle(dstOrb)

	// 末尾截断
	require.NoError(t, os.WriteFile(p, orig[:len(orig)-7], 0o600))
	_, err = e.svc.Import(ctx, a.ID, dstOrb)
	require.ErrorIs(t, err, ErrCorrupt)
	e.waitIdle(dstOrb)

	// 文件完好、记录的 sha256 不符
	require.NoError(t, os.WriteFile(p, orig, 0o600))
	_, err = e.st.DB.ExecContext(ctx, `UPDATE workspace_archives SET content_sha256 = ? WHERE id = ?`, strings.Repeat("0", 64), a.ID)
	require.NoError(t, err)
	_, err = e.svc.Import(ctx, a.ID, dstOrb)
	require.ErrorIs(t, err, ErrCorrupt)
	e.waitIdle(dstOrb)

	// 换回正确的 sha256：导入成功
	_, err = e.st.DB.ExecContext(ctx, `UPDATE workspace_archives SET content_sha256 = ? WHERE id = ?`, *a.ContentSha256, a.ID)
	require.NoError(t, err)
	_, err = e.svc.Import(ctx, a.ID, dstOrb)
	require.NoError(t, err)
	assert.Equal(t, e.listing(srcOrb), e.listing(dstOrb))
}

// cancelBody 在读到第一块数据后取消 ctx，此后的读取返回 ctx 的错误（模拟导出中途调用方放弃）。
type cancelBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelFunc
	reads  int
}

func (c *cancelBody) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	c.reads++
	n, err := c.ReadCloser.Read(p)
	if c.reads == 2 {
		c.cancel()
	}
	return n, err
}

// 中断（ctx 取消）后只剩 failed 行、没有临时文件或归档文件；orb 可以再次导出。
func TestExportImportInterrupted(t *testing.T) {
	e := newEnv(t)
	// 一个远大于 yamux 流控窗口（256 KiB）的未跟踪文件：控制面中途放弃时 orbd 的写一定卡在流控上
	writeFile(t, filepath.Join(e.homes[srcOrb], "workspace", "repo", "big.bin"), string(bytes.Repeat([]byte("x"), 8<<20)), 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.o.wrapExport = func(b io.ReadCloser) io.ReadCloser { return &cancelBody{ReadCloser: b, ctx: ctx, cancel: cancel} }
	a, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeReclaim)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	got, err := e.svc.Get(context.Background(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, got.State)
	require.NotNil(t, got.ErrorCode)
	assert.Equal(t, CodeExportFailed, *got.ErrorCode)
	assert.Empty(t, e.dirFiles(), "没有临时文件或归档文件")
	u, err := e.svc.Usage(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(0), u.Count)

	// 失败的行不再是「维护中」，且 orbd 立即看到控制面放弃（link.NewHTTPServerConn：对端关流后写立即失败），单飞锁随之释放：
	// 同一 orb 马上可以重新导出，不会在写超时（60s）内一直回 409 busy。
	e.o.wrapExport = nil
	e.waitIdleWithin(srcOrb, 2*time.Second)
	again, err := e.svc.Export(context.Background(), srcOrb, testThreads, PurposeReclaim)
	require.NoError(t, err, "放弃后立即重试不应再得到 busy")
	assert.Equal(t, StateVerifying, again.State)
	require.NoError(t, e.svc.Release(context.Background(), again.ID))

	// 写盘期间归档被别处结束（Fail）：写者提交时发现行已结束，删掉文件
	c, err := e.svc.Begin(context.Background(), dstOrb, PurposeTransfer)
	require.NoError(t, err)
	e.o.wrapExport = func(body io.ReadCloser) io.ReadCloser {
		ok, err := e.svc.Fail(context.Background(), c.ID, "user_activity", errors.New("used"))
		require.NoError(t, err)
		require.True(t, ok)
		return body
	}
	_, err = e.svc.Write(context.Background(), c.ID, nil)
	assert.ErrorIs(t, err, ErrAborted)
	assert.Empty(t, e.dirFiles())

	e.o.wrapExport = nil
	b, err := e.svc.Export(context.Background(), dstOrb, nil, PurposeReclaim)
	require.NoError(t, err)
	assert.Equal(t, StateVerifying, b.State)
	assert.Equal(t, []string{b.ID + ".oss"}, e.dirFiles())
}

// exporting 行在重启后置 failed(export_interrupted)，临时文件与孤儿文件被清掉，ready 归档的文件保留。
func TestExportImportRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ready, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.NoError(t, err)
	stuck, err := e.svc.Begin(ctx, dstOrb, PurposeReclaim)
	require.NoError(t, err)
	// 崩溃前留下的：写到一半的临时文件、改名后还没来得及提交的归档文件、行已删除的孤儿文件
	for _, name := range []string{stuck.ID + ".tmp", stuck.ID + ".oss", "wsa_ORPHAN.oss", "wsa_ORPHAN2.tmp"} {
		require.NoError(t, os.WriteFile(filepath.Join(e.dir, name), []byte("partial"), 0o600))
	}

	svc := e.newService() // 重启
	require.NoError(t, svc.Recover(ctx))
	got, err := svc.Get(ctx, stuck.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, got.State)
	require.NotNil(t, got.ErrorCode)
	assert.Equal(t, CodeExportInterrupted, *got.ErrorCode)
	assert.Equal(t, []string{ready.ID + ".oss"}, e.dirFiles())
	got, err = svc.Get(ctx, ready.ID)
	require.NoError(t, err)
	assert.Equal(t, StateReady, got.State)
	_, err = svc.Import(ctx, ready.ID, dstOrb)
	require.NoError(t, err, "ready 归档重启后照常可用")
}

// Usage 与总量上限：已满时不联系 orb 直接 failed(quota_exceeded)；剩余额度不够时写盘中止、不留文件；不限 / 有余量时成功。
func TestExportImportQuota(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, err := e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, Usage{UnderQuota: true, LastFailures: []Failure{}}, u)

	a, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.NoError(t, err)
	size := a.SizeBytes
	u, err = e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, Usage{Count: 1, TotalBytes: size, UnderQuota: true, LastFailures: []Failure{}}, u)
	ok, err := e.svc.UnderQuota(ctx)
	require.NoError(t, err)
	assert.True(t, ok, "0 = 不限")

	// 已用 = 上限：不再联系 orb
	e.limit.Store(size)
	ok, err = e.svc.UnderQuota(ctx)
	require.NoError(t, err)
	assert.False(t, ok)
	u, err = e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.False(t, u.UnderQuota)
	assert.Equal(t, size, u.LimitBytes)
	before := e.o.exports.Load()
	_, err = e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.ErrorIs(t, err, ErrQuotaExceeded)
	assert.Equal(t, before, e.o.exports.Load(), "已满时不导出")

	// 有余量但装不下这次导出：写盘中止，不留文件
	e.limit.Store(size + 1000)
	ok, err = e.svc.UnderQuota(ctx)
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = e.svc.Export(ctx, srcOrb, testThreads, PurposeTransfer)
	require.ErrorIs(t, err, ErrQuotaExceeded)
	assert.Equal(t, before+1, e.o.exports.Load())
	assert.Equal(t, []string{a.ID + ".oss"}, e.dirFiles())

	u, err = e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), u.Count)
	assert.Equal(t, size, u.TotalBytes)
	require.Len(t, u.LastFailures, 2)
	for _, f := range u.LastFailures {
		assert.Equal(t, CodeQuotaExceeded, f.Code)
		assert.Equal(t, srcOrb, f.OrbID)
		assert.NotEmpty(t, f.Error)
	}
	assert.Greater(t, u.LastFailures[0].At, u.LastFailures[1].At, "新的在前")

	// 余量足够：成功（被中止的那次导出要等 orbd 写超时才释放 srcOrb 上的单飞锁，换一台 orb）
	e.limit.Store(3 * size)
	b, err := e.svc.Export(ctx, dstOrb, nil, PurposeTransfer)
	require.NoError(t, err)
	u, err = e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), u.Count)
	assert.Equal(t, size+b.SizeBytes, u.TotalBytes)
	assert.True(t, u.UnderQuota)

	// 释放后不再计入
	require.NoError(t, e.svc.Release(ctx, a.ID))
	u, err = e.svc.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), u.Count)
	assert.Equal(t, b.SizeBytes, u.TotalBytes)
}

// Release 删文件、软删行，并在同一事务里清掉线程引用；重复释放无操作；释放后不能导入。
func TestExportImportRelease(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, id := range testThreads {
		e.addThread(id, srcOrb)
	}
	e.addThread("T-other", dstOrb)
	a, err := e.svc.Export(ctx, srcOrb, testThreads, PurposeReclaim)
	require.NoError(t, err)
	n, err := e.st.Q.AttachArchiveToOrbThreads(ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: a.ID, OrbID: srcOrb})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	other, err := e.svc.Export(ctx, dstOrb, nil, PurposeTransfer)
	require.NoError(t, err)

	require.NoError(t, e.svc.Release(ctx, a.ID))
	got, err := e.svc.Get(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateDeleted, got.State)
	assert.NotNil(t, got.DeletedAt)
	assert.NoFileExists(t, e.svc.Path(a.ID))
	cnt, err := e.st.Q.CountThreadsByArchive(ctx, a.ID)
	require.NoError(t, err)
	assert.Zero(t, cnt, "线程引用已清空")
	assert.FileExists(t, e.svc.Path(other.ID), "别的归档不受影响")

	require.NoError(t, e.svc.Release(ctx, a.ID), "重复释放无操作")
	_, err = e.svc.Import(ctx, a.ID, dstOrb)
	assert.ErrorIs(t, err, ErrState)
	_, err = e.svc.Import(ctx, "wsa_missing", dstOrb)
	assert.ErrorIs(t, err, ErrNotFound)
}
