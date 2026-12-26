package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// msgAttachments 是线程服务的附件桩：投递时记下附件 id，返回放在 orb 内固定路径的附件。
type msgAttachments struct {
	mu        sync.Mutex
	delivered [][]string
}

func (a *msgAttachments) Check(context.Context, []string) error                 { return nil }
func (a *msgAttachments) Restore(context.Context, string, string, string) error { return nil }

func (a *msgAttachments) BindTx(context.Context, *db.Queries, string, []string) error { return nil }
func (a *msgAttachments) Revoke(context.Context, string, string, []string) error      { return nil }
func (a *msgAttachments) DeleteThread(context.Context, string) error                  { return nil }
func (a *msgAttachments) Deliver(_ context.Context, _, threadID string, ids []string) ([]threads.DeliveredAttachment, error) {
	a.mu.Lock()
	a.delivered = append(a.delivered, append([]string(nil), ids...))
	a.mu.Unlock()
	out := make([]threads.DeliveredAttachment, len(ids))
	for i, id := range ids {
		out[i] = threads.DeliveredAttachment{ID: id, Name: "shot.png", Mime: "image/png", Size: 3,
			Path: "/home/user/.oryn/attachments/" + threadID + "/" + id + "/shot.png"}
	}
	return out, nil
}

func (a *msgAttachments) calls() [][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([][]string(nil), a.delivered...)
}

// msgEnv 是 postThreadMessage 的测试环境：真实鉴权中间件（含令牌闸门）、真实线程服务（fakeomp，回合按 externalScript
// 把提示词写成 user 条目）、协调宿主（全局助手与 Space）与文件库；主人以设备令牌调用。
type msgEnv struct {
	*h2Env
	ctx  context.Context
	th   *threads.Service
	orbs *threadstest.Orbs
	lib  *library.Service
	att  *msgAttachments
	dev  h2Cred
}

func newMessagesEnv(t *testing.T) *msgEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	st, err := store.Open(ctx, data)
	require.NoError(t, err)
	script := filepath.Join(dir, "script.jsonl")
	require.NoError(t, os.WriteFile(script, []byte(externalScript), 0o600))
	o, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=5", "FAKEOMP_SCRIPT="+script)
	require.NoError(t, err)
	o.SetFeature("coordinator", true)
	th := threads.New(threads.Config{DataDir: data}, st, o)
	att := &msgAttachments{}
	th.SetAttachments(att)
	sched := schedule.New(schedule.Config{}, st, th, nopCoordOrbs{}, nopCoordNotifier{})
	host := &coordHost{}
	c := coord.New(coord.Config{PublicURL: h2PublicURL}, st, th, nil, host, sched)
	th.SetCoordinator(c)
	lib, err := library.New(st, data, nil)
	require.NoError(t, err)
	th.SetLibrary(library.ThreadFiles{S: lib})
	_, err = o.Create(ctx, threads.OrbCreate{Coordinator: true})
	require.NoError(t, err)

	svc, err := auth.NewService(st, dir, h2PublicURL)
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, data
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Auth = &api.AuthDeps{Service: svc, Tickets: auth.NewTickets()}
	s.Threads = &api.ThreadsDeps{Service: th}
	s.Coord = &api.CoordDeps{Service: c, Host: host}
	s.Library = &api.LibraryDeps{Service: lib}
	e := &h2Env{t: t, st: st, dataDir: dir, svc: svc, tickets: s.Auth.Tickets}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		e.srv.Close()
		o.Close()
		th.Close()
		_ = st.Close()
	})
	_, dev, err := auth.CreateDevice(ctx, st, "phone", "mobile", "ios")
	require.NoError(t, err)
	return &msgEnv{h2Env: e, ctx: ctx, th: th, orbs: o, lib: lib, att: att, dev: bearer(dev)}
}

// post 调 postThreadMessage。
func (e *msgEnv) post(cred h2Cred, threadID string, body map[string]any) h2Resp {
	e.t.Helper()
	return e.do("POST", "/api/v1/threads/"+threadID+"/messages", cred, body)
}

// workThread 以设备令牌建工作线程并等首条提示词的回合结束。
func (e *msgEnv) workThread() string {
	e.t.Helper()
	r := e.do("POST", "/api/v1/threads", e.dev, map[string]any{"prompt": "first", "executor": map[string]any{"kind": "new_orb"}})
	require.Equal(e.t, http.StatusCreated, r.status, string(r.body))
	var env apigen.ThreadEnvelope
	r.json(e.t, &env)
	e.waitUserTexts(env.Thread.ID, 1)
	return env.Thread.ID
}

// userTexts 返回线程主会话里全部 user 消息的文本。
func (e *msgEnv) userTexts(threadID string) []string {
	e.t.Helper()
	page, err := e.th.Entries(e.ctx, threadID, 0, 500)
	require.NoError(e.t, err)
	var out []string
	for _, en := range page.Entries {
		var p struct {
			Message struct {
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if en.Type != "message" || json.Unmarshal(en.Payload, &p) != nil || p.Message.Role != "user" {
			continue
		}
		for _, c := range p.Message.Content {
			if c.Type == "text" {
				out = append(out, c.Text)
			}
		}
	}
	return out
}

// waitUserTexts 等到线程有 n 条 user 消息，返回它们。
func (e *msgEnv) waitUserTexts(threadID string, n int) []string {
	e.t.Helper()
	var got []string
	require.Eventually(e.t, func() bool {
		got = e.userTexts(threadID)
		return len(got) >= n
	}, 20*time.Second, 20*time.Millisecond, "thread %s: user messages %v, want %d", threadID, got, n)
	return got
}

// M52 S3.2：同一 key 发两次只投递一次；工作线程带附件成功（附件块在消息末尾）；工作线程带 files、/ 开头、key 不合法 → 400；
// 线程不存在 → 404；归档 → 409；访问令牌被令牌闸门拒绝；没有凭据 → 401。
func TestPostThreadMessageWork(t *testing.T) {
	e := newMessagesEnv(t)
	id := e.workThread()

	body := map[string]any{"message": "看看这张图", "key": "share-0001", "attachments": []string{"att_01JZ0000000000000000000001"}}
	for range 2 {
		r := e.post(e.dev, id, body)
		require.Equal(t, http.StatusAccepted, r.status, string(r.body))
		var acc apigen.ThreadMessageAccepted
		r.json(t, &acc)
		assert.Equal(t, apigen.ThreadMessageAccepted{ThreadID: id, Queued: true}, acc)
	}
	// 再发一条不同 key 的：队列按受理顺序下发，它出现时重复的那条若被下发必然已在它前面
	r := e.post(e.dev, id, map[string]any{"message": "again", "key": "share-0002"})
	require.Equal(t, http.StatusAccepted, r.status, string(r.body))
	got := e.waitUserTexts(id, 3)
	require.Len(t, got, 3, "同一个 key 只投递一次")
	assert.True(t, strings.HasPrefix(got[1], "看看这张图"), got[1])
	assert.Contains(t, got[1], "<oryn-attachments>")
	assert.Contains(t, got[1], "/att_01JZ0000000000000000000001/shot.png")
	assert.Equal(t, "again", got[2])
	assert.Equal(t, [][]string{{"att_01JZ0000000000000000000001"}}, e.att.calls())

	// 扩展没等到结果时，网页用分享 id 核对收到过没有（WS cmd 的 check），不下发
	check := json.RawMessage(`{"type":"prompt","message":""}`)
	var res json.RawMessage
	require.NoError(t, e.th.CheckCommand(e.ctx, id, "share-0001", check, func(r json.RawMessage) { res = r }))
	assert.Contains(t, string(res), `"success":true`)
	var te *threads.Error
	require.ErrorAs(t, e.th.CheckCommand(e.ctx, id, "share-none", check, func(json.RawMessage) {}), &te)
	assert.Equal(t, threads.CodeSendNotReceived, te.Code)

	for _, c := range []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"工作线程不收文件库", map[string]any{"message": "x", "key": "share-0003", "files": []string{"afl_01JZ0000000000000000000001"}}, 400, "invalid"},
		{"斜杠命令", map[string]any{"message": "/model gpt", "key": "share-0004"}, 400, "invalid_request"},
		{"空消息", map[string]any{"message": "  ", "key": "share-0005"}, 400, "invalid_request"},
		{"缺 key", map[string]any{"message": "x"}, 400, "invalid_request"},
		{"key 太短", map[string]any{"message": "x", "key": "short"}, 400, "invalid_request"},
	} {
		r := e.post(e.dev, id, c.body)
		assert.Equal(t, c.status, r.status, "%s: %s", c.name, r.body)
		assert.Equal(t, c.code, r.code(t), c.name)
	}

	r = e.post(e.dev, "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab", map[string]any{"message": "x", "key": "share-0006"})
	assert.Equal(t, http.StatusNotFound, r.status, string(r.body))

	// 访问令牌：令牌闸门在处理器之前拒绝（白名单只有对外线程 API）
	_, secret, err := e.svc.CreateAccessToken(e.ctx, auth.AccessTokenInput{Name: "ci", Scopes: extScopes, ExpiresIn: auth.AccessTokenDefaultTTL})
	require.NoError(t, err)
	r = e.post(bearer(secret), id, map[string]any{"message": "x", "key": "share-0007"})
	assert.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Equal(t, "token_forbidden", r.code(t))
	r = e.post(h2Cred{}, id, map[string]any{"message": "x", "key": "share-0008"})
	assert.Equal(t, http.StatusUnauthorized, r.status, string(r.body))

	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET archived_at = 5 WHERE id = ?`, id)
	require.NoError(t, err)
	r = e.post(e.dev, id, map[string]any{"message": "x", "key": "share-0009"})
	assert.Equal(t, http.StatusConflict, r.status, string(r.body))
	assert.Equal(t, "archived", r.code(t))
	assert.Len(t, e.userTexts(id), 3, "被拒的请求都没有投递")
}

// M52 S3.2：全局助手与 Space 的协调对话带 files 成功（消息末尾是文件库沙箱路径的附件块）；带 attachments → 400 coordinator_restricted。
func TestPostThreadMessageCoordinator(t *testing.T) {
	e := newMessagesEnv(t)

	r := e.do("POST", "/api/v1/assistant/conversations", e.dev, nil)
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	var asst apigen.ThreadEnvelope
	r.json(t, &asst)
	r = e.do("POST", "/api/v1/spaces", e.dev, map[string]any{"name": "Alpha"})
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	var sp apigen.Space
	r.json(t, &sp)

	for i, threadID := range []string{asst.Thread.ID, sp.ThreadID} {
		f, err := e.lib.Upload(e.ctx, "brief.txt", "", strings.NewReader("brief"))
		require.NoError(t, err)
		key := fmt.Sprintf("share-c%03d", i)
		r := e.post(e.dev, threadID, map[string]any{"message": "读一下", "key": key, "files": []string{f.ID}})
		require.Equal(t, http.StatusAccepted, r.status, string(r.body))
		got := e.waitUserTexts(threadID, 1)
		require.Len(t, got, 1)
		assert.True(t, strings.HasPrefix(got[0], "读一下"), got[0])
		assert.Contains(t, got[0], "<oryn-attachments>")
		assert.Contains(t, got[0], "~/library/threads/"+threadID+"/"+f.ID+"/brief.txt")

		r = e.post(e.dev, threadID, map[string]any{"message": "x", "key": key + "-att", "attachments": []string{"att_01JZ0000000000000000000001"}})
		assert.Equal(t, http.StatusBadRequest, r.status, string(r.body))
		assert.Equal(t, threads.CodeCoordinatorRestricted, r.code(t))
	}
}

// M52 S3.2：agent 起不来时消息排队，队列满 → 429 queue_full。
func TestPostThreadMessageQueueFull(t *testing.T) {
	e := newMessagesEnv(t)
	e.orbs.Hold(true) // 新 orb 停在 requested：命令只进队列
	r := e.do("POST", "/api/v1/threads", e.dev, map[string]any{"prompt": "first", "executor": map[string]any{"kind": "new_orb"}})
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	var env apigen.ThreadEnvelope
	r.json(t, &env)

	full := false
	for i := range 101 {
		r := e.post(e.dev, env.Thread.ID, map[string]any{"message": "m", "key": fmt.Sprintf("queue-%04d", i)})
		if r.status == http.StatusTooManyRequests {
			assert.Equal(t, "queue_full", r.code(t))
			full = true
			break
		}
		require.Equal(t, http.StatusAccepted, r.status, string(r.body))
	}
	assert.True(t, full, "队列始终没满")

	// 队列满时同一个 key 并发重发（iOS 扩展结果未知时会用同一个 key 重试）：两次都必须是 429，
	// 不能有一次在首个请求被拒之前就回 202（客户端会据此删掉唯一的暂存）。
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = e.post(e.dev, env.Thread.ID, map[string]any{"message": "m", "key": "queue-dup-0001"}).status
		}()
	}
	wg.Wait()
	assert.Equal(t, []int{http.StatusTooManyRequests, http.StatusTooManyRequests}, statuses)
}
