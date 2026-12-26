package onepassword

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	testPassword  = "correct horse $1"
	testSecretKey = "A3-ABC123-DEF456-GHI789"
	testUsername  = "octo"
	testItemPass  = "hunter2-item"
)

// fakeOp 模拟 op v2：记录 argv、环境与 stdin；账号登记是配置目录里的 account 文件，会话令牌在 $CTL/token，
// 把 token 改掉即模拟会话过期。
const fakeOp = `#!/bin/sh
CTL='__CTL__'
{ printf 'argv:'; for a in "$@"; do printf ' %s' "$a"; done; printf '\n'; env | sort | sed 's/^/env: /'; } >> "$CTL/log"
if [ "$1" = "--version" ]; then echo "2.43.0"; exit 0; fi
signin() {
  IFS= read -r pw
  echo "stdin: $pw" >> "$CTL/log"
  if [ "$pw" != "$(cat "$CTL/password")" ]; then
    echo "[ERROR] 2026/12/15 08:00:00 Couldn't sign in. Check your sign-in details then try again. ($pw $OP_SECRET_KEY)" >&2
    exit 1
  fi
  n=$(( $(cat "$CTL/seq" 2>/dev/null || echo 0) + 1 )); echo $n > "$CTL/seq"
  echo "tok-$n" > "$CTL/token"
  echo "export OP_SESSION_abc=\"tok-$n\""
  echo "# This command is meant to be used with your shell's eval function."
}
case "$1 $2" in
"account add")
  if [ -z "$OP_SECRET_KEY" ]; then echo "missing OP_SECRET_KEY environment variable" >&2; exit 1; fi
  if [ "$OP_SECRET_KEY" != "$(cat "$CTL/secretkey")" ]; then
    IFS= read -r pw
    echo "[ERROR] 2026/12/15 08:00:00 Couldn't sign in with $OP_SECRET_KEY and $pw" >&2; exit 1
  fi
  signin
  touch "$OP_CONFIG_DIR/account";;
"account list")
  if [ -f "$OP_CONFIG_DIR/account" ]; then echo '[{"url":"my.1password.com","email":"me@example.com"}]'; else echo '[]'; fi;;
"account forget")
  rm -f "$OP_CONFIG_DIR/account";;
"signin --account=oryn")
  if [ ! -f "$OP_CONFIG_DIR/account" ]; then echo "[ERROR] 2026/12/15 08:00:00 No accounts configured for use with 1Password CLI." >&2; exit 1; fi
  signin;;
"item list"|"item get")
  token=$(cat "$CTL/token" 2>/dev/null)
  if [ -z "$token" ] || [ "$OP_SESSION_abc" != "$token" ]; then
    echo "[ERROR] 2026/12/15 08:00:00 You are not currently signed in. Please run 'op signin --help' for instructions" >&2; exit 1
  fi
  if [ "$2" = "list" ]; then cat "$CTL/items.json"; exit 0; fi
  if [ ! -f "$CTL/item-$3.json" ]; then echo "[ERROR] 2026/12/15 08:00:00 \"$3\" isn't an item." >&2; exit 1; fi
  case " $* " in
  *" --otp "*) cat "$CTL/otp-$3";;
  *) cat "$CTL/item-$3.json";;
  esac;;
*) echo "unknown command: $*" >&2; exit 1;;
esac
`

const itemsJSON = `[
 {"id":"gh1","title":"GitHub","vault":{"id":"v1","name":"Personal"},"additional_information":"octo","urls":[{"href":"https://github.com/login","primary":true}]},
 {"id":"gh0","title":"github work","vault":{"id":"v2","name":"Work"},"urls":[{"href":"github.com"}]},
 {"id":"evil","title":"Evil","vault":{"id":"v1","name":"Personal"},"urls":[{"href":"https://evilgithub.com"}]},
 {"id":"ex","title":"Example","vault":{"id":"v1","name":"Personal"},"urls":[{"href":"http://example.com:8080"}]},
 {"id":"nourl","title":"No URL","vault":{"id":"v1","name":"Personal"}}
]`

func itemDetail(id, href string, fields string) string {
	return `{"id":"` + id + `","category":"LOGIN","urls":[{"href":"` + href + `"}],"fields":[` + fields + `]}`
}

type env struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	box     *secrets.Box
	dataDir string
	ctl     string
	svc     *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	dataDir := t.TempDir()
	st, err := store.Open(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	e := &env{t: t, ctx: ctx, st: st, box: box, dataDir: dataDir, ctl: t.TempDir()}
	login := `{"type":"STRING","purpose":"USERNAME","value":"` + testUsername + `"},{"type":"CONCEALED","purpose":"PASSWORD","value":"` + testItemPass + `"}`
	for name, content := range map[string]string{
		"password":         testPassword,
		"secretkey":        testSecretKey,
		"items.json":       itemsJSON,
		"item-gh1.json":    itemDetail("gh1", "https://github.com/login", login+`,{"type":"OTP","label":"one-time password","value":"otpauth://x","totp":"123456"}`),
		"item-ex.json":     itemDetail("ex", "http://example.com:8080", login),
		"item-otpcmd.json": itemDetail("otpcmd", "https://otp.example.org", `{"type":"OTP","value":"otpauth://y"}`),
		"otp-otpcmd":       "654321\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(e.ctl, name), []byte(content), 0o600))
	}
	bin := filepath.Join(dataDir, "onepassword", "bin", "op")
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o700))
	require.NoError(t, os.WriteFile(bin, []byte(strings.ReplaceAll(fakeOp, "__CTL__", e.ctl)), 0o755))
	e.svc = e.newService()
	return e
}

func (e *env) newService() *Service {
	svc, err := New(Config{Store: e.st, Box: e.box, DataDir: e.dataDir})
	require.NoError(e.t, err)
	return svc
}

func (e *env) log() string {
	b, _ := os.ReadFile(filepath.Join(e.ctl, "log"))
	return string(b)
}

func (e *env) argvLines() []string {
	var out []string
	for _, l := range strings.Split(e.log(), "\n") {
		if strings.HasPrefix(l, "argv:") {
			out = append(out, l)
		}
	}
	return out
}

func (e *env) connect() apigen.OnePasswordStatus {
	e.t.Helper()
	st, err := e.svc.Connect(e.ctx, apigen.OnePasswordAccountInput{
		Address: "https://my.1password.com/", Email: "me@example.com", SecretKey: testSecretKey, Password: testPassword,
	})
	require.NoError(e.t, err)
	return st
}

func requireCode(t *testing.T, err error, code string) *Error {
	t.Helper()
	e, ok := AsError(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, code, e.Code, e.Message)
	return e
}

func TestOnePasswordConnect(t *testing.T) {
	t.Setenv("ORYN_TEST_LEAK", "should-not-reach-op")
	e := newEnv(t)
	st := e.connect()
	require.NotNil(t, st.Account)
	assert.Equal(t, "my.1password.com", st.Account.Address)
	assert.Equal(t, "me@example.com", st.Account.Email)
	assert.True(t, st.Account.SignedIn)
	require.NotNil(t, st.Account.LoginCount)
	assert.EqualValues(t, 5, *st.Account.LoginCount)
	assert.True(t, st.Cli.Managed)
	require.NotNil(t, st.Cli.Version)
	assert.Equal(t, "2.43.0", *st.Cli.Version)

	log := e.log()
	assert.Contains(t, log, "argv: account add --address=my.1password.com --email=me@example.com --shorthand=oryn --signin")
	assert.Contains(t, log, "stdin: "+testPassword)
	assert.Contains(t, log, "env: OP_SECRET_KEY="+testSecretKey)
	assert.Contains(t, log, "env: OP_SESSION_abc=tok-1")
	for _, want := range []string{"OP_CACHE=false", "OP_LOAD_DESKTOP_APP_SETTINGS=false", "OP_BIOMETRIC_UNLOCK_ENABLED=false", "NO_COLOR=1",
		"OP_CONFIG_DIR=" + filepath.Join(e.dataDir, "onepassword", "config"), "HOME=" + filepath.Join(e.dataDir, "onepassword", "home")} {
		assert.Contains(t, log, "env: "+want)
	}
	assert.NotContains(t, log, "ORYN_TEST_LEAK")
	for _, l := range e.argvLines() {
		assert.NotContains(t, l, testPassword)
		assert.NotContains(t, l, testSecretKey)
		assert.NotContains(t, l, "tok-")
	}
	fi, err := os.Stat(filepath.Join(e.dataDir, "onepassword", "config"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())

	// 落库的是密文
	row, err := e.st.Q.GetOnePasswordAccount(e.ctx)
	require.NoError(t, err)
	assert.NotContains(t, string(row.SecretKeyEnc), testSecretKey)
	assert.NotContains(t, string(row.PasswordEnc), testPassword)
	pw, err := e.box.Open(aadPassword, row.PasswordEnc)
	require.NoError(t, err)
	assert.Equal(t, testPassword, string(pw))
	_, err = e.box.Open(aadSecretKey, row.PasswordEnc)
	assert.Error(t, err, "附加数据把密文绑在各自的列上")

	st, err = e.svc.Disconnect(e.ctx)
	require.NoError(t, err)
	assert.Nil(t, st.Account)
	assert.NoFileExists(t, filepath.Join(e.dataDir, "onepassword", "config", "account"))
	_, err = e.svc.List(e.ctx, "https://github.com")
	requireCode(t, err, CodeNotConfigured)
}

func TestOnePasswordConnectFailures(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]apigen.OnePasswordAccountInput{
		"主密码错":         {Address: "my.1password.com", Email: "me@example.com", SecretKey: testSecretKey, Password: "wrong-pass-9"},
		"Secret Key 错": {Address: "my.1password.com", Email: "me@example.com", SecretKey: "A3-WRONG-KEY", Password: "pw-in-error"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.svc.Connect(e.ctx, in)
			oe := requireCode(t, err, CodeSigninFailed)
			assert.Equal(t, http.StatusUnprocessableEntity, oe.Status)
			assert.Contains(t, oe.Message, "Couldn't sign in")
			assert.Contains(t, oe.Message, redacted)
			for _, secret := range []string{in.Password, in.SecretKey, strings.ReplaceAll(in.SecretKey, "-", "")} {
				assert.NotContains(t, oe.Message, secret)
			}
			assert.NotContains(t, oe.Message, "[ERROR]")
		})
	}
	st, err := e.svc.Status(e.ctx)
	require.NoError(t, err)
	assert.Nil(t, st.Account, "失败不落库")

	_, err = e.svc.Connect(e.ctx, apigen.OnePasswordAccountInput{Address: "my.1password.com", Email: "a@b", SecretKey: "k", Password: "a\nb"})
	requireCode(t, err, CodeInvalidRequest)

	require.NoError(t, os.Remove(filepath.Join(e.dataDir, "onepassword", "bin", "op")))
	t.Setenv("PATH", t.TempDir())
	_, err = e.svc.Connect(e.ctx, apigen.OnePasswordAccountInput{Address: "my.1password.com", Email: "a@b", SecretKey: "k", Password: "p"})
	oe := requireCode(t, err, CodeNotInstalled)
	assert.Equal(t, http.StatusConflict, oe.Status)
}

func TestOnePasswordFromPath(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	require.NoError(t, os.Rename(filepath.Join(e.dataDir, "onepassword", "bin", "op"), filepath.Join(dir, "op")))
	t.Setenv("PATH", dir)
	st, err := e.svc.Status(e.ctx)
	require.NoError(t, err)
	require.NotNil(t, st.Cli.Path)
	assert.Equal(t, filepath.Join(dir, "op"), *st.Cli.Path)
	assert.False(t, st.Cli.Managed)
}

func TestOnePasswordSessionExpiry(t *testing.T) {
	e := newEnv(t)
	e.connect()
	// 会话过期：自动 op signin 后重试
	require.NoError(t, os.WriteFile(filepath.Join(e.ctl, "token"), []byte("expired"), 0o600))
	res, err := e.svc.Get(e.ctx, "v1:gh1", "https://github.com/login", apigen.LoginFieldLogin)
	require.NoError(t, err)
	require.NotNil(t, res.Password)
	assert.Equal(t, testItemPass, *res.Password)
	assert.Contains(t, e.log(), "argv: signin --account=oryn")

	// 控制面重启：新服务没有会话，首次使用时懒登录
	before := len(e.argvLines())
	svc := e.newService()
	list, err := svc.List(e.ctx, "https://github.com/")
	require.NoError(t, err)
	assert.Len(t, list.Logins, 2)
	lines := e.argvLines()[before:]
	assert.Contains(t, strings.Join(lines, "\n"), "argv: signin --account=oryn")
	for _, l := range lines {
		assert.NotContains(t, l, testPassword)
	}

	// 账号登记丢了（配置目录被清空）：重新 account add
	require.NoError(t, os.RemoveAll(filepath.Join(e.dataDir, "onepassword", "config")))
	require.NoError(t, os.WriteFile(filepath.Join(e.ctl, "token"), []byte("expired"), 0o600))
	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://github.com/login", apigen.LoginFieldOtp)
	require.NoError(t, err)
	assert.Contains(t, e.argvLines()[len(e.argvLines())-2], "account add")

	// 主密码已改（库里的不对）：报 unavailable，不含凭据；退避期内不再重试
	require.NoError(t, os.WriteFile(filepath.Join(e.ctl, "password"), []byte("changed"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(e.ctl, "token"), []byte("expired"), 0o600))
	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://github.com/login", apigen.LoginFieldLogin)
	oe := requireCode(t, err, CodeUnavailable)
	assert.NotContains(t, oe.Message, testPassword)
	assert.NotContains(t, oe.Message, testSecretKey)
	n := len(e.argvLines())
	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://github.com/login", apigen.LoginFieldLogin)
	requireCode(t, err, CodeUnavailable)
	assert.Len(t, e.argvLines(), n, "退避期内不再登录")
	st, err := e.svc.Status(e.ctx)
	require.NoError(t, err)
	assert.False(t, st.Account.SignedIn)
	require.NotNil(t, st.Account.Error)
	assert.NotContains(t, *st.Account.Error, testPassword)
}

func TestOnePasswordListAndGet(t *testing.T) {
	e := newEnv(t)
	e.connect()

	list, err := e.svc.List(e.ctx, "https://GitHub.com/login?x=1")
	require.NoError(t, err)
	assert.Equal(t, "https://github.com", list.Origin)
	require.Len(t, list.Logins, 2)
	assert.Equal(t, "v1:gh1", list.Logins[0].ID)
	assert.Equal(t, "GitHub", list.Logins[0].Title)
	require.NotNil(t, list.Logins[0].Username)
	assert.Equal(t, testUsername, *list.Logins[0].Username)
	assert.Equal(t, "v2:gh0", list.Logins[1].ID)
	assert.Nil(t, list.Logins[1].Username)
	raw, err := json.Marshal(list)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), testItemPass)

	// 列表 60 秒内走缓存；没有显式保存的子域名不匹配
	n := len(e.argvLines())
	list, err = e.svc.List(e.ctx, "https://gist.github.com/")
	require.NoError(t, err)
	assert.Empty(t, list.Logins)
	assert.Len(t, e.argvLines(), n)

	list, err = e.svc.List(e.ctx, "https://evil.com")
	require.NoError(t, err)
	assert.Empty(t, list.Logins)
	_, err = e.svc.List(e.ctx, "ftp://github.com")
	requireCode(t, err, CodeInvalidParams)
	_, err = e.svc.List(e.ctx, "github.com")
	requireCode(t, err, CodeInvalidParams)

	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://www.github.com/session", apigen.LoginFieldLogin)
	requireCode(t, err, CodeOriginMismatch)
	res, err := e.svc.Get(e.ctx, "v1:gh1", "https://github.com/session", apigen.LoginFieldLogin)
	require.NoError(t, err)
	assert.Equal(t, "https://github.com", res.Origin)
	assert.Equal(t, testUsername, *res.Username)
	assert.Equal(t, testItemPass, *res.Password)
	assert.Nil(t, res.Otp)

	res, err = e.svc.Get(e.ctx, "v1:gh1", "https://github.com/session", apigen.LoginFieldOtp)
	require.NoError(t, err)
	assert.Equal(t, "123456", *res.Otp)
	assert.Nil(t, res.Password)

	res, err = e.svc.Get(e.ctx, "v1:otpcmd", "https://otp.example.org/", apigen.LoginFieldOtp)
	require.NoError(t, err)
	assert.Equal(t, "654321", *res.Otp)

	_, err = e.svc.Get(e.ctx, "v1:ex", "http://example.com:8080/", apigen.LoginFieldOtp)
	requireCode(t, err, CodeNoOTP)
	_, err = e.svc.Get(e.ctx, "v1:ex", "http://example.com/", apigen.LoginFieldLogin)
	requireCode(t, err, CodeOriginMismatch)
	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://evilgithub.com/login", apigen.LoginFieldLogin)
	requireCode(t, err, CodeOriginMismatch)
	_, err = e.svc.Get(e.ctx, "v1:gone", "https://github.com", apigen.LoginFieldLogin)
	requireCode(t, err, CodeNotFound)
	for _, id := range []string{"gh1", "v1:", ":gh1", "v1:--reveal", "v1:gh1:x"} {
		_, err = e.svc.Get(e.ctx, id, "https://github.com", apigen.LoginFieldLogin)
		requireCode(t, err, CodeInvalidParams)
	}
	_, err = e.svc.Get(e.ctx, "v1:gh1", "https://github.com", "password")
	requireCode(t, err, CodeInvalidParams)
}

func TestOnePasswordMatch(t *testing.T) {
	for _, c := range []struct {
		saved, page string
		want        bool
	}{
		{"github.com", "https://github.com/login", true},
		{"github.com", "http://github.com/login", false},
		{"https://github.com", "https://gist.github.com/", false},
		{"https://github.com", "https://a.b.github.com/", false},
		{"https://gist.github.com", "https://gist.github.com/x", true},
		{"https://github.com", "https://evilgithub.com/", false},
		{"https://github.com", "https://github.com.evil.com/", false},
		{"https://www.github.com", "https://github.com/", false},
		{"https://github.com/login", "https://github.com:443/", true},
		{"https://github.com", "https://github.com:8443/", false},
		{"https://github.com:8443", "https://github.com:8443/x", true},
		{"http://example.com", "http://example.com:80/", true},
		{"http://example.com", "https://example.com/", false},
		{"HTTPS://GitHub.COM.", "https://github.com", true},
		{"https://bücher.de", "https://xn--bcher-kva.de/", true},
		{"https://xn--bcher-kva.de", "https://BÜCHER.de/", true},
		{"https://xn--bcher-kva.de", "https://shop.BÜCHER.de/", false},
		{"https://com", "https://github.com/", false},
		{"localhost:3000", "https://localhost:3000/", true},
		{"http://localhost", "http://app.localhost/", false},
		{"https://10.0.0.1", "https://10.0.0.1/", true},
		{"https://0.0.1", "https://10.0.0.1/", false},
		{"android://abc@com.example", "https://com.example/", false},
		{"", "https://github.com/", false},
	} {
		t.Run(c.saved+" "+c.page, func(t *testing.T) {
			p, ok := parseTarget(c.page)
			require.True(t, ok)
			s, ok := parseSaved(c.saved)
			assert.Equal(t, c.want, ok && s.matches(p))
		})
	}
	for _, raw := range []string{"github.com", "javascript:alert(1)", "https://", "file:///etc/passwd", "https://a.com:99999/"} {
		_, ok := parseTarget(raw)
		assert.False(t, ok, raw)
	}
	p, ok := parseTarget("https://[::1]:8443/x")
	require.True(t, ok)
	assert.Equal(t, "https://[::1]:8443", p.origin())
}

func TestOnePasswordSanitize(t *testing.T) {
	msg := sanitize("Using configuration at non-standard location \"/x\"\n\x1b[31m[ERROR] 2026/12/15 08:01:54 bad A3-ABC-DEF and A3ABCDEF and pw!\x1b[0m\n\n"+strings.Repeat("x", 400),
		[]string{"A3-ABC-DEF", "pw!", ""})
	assert.True(t, strings.HasPrefix(msg, "bad [redacted] and [redacted] and [redacted] x"), msg)
	assert.LessOrEqual(t, len([]rune(msg)), errMax+1)
}

func zipWith(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: name, Method: zip.Deflate}
	h.SetMode(0o755)
	w, err := zw.CreateHeader(h)
	require.NoError(t, err)
	_, err = w.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestOnePasswordInstall(t *testing.T) {
	good := zipWith(t, "op", "#!/bin/sh\necho 2.43.0\n")
	noBin := zipWith(t, "op.sig", "sig")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good.zip":
			_, _ = w.Write(good)
		case "/nobin.zip":
			_, _ = w.Write(noBin)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	st, err := store.Open(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	install := func(t *testing.T, a Asset, platform string) (*Service, error, string) {
		dataDir := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		svc, err := New(Config{Store: st, DataDir: dataDir, HTTP: srv.Client(), Platform: platform,
			Release: &Release{Version: "2.43.0", Assets: map[string]Asset{"linux/amd64": a}}})
		require.NoError(t, err)
		_, err = svc.Install(t.Context())
		return svc, err, filepath.Join(dataDir, "onepassword", "bin", "op")
	}

	t.Run("成功", func(t *testing.T) {
		svc, err, bin := install(t, Asset{URL: srv.URL + "/good.zip", SHA256: sum(good)}, "linux/amd64")
		require.NoError(t, err)
		st, err := svc.Status(t.Context())
		require.NoError(t, err)
		assert.True(t, st.Cli.Managed)
		assert.True(t, st.Cli.Installable)
		assert.Equal(t, bin, *st.Cli.Path)
		assert.Equal(t, "2.43.0", *st.Cli.Version)
		assert.Equal(t, *st.Cli.PinnedVersion, *st.Cli.Version)
		fi, err := os.Stat(bin)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm())
	})
	t.Run("sha256 不符", func(t *testing.T) {
		_, err, bin := install(t, Asset{URL: srv.URL + "/good.zip", SHA256: sum([]byte("other"))}, "linux/amd64")
		oe := requireCode(t, err, CodeInstallFailed)
		assert.Equal(t, http.StatusBadGateway, oe.Status)
		assert.Contains(t, oe.Message, "sha256")
		assert.NoFileExists(t, bin)
	})
	t.Run("包里没有 op", func(t *testing.T) {
		_, err, bin := install(t, Asset{URL: srv.URL + "/nobin.zip", SHA256: sum(noBin)}, "linux/amd64")
		requireCode(t, err, CodeInstallFailed)
		assert.NoFileExists(t, bin)
	})
	t.Run("下载失败", func(t *testing.T) {
		_, err, _ := install(t, Asset{URL: srv.URL + "/missing.zip", SHA256: sum(good)}, "linux/amd64")
		requireCode(t, err, CodeInstallFailed)
	})
	t.Run("不支持的平台", func(t *testing.T) {
		svc, err, _ := install(t, Asset{URL: srv.URL + "/good.zip", SHA256: sum(good)}, "darwin/arm64")
		oe := requireCode(t, err, CodeUnsupportedPlatform)
		assert.Equal(t, http.StatusConflict, oe.Status)
		st, err := svc.Status(t.Context())
		require.NoError(t, err)
		assert.False(t, st.Cli.Installable)
		assert.Nil(t, st.Cli.PinnedVersion)
	})
}

func TestOnePasswordCtlCaller(t *testing.T) {
	e := newEnv(t)
	e.connect()
	ctx := e.ctx
	require.NoError(t, e.st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prv-t", Name: "p", TokenHash: "h", CreatedAt: 1}))
	yes := true
	for _, o := range []struct {
		id        string
		untrusted *bool
	}{{"orb-a", nil}, {"orb-b", nil}, {"orb-u", &yes}} {
		require.NoError(t, e.st.Q.CreateOrb(ctx, db.CreateOrbParams{
			ID: o.id, ProviderID: "prv-t", Type: "small", State: "ready", TokenHash: "th-" + o.id, CreatedAt: 1, Untrusted: o.untrusted,
		}))
	}
	thread := func(id, orbID, kind string, untrusted bool) {
		require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
			ID: id, OrbID: &orbID, State: "idle", StateChangedAt: 1, SessionDir: "/s/" + id, CreatedAt: 1, UpdatedAt: 1,
			Kind: kind, TitleSource: "auto", Untrusted: untrusted,
		}))
	}
	thread("T-ok", "orb-a", "work", false)
	thread("T-other", "orb-b", "work", false)
	thread("T-space", "orb-a", "space", false)
	thread("T-untrusted", "orb-a", "work", true)
	thread("T-archived", "orb-a", "work", false)
	thread("T-on-untrusted-orb", "orb-u", "work", false)
	_, err := e.st.DB.ExecContext(ctx, `UPDATE threads SET archived_at = 5 WHERE id = 'T-archived'`)
	require.NoError(t, err)

	params := func(threadID string) json.RawMessage {
		b, err := json.Marshal(apigen.LinkCtlLoginGetParams{ThreadID: threadID, ID: "v1:gh1", URL: "https://github.com/login", Field: apigen.LoginFieldLogin})
		require.NoError(t, err)
		return b
	}
	ctlCode := func(err error) string {
		var ce *link.CtlError
		require.ErrorAs(t, err, &ce)
		return ce.Code
	}
	for _, c := range []struct{ orb, thread string }{
		{"orb-a", "T-missing"}, {"orb-a", "T-other"}, {"orb-a", "T-space"}, {"orb-a", "T-untrusted"},
		{"orb-a", "T-archived"}, {"orb-u", "T-on-untrusted-orb"},
	} {
		_, err := e.svc.OnLoginGet(ctx, c.orb, params(c.thread))
		assert.Equal(t, CodeForbidden, ctlCode(err), c.thread)
		_, err = e.svc.OnLoginList(ctx, c.orb, params(c.thread))
		assert.Equal(t, CodeForbidden, ctlCode(err), c.thread)
	}

	_, err = e.st.DB.ExecContext(ctx, `UPDATE threads SET state = 'working' WHERE id = 'T-archived'`)
	require.NoError(t, err)
	_, err = e.svc.OnLoginList(ctx, "orb-a", params("T-archived"))
	require.NoError(t, err, "归档时还在跑的一轮照常可用")

	res, err := e.svc.OnLoginGet(ctx, "orb-a", params("T-ok"))
	require.NoError(t, err)
	assert.Equal(t, testItemPass, *res.(apigen.LinkCtlLoginGetResult).Password)
	list, err := e.svc.OnLoginList(ctx, "orb-a", params("T-ok"))
	require.NoError(t, err)
	assert.Len(t, list.(apigen.LinkCtlLoginListResult).Logins, 2)

	_, err = e.svc.OnLoginGet(ctx, "orb-a", json.RawMessage(`{"threadId":1}`))
	assert.Equal(t, link.CodeInvalidParams, ctlCode(err))
	_, err = e.svc.OnLoginGet(ctx, "orb-a", json.RawMessage(`{"threadId":"T-ok","id":"v1:gh1","url":"https://evilgithub.com","field":"login"}`))
	assert.Equal(t, CodeOriginMismatch, ctlCode(err))

	_, err = e.svc.Disconnect(ctx)
	require.NoError(t, err)
	_, err = e.svc.OnLoginList(ctx, "orb-a", params("T-ok"))
	assert.Equal(t, CodeNotConfigured, ctlCode(err))
}
