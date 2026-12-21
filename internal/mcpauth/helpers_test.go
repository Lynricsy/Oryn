package mcpauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const testPublicURL = "https://oryn.example/"

// testClock 是可推进的假时钟。
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type codeInfo struct{ challenge, clientID, redirect string }

type tokenReq struct {
	form       url.Values
	user, pass string
	basic      bool
}

// fakeAS 是同一个 httptest 服务器上的假 MCP 服务器（/mcp）与假授权服务器。
type fakeAS struct {
	srv *httptest.Server

	mu sync.Mutex
	// 配置
	prmMode          string   // header | insert | root
	asMode           string   // rfc8414 | oidc
	authServers      []string // PRM 的 authorization_servers；空 = [srv.URL]
	tokenEndpoint    string   // 空 = srv.URL + "/token"
	noDCR            bool
	loopbackOnlyDCR  bool // DCR 只接受 http://127.0.0.1 回调，其余回 invalid_redirect_uri
	issSupported     bool // 元数据声明 authorization_response_iss_parameter_supported
	authMethods      []string
	challengeMethods []string // 非 nil 时写进 code_challenge_methods_supported
	challengeScope   string
	scopesSupported  []string
	expiresIn        int
	noRefreshToken   bool
	refreshFail      string // "" | "invalid_grant" | "503"
	refreshStarted   chan struct{}
	refreshBlock     chan struct{}

	// 记录
	hits      map[string]int
	codes     map[string]codeInfo
	refreshes map[string]bool
	tokenReqs []tokenReq
	registers []map[string]any
	revoked   []url.Values
	n         int
}

func newFakeAS(t *testing.T) *fakeAS {
	f := &fakeAS{
		prmMode: "insert", asMode: "rfc8414", expiresIn: 3600,
		hits: map[string]int{}, codes: map[string]codeInfo{}, refreshes: map[string]bool{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAS) mcpURL() string { return f.srv.URL + "/mcp" }

func (f *fakeAS) hitCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func (f *fakeAS) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.tokenReqs {
		if r.form.Get("grant_type") == "refresh_token" {
			n++
		}
	}
	return n
}

func (f *fakeAS) registered() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.registers...)
}

func (f *fakeAS) revokedForms() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.revoked...)
}

func (f *fakeAS) set(fn func(f *fakeAS)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

func (f *fakeAS) lastTokenReq() tokenReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenReqs[len(f.tokenReqs)-1]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.Path]++
	base := f.srv.URL
	f.mu.Unlock()
	switch r.URL.Path {
	case "/mcp":
		f.mu.Lock()
		h := `Bearer realm="mcp"`
		if f.prmMode == "header" {
			h += `, resource_metadata="` + base + `/custom/prm"`
		}
		if f.challengeScope != "" {
			h += `, scope="` + f.challengeScope + `"`
		}
		f.mu.Unlock()
		w.Header().Set("WWW-Authenticate", h)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	case "/custom/prm", "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource":
		f.mu.Lock()
		want := map[string]string{"header": "/custom/prm", "insert": "/.well-known/oauth-protected-resource/mcp",
			"root": "/.well-known/oauth-protected-resource"}[f.prmMode]
		servers := f.authServers
		if len(servers) == 0 {
			servers = []string{base}
		}
		meta := map[string]any{"resource": base + "/mcp", "authorization_servers": servers}
		if f.scopesSupported != nil {
			meta["scopes_supported"] = f.scopesSupported
		}
		f.mu.Unlock()
		if r.URL.Path != want {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, meta)
	case "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration":
		f.mu.Lock()
		mode := f.asMode
		meta := f.asMeta(base)
		f.mu.Unlock()
		if (mode == "oidc") != (r.URL.Path == "/.well-known/openid-configuration") {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, meta)
	case "/register":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.registers = append(f.registers, body)
		id := fmt.Sprintf("dcr-%d", len(f.registers))
		loopbackOnly := f.loopbackOnlyDCR
		f.mu.Unlock()
		if uris, _ := body["redirect_uris"].([]any); loopbackOnly {
			for _, u := range uris {
				if s, _ := u.(string); !strings.HasPrefix(s, "http://127.0.0.1:") {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri", "error_description": "not a valid scheme or host"})
					return
				}
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": id})
	case "/token":
		f.token(w, r)
	case "/revoke":
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAS) asMeta(base string) map[string]any {
	tokenEP := f.tokenEndpoint
	if tokenEP == "" {
		tokenEP = base + "/token"
	}
	meta := map[string]any{
		"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": tokenEP,
		"revocation_endpoint": base + "/revoke", "scopes_supported": []string{"openid", "everything"},
	}
	if !f.noDCR {
		meta["registration_endpoint"] = base + "/register"
	}
	if f.authMethods != nil {
		meta["token_endpoint_auth_methods_supported"] = f.authMethods
	}
	if f.challengeMethods != nil {
		meta["code_challenge_methods_supported"] = f.challengeMethods
	}
	if f.issSupported {
		meta["authorization_response_iss_parameter_supported"] = true
	}
	return meta
}

// callbackLink 扮演主人的浏览器同意后停在回调地址上：返回地址栏里的链接（iss 为空时不带）。
func (f *fakeAS) callbackLink(t *testing.T, a Authorization, iss string) string {
	t.Helper()
	code, state := f.approve(t, a.URL)
	q := url.Values{"code": {code}, "state": {state}}
	if iss != "" {
		q.Set("iss", iss)
	}
	return a.RedirectURI + "?" + q.Encode()
}

func (f *fakeAS) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	req := tokenReq{form: r.PostForm}
	req.user, req.pass, req.basic = r.BasicAuth()
	if req.basic {
		req.user, _ = url.QueryUnescape(req.user)
		req.pass, _ = url.QueryUnescape(req.pass)
	}
	clientID := r.PostForm.Get("client_id")
	if req.basic {
		clientID = req.user
	}
	f.mu.Lock()
	f.tokenReqs = append(f.tokenReqs, req)
	started, block, fail := f.refreshStarted, f.refreshBlock, f.refreshFail
	f.mu.Unlock()

	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		f.mu.Lock()
		ci, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || ci.clientID != clientID || ci.redirect != r.PostForm.Get("redirect_uri") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != ci.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		f.issue(w)
	case "refresh_token":
		if started != nil {
			started <- struct{}{}
		}
		if block != nil {
			<-block
		}
		switch fail {
		case "invalid_grant":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "revoked"})
			return
		case "503":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		f.mu.Lock()
		ok := f.refreshes[r.PostForm.Get("refresh_token")]
		delete(f.refreshes, r.PostForm.Get("refresh_token"))
		f.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		f.issue(w)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
	}
}

func (f *fakeAS) issue(w http.ResponseWriter) {
	f.mu.Lock()
	f.n++
	out := map[string]any{"access_token": fmt.Sprintf("at-%d", f.n), "token_type": "Bearer", "scope": "mcp:all"}
	if f.expiresIn > 0 {
		out["expires_in"] = f.expiresIn
	}
	if !f.noRefreshToken {
		rt := fmt.Sprintf("rt-%d", f.n)
		f.refreshes[rt] = true
		out["refresh_token"] = rt
	}
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// approve 扮演主人的浏览器在授权服务器同意：记下 PKCE challenge，返回授权码与 state。
func (f *fakeAS) approve(t *testing.T, authURL string) (code, state string) {
	t.Helper()
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	code = fmt.Sprintf("code-%d", f.n)
	f.codes[code] = codeInfo{challenge: q.Get("code_challenge"), clientID: q.Get("client_id"), redirect: q.Get("redirect_uri")}
	return code, q.Get("state")
}

type testEnv struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	box   *secrets.Box
	clock *testClock
	f     *fakeAS
	s     *Service
}

// templateDir 是迁移好的模板库目录（TestMain 建一次）：每个用例复制它，免得在 -race 下逐个用例重跑全部迁移。
var templateDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mcpauth-tmpl-")
	if err != nil {
		panic(err)
	}
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		panic(err)
	}
	if err := st.Close(); err != nil {
		panic(err)
	}
	templateDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func newTestEnv(t *testing.T, opts ...func(*fakeAS)) *testEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	entries, err := os.ReadDir(templateDir)
	require.NoError(t, err)
	for _, ent := range entries {
		b, err := os.ReadFile(filepath.Join(templateDir, ent.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, ent.Name()), b, 0o600))
	}
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	f := newFakeAS(t)
	for _, o := range opts {
		f.set(o)
	}
	e := &testEnv{t: t, ctx: ctx, st: st, box: box, clock: &testClock{t: time.UnixMilli(1_700_000_000_000)}, f: f}
	e.s = New(Config{Store: st, Box: box, PublicURL: testPublicURL, HTTP: f.srv.Client(), Now: e.clock.Now})
	return e
}

func (e *testEnv) canonical() string {
	u, err := agentcfg.MCPCanonical(e.f.mcpURL())
	require.NoError(e.t, err)
	return u
}

func (e *testEnv) key() string { return agentcfg.MCPRouteKey(e.canonical()) }

func (e *testEnv) spec() ServerSpec { return ServerSpec{URL: e.canonical()} }

// authorize 走完一次授权：BeginAuthorize → 假授权服务器同意 → FinishAuthorize。
func (e *testEnv) authorize(spec ServerSpec) string {
	e.t.Helper()
	au, err := e.s.BeginAuthorize(e.ctx, spec)
	require.NoError(e.t, err)
	code, state := e.f.approve(e.t, au.URL)
	key, err := e.s.FinishAuthorize(e.ctx, code, state, "")
	require.NoError(e.t, err)
	return key
}

func (e *testEnv) row() db.McpOauthCredential {
	e.t.Helper()
	row, err := e.st.Q.GetMcpOAuthCredentialByURL(e.ctx, e.canonical())
	require.NoError(e.t, err)
	return row
}

func (e *testEnv) refreshPlain() string {
	e.t.Helper()
	row := e.row()
	b, err := e.box.Open(aadRefresh(row.ID), row.RefreshEnc)
	require.NoError(e.t, err)
	return string(b)
}

func requireCode(t *testing.T, err error, code string, status int) {
	t.Helper()
	var e *Error
	require.True(t, errors.As(err, &e), "want *Error %s, got %v", code, err)
	require.Equal(t, code, e.Code, e.Message)
	if status != 0 {
		require.Equal(t, status, e.Status)
	}
}
