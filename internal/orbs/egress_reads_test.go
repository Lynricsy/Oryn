package orbs

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// modelEnv 是一条完整的模型请求路径：真实的密钥库、omp-home、策略生成与出站代理，上游是假模型端。
type modelEnv struct {
	*linkedStore
	reads *storetest.Reads
	vault *secrets.Vault
	setup *DefaultSetup
	home  *agentcfg.Home
	keyID string
	hits  atomic.Int64
}

func newModelEnv(t *testing.T) *modelEnv {
	t.Helper()
	ctx := context.Background()
	e := &modelEnv{linkedStore: newLinkedStore(t)}
	e.reads = storetest.WatchReads(e.st)
	dir := t.TempDir()
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	e.vault = secrets.NewVault(e.st, box)
	home, err := agentcfg.NewHome(dir)
	require.NoError(t, err)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if assert.Equal(t, "Bearer sk-gateway-0123456789abcdef", r.Header.Get("Authorization")) {
			e.hits.Add(1)
		}
	}))
	t.Cleanup(up.Close)
	prev := http.DefaultTransport
	tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
	}}
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = prev; tr.CloseIdleConnections() })
	e.putKey()
	_, err = e.vault.Put(ctx, "PX", secrets.ModeProxy, "proxy-secret", []string{"api.example.com"})
	require.NoError(t, err)
	_, err = home.Put(ctx, agentcfg.ModelsFile, []byte("providers:\n  gw:\n    apiKey: ${oryn:secret:omp/models/gw/apiKey}\n"+
		"    baseUrl: http://llm.example.com/v1\n    headers:\n      X-Org: ${oryn:secret:PX}\n"), 0, e.vault)
	require.NoError(t, err)
	e.home = home
	e.setup = &DefaultSetup{Store: e.st, Vault: e.vault, Home: home, PublicURL: "https://oryn.example.com"}
	return e
}

func (e *modelEnv) putKey() {
	e.t.Helper()
	m, err := e.vault.Put(context.Background(), "omp/models/gw/apiKey", secrets.ModeProxy, "sk-gateway-0123456789abcdef", []string{"llm.example.com"})
	require.NoError(e.t, err)
	e.keyID = m.ID
}

// cold 返回一个没有策略缓存的服务（控制面刚重启）。
func (e *modelEnv) cold() *Service {
	return &Service{st: e.st, secrets: e.vault, setup: e.setup, policies: map[string]egress.Policy{}}
}

// post 以 orb 的身份发一次模型请求，返回状态码与错误码。
func (e *modelEnv) post(s *Service, orbID string) (int, string) {
	e.t.Helper()
	req := httptest.NewRequest("POST", "/llm/gw/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+agentcfg.Placeholder(e.keyID))
	rec := httptest.NewRecorder()
	egress.NewHandler(orbID, egressResolver{s: s, orbID: orbID}).ServeHTTP(rec, req)
	assert.NotContains(e.t, rec.Body.String(), "sk-gateway")
	var body struct{ Error struct{ Code string } }
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Error.Code
}

// 模型请求路径上的每一次读库单独超时、单独被占用（SQLITE_BUSY）：都回可重试的 503、不发往上游；下一次请求照常成功，上游只收到一次，出站策略也没有
// 因为那次失败而缺东西。覆盖工作 orb（挂着关联仓库）、不可信 orb、协调宿主与 runner，策略有无缓存。
func TestModelRequestEachReadFails(t *testing.T) {
	ctx := context.Background()
	e := newModelEnv(t)
	main := e.project("main", repoURL("https://gitlab.com/team/app"))
	core := e.project("core", repoURL("https://gitlab.com/team/core"))
	require.NoError(t, e.st.Q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{ProjectID: main, LinkedProjectID: core, MountName: "core", Now: 1}))
	setAllow(t, ctx, e.st.Q, main, []UntrustedCredential{{Kind: UntrustedProxySecret, Name: "PX"}})
	orbs := map[string]string{}
	for _, kind := range []string{"work", "untrusted", "coordinator", "runner"} {
		orbs[kind] = e.orb(main)
	}
	e.mount(orbs["work"], core, "core")
	e.exec(`UPDATE orbs SET untrusted = 1 WHERE id = ?`, orbs["untrusted"])
	e.exec(`UPDATE orbs SET coordinator = 1, project_id = NULL WHERE id = ?`, orbs["coordinator"])
	e.exec(`UPDATE orbs SET kind = ?, project_id = NULL WHERE id = ?`, KindRunner, orbs["runner"])

	run := func(kind, id, fault string) {
		t.Helper()
		kind += "/" + fault
		warm := e.cold()
		e.reads.Reset(-1)
		status, code := e.post(warm, id)
		require.Equal(t, http.StatusOK, status, "%s：%s", kind, code)
		coldReads := e.reads.Names()
		want := warm.policies[id]
		require.Greater(t, len(coldReads), 3, kind)
		e.reads.Reset(-1)
		_, _ = e.post(warm, id)
		assert.Equal(t, []string{"GetSecret"}, e.reads.Names(), "%s：有策略缓存时只读密钥", kind)

		try := func(s *Service, i int, name string) {
			t.Helper()
			e.hits.Store(0)
			e.reads.Reset(i)
			status, code := e.post(s, id)
			assert.Equal(t, http.StatusServiceUnavailable, status, "%s：第 %d 次读库 %s 超时", kind, i, name)
			assert.Equal(t, egress.CodeStoreBusy, code, "%s：第 %d 次读库 %s 超时", kind, i, name)
			assert.Zero(t, e.hits.Load(), "%s：%s 超时时不发往上游", kind, name)
			e.reads.Reset(-1)
			status, _ = e.post(s, id)
			assert.Equal(t, http.StatusOK, status, "%s：%s 恢复后", kind, name)
			assert.EqualValues(t, 1, e.hits.Load(), "%s：%s 恢复后只发一次", kind, name)
			assert.Equal(t, want, s.policies[id], "%s：%s 超时没有留下残缺的策略", kind, name)
		}
		for i, name := range coldReads {
			try(e.cold(), i, name)
		}
		try(warm, 0, "GetSecret")
	}
	for kind, id := range orbs {
		run(kind, id, "超时")
	}
	e.reads.Busy(t)
	for kind, id := range orbs {
		run(kind, id, "被占用")
	}
}

// 没有配置过、已经撤掉（停用）的模型服务：明确回 404（omp 不重试）并提示去设置，不发往上游。撤掉时环境没连着、下发不到，
// 或者生成参数时读库失败，旧策略都不能继续放行。
func TestModelRequestWithdrawnProvider(t *testing.T) {
	ctx := context.Background()
	e := newModelEnv(t)
	id := e.orb(e.project("main", nil))
	orb, err := e.st.Q.GetOrb(ctx, id)
	require.NoError(t, err)
	refused := func(when string, s *Service) {
		t.Helper()
		e.hits.Store(0)
		status, code := e.post(s, id)
		assert.Equal(t, http.StatusNotFound, status, when)
		assert.Equal(t, egress.CodeModelMissing, code, when)
		assert.Zero(t, e.hits.Load(), when)
	}
	models := func(key string) {
		t.Helper()
		_, err := e.home.Put(ctx, agentcfg.ModelsFile, []byte("providers:\n  "+key+":\n    apiKey: ${oryn:secret:omp/models/"+key+"/apiKey}\n    baseUrl: http://llm.example.com/v1\n"), 0, e.vault)
		require.NoError(t, err)
	}
	_, err = e.vault.Put(ctx, "omp/models/other/apiKey", secrets.ModeProxy, "sk-other-0123456789abcdef", nil)
	require.NoError(t, err)
	warm := func() *Service {
		t.Helper()
		models("gw")
		s := e.cold()
		require.NoError(t, s.EnableOmpApply(OmpApplyConfig{Home: e.home, Dir: t.TempDir(), Debounce: time.Hour}))
		status, _ := e.post(s, id)
		require.Equal(t, http.StatusOK, status)
		return s
	}

	s := warm()
	models("other")
	refused("撤掉后控制面重启", e.cold())
	_, err = s.ApplyOmpHome(ctx)
	require.NoError(t, err)
	refused("撤掉时环境没连着", s)

	s = warm()
	models("other")
	assert.False(t, s.applyOrb(ctx, orb).OK)
	refused("撤掉后下发失败", s)

	s = warm()
	models("other")
	e.reads.Reset(0)
	assert.False(t, s.applyOrb(ctx, orb).OK)
	e.reads.Reset(-1)
	refused("撤掉后生成参数时读库失败", s)

	require.NoError(t, e.home.Delete(agentcfg.ModelsFile))
	refused("从没配置过模型", e.cold())
}

// 取密钥的确定结论不当成临时故障：已删除与解不开都回 403（omp 不重试），重新填写后恢复；库本身读不了（sqlite 报错，
// 而不是超时）仍是 503。策略有无缓存都一样。
func TestModelRequestSecretVerdicts(t *testing.T) {
	ctx := context.Background()
	e := newModelEnv(t)
	id := e.orb(e.project("main", nil))
	warm := e.cold()
	check := func(when string, status int, code string) {
		t.Helper()
		for name, s := range map[string]*Service{"有缓存": warm, "无缓存": e.cold()} {
			gotStatus, gotCode := e.post(s, id)
			assert.Equal(t, status, gotStatus, "%s（%s）", when, name)
			assert.Equal(t, code, gotCode, "%s（%s）", when, name)
		}
	}
	check("正常", http.StatusOK, "")
	e.exec(`UPDATE secrets SET value_enc = x'00' WHERE id = ?`, e.keyID)
	check("解不开", http.StatusForbidden, egress.CodeSecretUnreadable)
	e.putKey()
	check("重新填写", http.StatusOK, "")
	restore := storetest.Break(t, e.st, "secrets")
	check("读不了密钥表", http.StatusServiceUnavailable, egress.CodeStoreBusy)
	restore()
	check("读库恢复", http.StatusOK, "")
	_, err := e.vault.Delete(ctx, "omp/models/gw/apiKey")
	require.NoError(t, err)
	check("已删除", http.StatusForbidden, egress.CodeSecretMissing)
}
