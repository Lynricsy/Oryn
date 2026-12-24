package orbs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	// hosts 是各上游主机收到的请求数（主机 → *atomic.Int64）；stream 非空时由它写应答
	hosts  sync.Map
	stream func(http.ResponseWriter)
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
		want := "Bearer sk-gateway-0123456789abcdef"
		if r.Host != "llm.example.com" {
			want = "Bearer sk-" + strings.TrimSuffix(strings.TrimSuffix(r.Host, ".example.com"), "2")
		}
		if assert.Equal(t, want, r.Header.Get("Authorization")) {
			e.hits.Add(1)
		}
		n, _ := e.hosts.LoadOrStore(r.Host, &atomic.Int64{})
		n.(*atomic.Int64).Add(1)
		if e.stream != nil {
			e.stream(w)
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

// saveModels 写入 models.yml 并像保存接口那样安排下发；providers 是 provider 键 → 它的 YAML 内容（空串 = 用自己的密钥与
// <键>.example.com）。
func (e *modelEnv) saveModels(s *Service, providers map[string]string) {
	e.t.Helper()
	ctx := context.Background()
	doc := "providers: {}\n"
	if len(providers) > 0 {
		doc = "providers:\n"
	}
	for key, body := range providers {
		if body == "" {
			_, err := e.vault.Put(ctx, "omp/models/"+key+"/apiKey", secrets.ModeProxy, "sk-"+key, nil)
			require.NoError(e.t, err)
			body = "{apiKey: \"${oryn:secret:omp/models/" + key + "/apiKey}\", baseUrl: \"http://" + key + ".example.com/v1\"}"
		}
		doc += "  " + key + ": " + body + "\n"
	}
	_, err := e.home.Put(ctx, agentcfg.ModelsFile, []byte(doc), 0, e.vault)
	require.NoError(e.t, err)
	s.ScheduleOmpApply("")
}

// ask 以 orb 的身份请求 provider key，返回状态码、错误码与说明，以及这次各上游主机收到的请求数。
func (e *modelEnv) ask(s *Service, orbID, key string) (status int, code, msg string, got map[string]int) {
	e.t.Helper()
	id, _, err := e.vault.Lookup("omp/models/" + key + "/apiKey")
	if err != nil {
		id = "sec_gone"
	}
	e.hosts.Clear()
	req := httptest.NewRequest("POST", "/llm/"+key+"/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+agentcfg.Placeholder(id))
	rec := httptest.NewRecorder()
	egress.NewHandler(orbID, egressResolver{s: s, orbID: orbID}).ServeHTTP(rec, req)
	var body struct {
		Error struct{ Code, Message string }
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	got = map[string]int{}
	e.hosts.Range(func(k, v any) bool { got[k.(string)] = int(v.(*atomic.Int64).Load()); return true })
	return rec.Code, body.Error.Code, body.Error.Message, got
}

// kinds 建四种环境各一台，返回种类 → orb id。
func (e *modelEnv) kinds() map[string]string {
	e.t.Helper()
	prj := e.project("kinds", nil)
	out := map[string]string{}
	for _, kind := range []string{"work", "untrusted", "coordinator", "runner"} {
		out[kind] = e.orb(prj)
	}
	e.exec(`UPDATE orbs SET untrusted = 1 WHERE id = ?`, out["untrusted"])
	e.exec(`UPDATE orbs SET coordinator = 1, project_id = NULL WHERE id = ?`, out["coordinator"])
	e.exec(`UPDATE orbs SET kind = ?, project_id = NULL WHERE id = ?`, KindRunner, out["runner"])
	return out
}

// 写错一个模型服务只影响它自己，撤掉与改掉的服务立即停止放行，与别处是否写错、环境是否连着、下发是否成功、控制面有没有
// 重启都无关。四种环境各走一遍；测试里的环境都没有 link，下发必定失败。
func TestModelConfigMistakeIsolated(t *testing.T) {
	ctx := context.Background()
	e := newModelEnv(t)
	orbs := e.kinds()
	mistakes := map[string]struct{ body, code, reason string }{
		"密钥不存在":  {`{apiKey: "${oryn:secret:omp/models/b/apiKey}", baseUrl: "http://b.example.com/v1"}`, egress.CodeSecretMissing, "没有配置"},
		"地址无效":   {`{apiKey: "${oryn:secret:omp/models/b/apiKey}", baseUrl: "b.example.com"}`, egress.CodeModelInvalid, "网址"},
		"请求头密钥":  {`{apiKey: K, baseUrl: "http://b.example.com/v1", headers: {X-Org: "${oryn:secret:NOPE}"}}`, egress.CodeSecretMissing, "没有配置"},
		"模型条目地址": {`{apiKey: K, baseUrl: "http://b.example.com/v1", models: [{id: m, baseUrl: "::"}]}`, egress.CodeModelInvalid, "网址"},
		"结构错误":   {`{apiKey: K, baseUrl: "http://b.example.com/v1", api: zz, models: [{id: m}]}`, egress.CodeModelInvalid, "api: must be"},
	}
	// Core 对 b 的 api 报错（原文见 modelcat 的用例）
	e.home.SetModelsCheck(func(models []byte) []string {
		if bytes.Contains(models, []byte("zz")) {
			return []string{`providers.b.api: must be "openai-completions" (was "zz")`}
		}
		return nil
	})
	for name, m := range mistakes {
		for kind, id := range orbs {
			when := name + "/" + kind
			if m.code == egress.CodeModelInvalid {
				_, err := e.vault.Put(ctx, "omp/models/b/apiKey", secrets.ModeProxy, "sk-b", nil)
				require.NoError(t, err)
			}
			s := e.cold()
			require.NoError(t, s.EnableOmpApply(OmpApplyConfig{Home: e.home, Dir: t.TempDir(), Debounce: time.Hour}))
			e.saveModels(s, map[string]string{"a": "", "b": "", "c": ""})
			for _, key := range []string{"a", "b", "c"} {
				status, code, _, got := e.ask(s, id, key)
				require.Equal(t, http.StatusOK, status, "%s：%s %s", when, key, code)
				require.Equal(t, map[string]int{key + ".example.com": 1}, got, when)
			}

			// 同一次保存：撤掉 a、写错 b、c 不变
			if m.code == egress.CodeSecretMissing {
				_, err := e.vault.Delete(ctx, "omp/models/b/apiKey")
				require.NoError(t, err)
			}
			check := func(when string, s *Service) {
				t.Helper()
				status, code, _, got := e.ask(s, id, "a")
				assert.Equal(t, http.StatusNotFound, status, when)
				assert.Equal(t, egress.CodeModelMissing, code, when)
				assert.Empty(t, got, "%s：撤掉的服务收到了请求", when)
				status, code, msg, got := e.ask(s, id, "b")
				assert.Equal(t, http.StatusForbidden, status, when)
				assert.Equal(t, m.code, code, when)
				assert.Contains(t, msg, m.reason, when)
				assert.Empty(t, got, "%s：写错的服务收到了请求", when)
				status, code, _, got = e.ask(s, id, "c")
				assert.Equal(t, http.StatusOK, status, "%s：%s", when, code)
				assert.Equal(t, map[string]int{"c.example.com": 1}, got, when)
			}
			e.saveModels(s, map[string]string{"b": m.body, "c": ""})
			check(when+"：没连着", s)
			orb, err := e.st.Q.GetOrb(ctx, id)
			require.NoError(t, err)
			assert.False(t, s.applyOrb(ctx, orb).OK)
			check(when+"：下发失败", s)
			check(when+"：保存后重启", e.cold())

			// 改掉 a 的地址，b 仍写错：旧地址收不到
			e.saveModels(s, map[string]string{"a": "", "b": m.body})
			_, _, _, _ = e.ask(s, id, "a")
			e.saveModels(s, map[string]string{"a": `{apiKey: "${oryn:secret:omp/models/a/apiKey}", baseUrl: "http://a2.example.com/v1"}`, "b": m.body})
			status, code, _, got := e.ask(s, id, "a")
			assert.Equal(t, http.StatusOK, status, "%s：%s", when, code)
			assert.Equal(t, map[string]int{"a2.example.com": 1}, got, "%s：改地址", when)

			// 改正 b：不重启就恢复
			e.saveModels(s, map[string]string{"b": ""})
			status, code, _, got = e.ask(s, id, "b")
			assert.Equal(t, http.StatusOK, status, "%s：%s", when, code)
			assert.Equal(t, map[string]int{"b.example.com": 1}, got, "%s：改正", when)
		}
	}
}

// 没有配置过模型服务：明确拒绝。项目或全局的环境变量密钥解不开时不能下发参数，但模型请求照常。
func TestModelRequestWithoutProvider(t *testing.T) {
	ctx := context.Background()
	e := newModelEnv(t)
	id := e.orb(e.project("main", nil))
	s := e.cold()
	e.saveModels(s, map[string]string{"c": ""})
	m, err := e.vault.Put(ctx, "SOME_ENV", secrets.ModeEnv, "v", nil)
	require.NoError(t, err)
	e.exec(`UPDATE secrets SET value_enc = x'00' WHERE id = ?`, m.ID)
	orb, err := e.st.Q.GetOrb(ctx, id)
	require.NoError(t, err)
	_, err = e.setup.Plan(ctx, orb)
	require.ErrorIs(t, err, secrets.ErrUnreadable)
	status, code, _, _ := e.ask(e.cold(), id, "c")
	assert.Equal(t, http.StatusOK, status, code)

	require.NoError(t, e.home.Delete(agentcfg.ModelsFile))
	s.ScheduleOmpApply("")
	status, code, _, got := e.ask(s, id, "c")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, egress.CodeModelMissing, code)
	assert.Empty(t, got)
}

// 应答正在流式返回时撤掉这个模型服务：已经发出的那一次照常收完，之后的请求被拒绝。
func TestModelWithdrawnMidStream(t *testing.T) {
	e := newModelEnv(t)
	id := e.orb(e.project("main", nil))
	s := e.cold()
	e.saveModels(s, map[string]string{"a": ""})
	started, resume := make(chan struct{}), make(chan struct{})
	e.stream = func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, "前半")
		_ = http.NewResponseController(w).Flush()
		close(started)
		<-resume
		_, _ = io.WriteString(w, "后半")
	}
	keyID, _, err := e.vault.Lookup("omp/models/a/apiKey")
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "/llm/a/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+agentcfg.Placeholder(keyID))
	rec, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		egress.NewHandler(id, egressResolver{s: s, orbID: id}).ServeHTTP(rec, req)
	}()
	<-started
	e.saveModels(s, nil)
	status, code, _, got := e.ask(s, id, "a")
	assert.Equal(t, http.StatusNotFound, status, code)
	assert.Empty(t, got)
	close(resume)
	<-done
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "前半后半", rec.Body.String())
}
