package payments

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	home, err := agentcfg.NewHome(dir)
	require.NoError(t, err)
	return Config{Store: st, Home: home, AlipayHome: filepath.Join(dir, "alipay"), LinkDir: filepath.Join(dir, "link"), LinkPort: 54321}
}

func start(t *testing.T, cfg Config) *Service {
	t.Helper()
	s, err := New(cfg)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	s.Start()
	return s
}

func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o755))
	return path
}

func wantError(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := AsError(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, code, e.Code)
}

func TestPaymentsInstall(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("PAYMENT_LEAK", "sentinel")
	script(t, bin, "npx", `
[ "$*" = '-y @alipay/agent-payment@1.0.34 install-cli' ] && [ -z "${PAYMENT_LEAK:-}" ] || exit 1
while [ ! -e "$HOME/go" ]; do sleep .01; done
mkdir -p "$HOME/.local/bin"
printf '#!/bin/sh\necho 1.0.34\n' > "$HOME/.local/bin/alipay-bot"
chmod +x "$HOME/.local/bin/alipay-bot"`)
	script(t, bin, "npm", `
[ "$LINK_CLI_SKIP_SKILL_INSTALL" = 1 ] && [ "$NO_UPDATE_NOTIFIER" = 1 ] || exit 1
printf 'discard-me%03000d' 0
echo 'npm failed' >&2
exit 1`)
	var changes atomic.Int32
	cfg.OnChange = func() { changes.Add(1) }
	s := start(t, cfg)
	require.True(t, s.Status(ctx).NodeAvailable)
	wantError(t, s.UpdateSettings(ctx, new(true), nil), "not_installed")
	require.NoError(t, s.InstallAlipay(ctx))
	wantError(t, s.InstallAlipay(ctx), "install_busy")
	require.NoError(t, s.InstallLink(ctx))
	require.Eventually(t, func() bool {
		return s.Status(ctx).Link.Binary.Install.State == "failed"
	}, 3*time.Second, 10*time.Millisecond)
	job := s.Status(ctx).Link.Binary.Install
	require.NotNil(t, job.Error)
	assert.Contains(t, *job.Error, "npm failed")
	assert.NotContains(t, *job.Error, "discard-me")
	require.NoError(t, os.WriteFile(filepath.Join(cfg.AlipayHome, "go"), nil, 0o600))
	require.Eventually(t, func() bool {
		return s.Status(ctx).Alipay.Binary.Install.State == "done"
	}, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, "1.0.34", *s.Status(ctx).Alipay.Binary.Version)
	assert.Nil(t, s.Alipay())
	require.NoError(t, s.UpdateSettings(ctx, new(true), nil))
	assert.NotNil(t, s.Alipay())
	require.NoError(t, s.UpdateSettings(ctx, nil, new(false)))
	assert.EqualValues(t, 1, changes.Load())
	s.Close()
	s = start(t, cfg)
	assert.True(t, s.Status(ctx).Alipay.Active)
	require.NoError(t, s.UpdateSettings(ctx, new(false), nil))
	assert.Nil(t, s.Alipay())
}

const linkScript = `
case "$*" in
--version) echo 1.7.1;;
'auth login --client-name Oryn --format json')
  [ ! -e pending ] || exit 1
  touch pending
  echo '[{"verification_url":"https://app.link.com/device/setup?code=123","phrase":"a-b-c"}]';;
'auth status --format json')
  if [ -e approved ]; then echo '[{"authenticated":true}]'
  elif [ -e expired ]; then echo '[{"authenticated":false}]'
  elif [ -e broken ]; then exit 1
  elif [ -e pending ]; then echo '[{"authenticated":false,"pending":true}]'
  else echo '[{"authenticated":false}]'; fi;;
'auth logout --format json') rm -f approved pending; echo '{"authenticated":false}';;
'serve --port '*)
  if [ -e crash ]; then rm crash; echo 'cannot bind' >&2; exit 1; fi
  exec "%s" -test.run=^TestPaymentsServeHelper$ -- "$3";;
*) exit 2;;
esac`

// TestPaymentsServeHelper 在独立的子进程里模拟 link-cli 的无状态 HTTP MCP：监听成功后才打印监听行。
func TestPaymentsServeHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	port := os.Args[len(os.Args)-1]
	ln, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		// 慢一点退出：这段时间里探测能连上占着端口的别的服务。
		fmt.Fprintln(os.Stderr, "listen:", err)
		time.Sleep(time.Second)
		os.Exit(1)
	}
	fmt.Printf("link-cli MCP server listening on http://127.0.0.1:%s/mcp\n", port)
	t.Fatal(http.Serve(ln, mcpHandler()))
}

// mcpHandler 回应 initialize 与 tools/list。
func mcpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if r.Method != "POST" || r.URL.Path != "/mcp" || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%v,"result":{"protocolVersion":"2025-06-18","tools":[]}}`, req.ID)
	})
}

func fakeLink(t *testing.T, cfg *Config) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	cfg.Link.CLIPath = script(t, t.TempDir(), "link-cli", fmt.Sprintf(linkScript, exe))
}

func TestPaymentsLinkLogin(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	fakeLink(t, &cfg)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	cfg.LinkPort = ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	var changes atomic.Int32
	cfg.OnChange = func() { changes.Add(1) }
	s := start(t, cfg)
	s.pollInterval = 10 * time.Millisecond
	wantError(t, s.InstallLink(ctx), "path_configured")
	require.NoError(t, s.UpdateSettings(ctx, nil, new(true)))
	h := s.BotsHome()
	_, _, err = h.Get(agentcfg.MCPFile)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, s.BeginLinkLogin(ctx))
	require.NoError(t, s.BeginLinkLogin(ctx))
	login := s.Status(ctx).Link.Login
	require.NotNil(t, login)
	assert.Equal(t, "a-b-c", login.Phrase)
	assert.Equal(t, "https://app.link.com/device/setup?code=123", login.VerificationURL)
	assert.Zero(t, changes.Load())
	require.NoError(t, os.WriteFile(filepath.Join(cfg.LinkDir, "home", "crash"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(cfg.LinkDir, "home", "approved"), nil, 0o600))
	require.Eventually(t, func() bool {
		link := s.Status(ctx).Link
		return !link.Active && link.Server.State == "failed" && link.Server.Error != nil && strings.Contains(*link.Server.Error, "cannot bind")
	}, 2*time.Second, 10*time.Millisecond)
	_, _, err = h.Get(agentcfg.MCPFile)
	require.ErrorIs(t, err, os.ErrNotExist, "服务进程没就绪时不发布 MCP")
	// Status 也会刷新配置。先等服务就绪的异步刷新发出通知，避免它读到下面正在覆写的 mcp.json。
	require.Eventually(t, func() bool { return changes.Load() != 0 }, 5*time.Second, 10*time.Millisecond)
	link := s.Status(ctx).Link
	require.True(t, link.Active)
	assert.Nil(t, link.Login)
	assert.Equal(t, apigen.PaymentsLinkSignedIn, link.Account.State)
	assert.EqualValues(t, 1, changes.Load())
	wantError(t, s.BeginLinkLogin(ctx), "already_signed_in")
	url := "http://127.0.0.1:" + strconv.Itoa(cfg.LinkPort) + "/mcp"
	b, _, err := h.Get(agentcfg.MCPFile)
	require.NoError(t, err)
	assert.JSONEq(t, `{"mcpServers":{"link":{"type":"http","botsOnly":true,"url":"`+url+`"}}}`, string(b))
	_, _, err = cfg.Home.Get(agentcfg.MCPFile)
	assert.ErrorIs(t, err, os.ErrNotExist)

	path := filepath.Join(cfg.Home.Dir(), agentcfg.MCPFile)
	for _, doc := range []string{`{"mcpServers":{"link":{"enabled":false}}}`, `{"mcpServers":{"link":{"url":"https://owner.example"}}}`, `{"disabledServers":["link"]}`, `{broken`} {
		require.NoError(t, os.WriteFile(path, []byte(doc), 0o600))
		assert.Equal(t, strings.Contains(doc, `"link"`), s.Status(ctx).Link.Conflict)
		assert.False(t, s.Status(ctx).Link.Active)
		all, err := h.LoadAll()
		require.NoError(t, err)
		assert.Equal(t, doc, string(all[agentcfg.MCPFile]))
	}
	const original = `{"other":42,"mcpServers":{"a":{"url":"https://example.com"}}}`
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
	all, err := h.LoadAll()
	require.NoError(t, err)
	clean, removed, err := agentcfg.StripBotsOnlyMCP(all[agentcfg.MCPFile])
	require.NoError(t, err)
	assert.Equal(t, []string{"link"}, removed)
	assert.JSONEq(t, original, string(clean))
	assert.True(t, s.Status(ctx).Link.Active)
	assert.EqualValues(t, 3, changes.Load())
	require.NoError(t, s.CancelLinkLogin(ctx))
	assert.True(t, s.Status(ctx).Link.Active, "登录成功后迟到的取消请求不能退出账号")
	require.NoError(t, s.SignOutLink(ctx))
	link = s.Status(ctx).Link
	assert.Equal(t, apigen.PaymentsLinkSignedOut, link.Account.State)
	assert.Equal(t, apigen.PaymentsLinkServerStopped, link.Server.State)
	assert.EqualValues(t, 4, changes.Load())
	b, _, err = h.Get(agentcfg.MCPFile)
	require.NoError(t, err)
	assert.Equal(t, original, string(b))
}

// 端口被别的 MCP 服务占着时，自己的子进程监听失败：即使探测能连上那个服务，也不把端口交给 Bots。
func TestPaymentsLinkPortTaken(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	fakeLink(t, &cfg)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	cfg.LinkPort = ln.Addr().(*net.TCPAddr).Port
	foreign := &http.Server{Handler: mcpHandler()}
	go func() { _ = foreign.Serve(ln) }()
	t.Cleanup(func() { _ = foreign.Close() })
	home := filepath.Join(cfg.LinkDir, "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "approved"), nil, 0o600))
	var changes atomic.Int32
	cfg.OnChange = func() { changes.Add(1) }
	s := start(t, cfg)
	require.NoError(t, s.UpdateSettings(ctx, nil, new(true)))
	require.Eventually(t, func() bool {
		srv := s.Status(ctx).Link.Server
		return srv.State == apigen.PaymentsLinkServerFailed && srv.Error != nil && strings.Contains(*srv.Error, "listen:")
	}, 5*time.Second, 10*time.Millisecond)
	link := s.Status(ctx).Link
	assert.Equal(t, apigen.PaymentsLinkSignedIn, link.Account.State)
	assert.False(t, link.Active)
	_, _, err = s.BotsHome().Get(agentcfg.MCPFile)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Zero(t, changes.Load())
}

// 控制面重启时 Link 已登录且启用：New 不拉起子进程（就绪回调会碰到调用方还没装配完的服务），Start 之后才拉起并通知。
func TestPaymentsLinkWaitsForStart(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	fakeLink(t, &cfg)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	cfg.LinkPort = ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	home := filepath.Join(cfg.LinkDir, "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "approved"), nil, 0o600))
	first := start(t, cfg)
	require.NoError(t, first.UpdateSettings(ctx, nil, new(true)))
	first.Close()

	var changes atomic.Int32
	cfg.OnChange = func() { changes.Add(1) }
	s, err := New(cfg)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	link := s.Status(ctx).Link
	assert.Equal(t, apigen.PaymentsLinkSignedIn, link.Account.State)
	assert.Equal(t, apigen.PaymentsLinkServerStopped, link.Server.State)
	assert.Zero(t, changes.Load())
	s.Start()
	require.Eventually(t, func() bool { return s.Status(ctx).Link.Active }, 5*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 1, changes.Load())
}

func TestPaymentsLinkExpiredFailedAndCancel(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	fakeLink(t, &cfg)
	s := start(t, cfg)
	s.pollInterval = 10 * time.Millisecond
	for file, state := range map[string]apigen.PaymentsLinkLoginState{"expired": "expired", "broken": "failed"} {
		require.NoError(t, s.BeginLinkLogin(ctx))
		flag := filepath.Join(cfg.LinkDir, "home", file)
		require.NoError(t, os.WriteFile(flag, nil, 0o600))
		require.Eventually(t, func() bool {
			l := s.Status(ctx).Link.Login
			return l != nil && l.State == state
		}, 2*time.Second, 10*time.Millisecond)
		require.NoError(t, os.Remove(flag))
		// 登录失败或过期时前端可以直接重试，不需要先取消上一次。
		require.NoError(t, s.BeginLinkLogin(ctx))
		require.NoError(t, s.CancelLinkLogin(ctx))
		assert.Nil(t, s.Status(ctx).Link.Login)
	}
	require.NoError(t, s.BeginLinkLogin(ctx))
	require.NoError(t, s.CancelLinkLogin(ctx))
	assert.Nil(t, s.Status(ctx).Link.Login)
	assert.NoFileExists(t, filepath.Join(cfg.LinkDir, "home", "pending"))
}
