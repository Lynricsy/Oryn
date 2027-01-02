package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

func fakeomp(t *testing.T) string {
	t.Helper()
	bin, err := threadstest.FakeOmp()
	require.NoError(t, err)
	return bin
}

func TestMain(m *testing.M) { os.Exit(threadstest.Main(m)) }

type threadsEnv struct {
	t   *testing.T
	st  *store.Store
	svc *threads.Service
	srv *httptest.Server
	dir string
	// apiSrv 只由 newCoordEnv 与 newComputerREST 填上，coordSvc 只由 newCoordEnv 填上（进程内 REST 入口与 oryn 工具的测试用）。
	apiSrv   *api.Server
	coordSvc *coord.Service
}

func newThreadsEnv(t *testing.T) *threadsEnv {
	t.Helper()
	return newThreadsEnvWith(t, threads.Config{})
}

func newThreadsEnvWith(t *testing.T, threadCfg threads.Config) *threadsEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "data"))
	require.NoError(t, err)
	orbs, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=5")
	require.NoError(t, err)
	threadCfg.DataDir = filepath.Join(dir, "data")
	svc := threads.New(threadCfg, st, orbs)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		orbs.Close()
		svc.Close()
		_ = st.Close()
	})
	return &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir}
}

// putBlob 登记一个 blob 并写入其文件，返回 sha256。线程服务启动后的首轮回收会扫一遍 blob 目录、删掉没有行的文件；
// 产品代码在 blobMu 下发布文件与行，测试绕过了这把锁，所以必须先登记行再写文件，否则扫尾可能恰好落在
// 「文件已写、行未插」之间，把文件当孤儿删掉，之后的 GET 只能 404（blob file missing）。
func (e *threadsEnv) putBlob(t *testing.T, data []byte, mime string) string {
	t.Helper()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	require.NoError(t, e.st.Q.InsertBlob(context.Background(), db.InsertBlobParams{Sha256: sha, Size: int64(len(data)), Mime: mime, CreatedAt: 1}))
	path := filepath.Join(e.dir, "data", "blobs", sha[:2], sha)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return sha
}

func (e *threadsEnv) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestRecoverySettingsOwnerOnly(t *testing.T) {
	e := newThreadsEnv(t)
	require.NoError(t, e.st.Q.CreateOwner(t.Context(), db.CreateOwnerParams{DisplayName: "owner", UserHandle: []byte("a"), CreatedAt: 1}))
	require.NoError(t, e.svc.ConfigureRecovery(t.Context(), quota.New(quota.Config{})))
	router := api.NewRouter(&api.Server{Threads: &api.ThreadsDeps{Service: e.svc}})
	const settings = "/api/v1/settings/quota-recovery"
	const base = "/api/v1/threads/T-0193a1b2-0000-7000-8000-00000000a004/recovery/"
	do := func(p auth.Principal, method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), method, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	const enable = `{"enabled":true}`
	const disable = `{"enabled":false}`
	for _, p := range []auth.Principal{{Kind: auth.KindToken}, {Kind: auth.KindWeb, Recovery: true}, {Kind: auth.KindAssistant, ID: "bot"}, {Kind: auth.KindAssistant, ID: "coord"}, {Kind: auth.KindAssistant, ID: "thread"}} {
		do(p, "GET", settings, "", 403)
		do(p, "PUT", settings, enable, 403)
		for _, op := range []string{"role", "retry"} {
			do(p, "POST", base+op, "{}", 403)
		}
	}
	device := auth.Principal{Kind: auth.KindDevice}
	web := auth.Principal{Kind: auth.KindWeb}
	require.JSONEq(t, disable, do(device, "GET", settings, "", 200))
	do(web, "PUT", settings, "{}", 400)
	require.JSONEq(t, enable, do(web, "PUT", settings, enable, 200))
	require.JSONEq(t, enable, do(device, "GET", settings, "", 200))
	do(device, "POST", base+"role", `{"id":"r","revision":1,"role":"a","provider":"p","modelId":"m"}`, 400)
	do(device, "POST", base+"retry", `{"id":"r"}`, 400)
	require.JSONEq(t, disable, do(device, "PUT", settings, disable, 200))
	got, err := e.st.Reader().OwnerQuotaRecovery(t.Context())
	require.NoError(t, err)
	require.Zero(t, got)
}

func TestLoginRecoveryAPI(t *testing.T) {
	e := newThreadsEnvWith(t, threads.Config{RecoveryQuota: quota.New(quota.Config{})})
	router := api.NewRouter(&api.Server{Threads: &api.ThreadsDeps{Service: e.svc}})
	const id = "T-0193a1b2-0000-7000-8000-00000000a004"
	_, err := e.st.DB.Exec(`INSERT INTO threads(id,title,state_changed_at,session_dir,created_at,updated_at) VALUES (?,'待确认',1,'t',1,1)`, id)
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since) VALUES (?,'rec','m','f','lab','m','stopped','signed_out',1)`, id)
	require.NoError(t, err)
	req := func(p auth.Principal, body string, want int) string {
		t.Helper()
		method, url := "GET", "/api/v1/recovery/login?provider=lab"
		if body != "" {
			method, url = "POST", "/api/v1/recovery/login"
		}
		r := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), method, url, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	dev := auth.Principal{Kind: auth.KindDevice, ID: "dev_x"}
	const item = `{"threadId":"` + id + `","id":"rec","revision":2}`
	const yes = `{"provider":"lab","action":"continue","items":[` + item + `]}`
	for _, p := range []auth.Principal{{Kind: auth.KindAssistant}, {Kind: auth.KindWeb, Recovery: true}} {
		req(p, "", 403)
		req(p, yes, 403)
	}
	require.JSONEq(t, `[]`, req(dev, "", 200))
	e.svc.RecoveryCredentials("lab", false, true)
	var cards []apigen.LoginRecovery
	require.NoError(t, json.Unmarshal([]byte(req(dev, "", 200)), &cards))
	require.Len(t, cards, 1)
	require.Equal(t, "待确认", *cards[0].Title)
	req(dev, `{"provider":"lab","action":"continue","items":[`+item+`,`+item+`]}`, 400)
	req(dev, `{"provider":"lab","action":"dismiss","items":[]}`, 400)
	const changed = `[{"threadId":"` + id + `","status":"changed","reason":"recovery_changed"}]`
	require.JSONEq(t, changed, req(dev, `{"provider":"wrong","action":"continue","items":[`+item+`]}`, 200))
	require.JSONEq(t, `[{"threadId":"`+id+`","status":"continued"}]`, req(dev, yes, 200))
	require.JSONEq(t, changed, req(dev, yes, 200))
	require.JSONEq(t, `[]`, req(dev, "", 200))
}

func TestStopThreadRecovery(t *testing.T) {
	e := newThreadsEnvWith(t, threads.Config{RecoveryQuota: quota.New(quota.Config{})})
	router := api.NewRouter(&api.Server{Threads: &api.ThreadsDeps{Service: e.svc}})
	const id = "T-0193a1b2-0000-7000-8000-00000000a004"
	_, err := e.st.DB.Exec(`INSERT INTO threads(id,state_changed_at,session_dir,created_at,updated_at) VALUES (?,1,'t',1,1)`, id)
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,revision,file,entry_id,provider,model,phase,reason,since,due_at)
		VALUES (?,'r',2,'m','failed','lab','m','resuming','quota',1,2)`, id)
	require.NoError(t, err)
	stop := func(p auth.Principal, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), "POST", "/api/v1/threads/"+id+"/recovery/stop", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
		var e struct{ Code string }
		if want == 409 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e))
		}
		return e.Code
	}
	device := auth.Principal{Kind: auth.KindDevice, ID: "dev_x"}
	const valid = `{"id":"r","revision":2}`
	stop(auth.Principal{Kind: auth.KindAssistant}, valid, 403)
	stop(auth.Principal{Kind: auth.KindWeb, Recovery: true}, valid, 403)
	stop(device, `{"id":"r"}`, 400)
	require.Equal(t, "recovery_replaced", stop(device, `{"id":"old","revision":2}`, 409))
	require.Equal(t, "recovery_changed", stop(device, `{"id":"r","revision":1}`, 409))
	stop(device, valid, 204)
	require.Equal(t, "recovery_gone", stop(device, valid, 409))
	history, err := e.st.Reader().GetRecoveryCard(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "owner_stopped", history.Reason)
	require.Nil(t, history.DueAt)
	_, err = e.st.DB.Exec(`UPDATE thread_recoveries SET id='r2',revision=3,phase='resuming',reason='quota',due_at=2,sent_at=2 WHERE thread_id=?`, id)
	require.NoError(t, err)
	require.Equal(t, "recovery_sent", stop(device, `{"id":"r2","revision":3}`, 409))
	row, err := e.st.Reader().GetThreadRecovery(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "r2", row.ID)
}

func TestThreadsAPI(t *testing.T) {
	e := newThreadsEnv(t)

	code, _ := e.do("POST", "/api/v1/threads", map[string]any{"prompt": " ", "executor": map[string]any{"kind": "new_orb"}})
	assert.Equal(t, 400, code)
	code, _ = e.do("POST", "/api/v1/threads", map[string]any{"prompt": "x", "projectId": "prj_missing", "executor": map[string]any{"kind": "new_orb"}})
	assert.Equal(t, 404, code)

	code, body := e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "hello", "executor": map[string]any{"kind": "new_orb"}, "labels": []string{"a"}, "title": "我的线程",
	})
	require.Equal(t, 201, code, string(body))
	var env apigen.ThreadEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	th := env.Thread
	assert.Equal(t, apigen.ThreadState("provisioning"), th.State)
	assert.Equal(t, []string{"a"}, th.Labels)
	assert.Equal(t, apigen.ThreadTitleSource("user"), th.TitleSource)

	require.Eventually(t, func() bool {
		code, body := e.do("GET", "/api/v1/threads/"+th.ID, nil)
		var got apigen.Thread
		_ = json.Unmarshal(body, &got)
		return code == 200 && got.State == "idle" && got.LeafEntryID != nil
	}, 20*time.Second, 20*time.Millisecond)

	code, body = e.do("GET", "/api/v1/threads/"+th.ID+"/entries?limit=2", nil)
	require.Equal(t, 200, code)
	var page threads.EntryPage
	require.NoError(t, json.Unmarshal(body, &page))
	assert.Len(t, page.Entries, 2)
	assert.True(t, page.HasMore)
	code, body = e.do("GET", "/api/v1/threads/"+th.ID+"/entries?after=2", nil)
	require.Equal(t, 200, code)
	require.NoError(t, json.Unmarshal(body, &page))
	assert.False(t, page.HasMore)
	assert.EqualValues(t, 3, page.Entries[0].Seq)
	assert.Equal(t, 400, func() int { c, _ := e.do("GET", "/api/v1/threads/"+th.ID+"/entries?limit=501", nil); return c }())

	// PATCH：标签替换、归档、颜色清除
	code, body = e.do("PATCH", "/api/v1/threads/"+th.ID, map[string]any{"labels": []string{"b", "c"}, "color": "red", "pinned": true})
	require.Equal(t, 200, code, string(body))
	var got apigen.Thread
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, []string{"b", "c"}, got.Labels)
	require.NotNil(t, got.Color)
	assert.True(t, got.Pinned)
	code, body = e.do("PATCH", "/api/v1/threads/"+th.ID, map[string]any{"color": "", "archived": true, "title": "新名字"})
	require.Equal(t, 200, code)
	got = apigen.Thread{}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Nil(t, got.Color)
	assert.NotNil(t, got.ArchivedAt)
	assert.Equal(t, "新名字", got.Title)

	var list apigen.ThreadList
	_, body = e.do("GET", "/api/v1/threads", nil)
	require.NoError(t, json.Unmarshal(body, &list))
	assert.Empty(t, list.Threads, "缺省只列未归档")
	_, body = e.do("GET", "/api/v1/threads?archived=true&q=%E6%96%B0", nil)
	require.NoError(t, json.Unmarshal(body, &list))
	assert.Len(t, list.Threads, 1)
	_, body = e.do("GET", "/api/v1/threads?archived=true&project=none&q=c", nil)
	require.NoError(t, json.Unmarshal(body, &list))
	assert.Len(t, list.Threads, 1, "q 也匹配标签")

	code, _ = e.do("POST", "/api/v1/threads/"+th.ID+"/wake", nil)
	assert.Equal(t, 202, code)
	code, _ = e.do("POST", "/api/v1/threads/"+th.ID+"/fork", map[string]any{"env": "bogus"})
	assert.Equal(t, 400, code)

	// 挂到已有 orb
	code, body = e.do("POST", "/api/v1/threads", map[string]any{"prompt": "again", "executor": map[string]any{"kind": "orb", "orbId": *th.OrbID}})
	require.Equal(t, 201, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, *th.OrbID, *env.Thread.OrbID)

	code, _ = e.do("DELETE", "/api/v1/threads/"+th.ID, nil)
	assert.Equal(t, 204, code)
	code, _ = e.do("GET", "/api/v1/threads/"+th.ID, nil)
	assert.Equal(t, 404, code)
}

func TestGetBlob(t *testing.T) {
	e := newThreadsEnv(t)
	data := []byte("\x89PNG\r\n\x1a\nfake image")
	sum := sha256.Sum256(data)
	code, _ := e.do("GET", "/api/v1/blobs/"+hex.EncodeToString(sum[:]), nil)
	assert.Equal(t, 404, code)

	sha := e.putBlob(t, data, "image/png")
	resp, err := http.Get(e.srv.URL + "/api/v1/blobs/" + sha)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, data, b)
	assert.Equal(t, "image/png", resp.Header.Get("Content-Type"))
	assert.Contains(t, resp.Header.Get("Cache-Control"), "immutable")
}

// F7：私有 blob 与公开 blob、/f 同一白名单——安全栅格图片内联，探测为 text/html、SVG 等一律附件下载。
func TestGetBlobContentTypeWhitelist(t *testing.T) {
	e := newThreadsEnv(t)
	cases := []struct {
		mime, ctype, disp string
	}{
		{"image/png", "image/png", "inline"},
		{"IMAGE/JPEG; q=1", "image/jpeg", "inline"},
		{"text/html; charset=utf-8", "application/octet-stream", "attachment"},
		{"image/svg+xml", "application/octet-stream", "attachment"},
		{"", "application/octet-stream", "attachment"},
	}
	for i, c := range cases {
		data := []byte(fmt.Sprintf("blob %d", i))
		sha := e.putBlob(t, data, c.mime)
		resp, err := http.Get(e.srv.URL + "/api/v1/blobs/" + sha)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode, c.mime)
		assert.Equal(t, data, b)
		assert.Equal(t, c.ctype, resp.Header.Get("Content-Type"), c.mime)
		assert.Equal(t, c.disp, resp.Header.Get("Content-Disposition"), c.mime)
		assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
		assert.Equal(t, "sandbox", resp.Header.Get("Content-Security-Policy"))
	}
}
