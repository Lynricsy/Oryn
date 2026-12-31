package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/pushproto"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/webpush/webpushtest"
)

type nopBroadcaster struct{}

func (nopBroadcaster) Notification(apigen.Notification) {}
func (nopBroadcaster) NotificationsRead(string, string) {}
func (nopBroadcaster) NotificationsResolved([]string, int64, apigen.WsServerNotificationsResolvedReason) {
}

type notifyEnv struct {
	t     *testing.T
	srv   *httptest.Server
	st    *store.Store
	token string
	devID string
}

func newNotifyEnv(t *testing.T) *notifyEnv { return newNotifyEnvWith(t, nil) }

func newNotifyEnvWith(t *testing.T, th notify.Threads) *notifyEnv {
	return newNotifyEnvGateway(t, th, notify.GatewayConfig{})
}

func newNotifyEnvGateway(t *testing.T, th notify.Threads, gw notify.GatewayConfig) *notifyEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.LoadOrCreate(dir)
	require.NoError(t, err)
	svc, err := notify.New(notify.Config{PublicURL: h2PublicURL, DataDir: dir, Box: box, Gateway: gw}, st, th, nopBroadcaster{})
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Notify = &api.NotifyDeps{Service: svc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(srv.Close)
	dev, tok, err := auth.CreateDevice(ctx, st, "t", "cli", "")
	require.NoError(t, err)
	return &notifyEnv{t: t, srv: srv, st: st, token: tok, devID: dev.ID}
}

func (e *notifyEnv) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, r)
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("User-Agent", "notify-test/1")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func errCode(b []byte) string {
	var e struct{ Code string }
	_ = json.Unmarshal(b, &e)
	return e.Code
}

func TestNotificationsAPI(t *testing.T) {
	e := newNotifyEnv(t)

	st, body := e.do("GET", "/api/v1/notifications", nil)
	require.Equal(t, 200, st, string(body))
	assert.JSONEq(t, `{"notifications":[],"unread":0}`, string(body))
	st, _ = e.do("GET", "/api/v1/notifications?limit=101", nil)
	assert.Equal(t, 400, st)
	st, _ = e.do("POST", "/api/v1/notifications/read", nil)
	assert.Equal(t, 204, st, "省略请求体 = 全部已读")
	st, _ = e.do("POST", "/api/v1/notifications/read", map[string]string{"threadId": "T-x"})
	assert.Equal(t, 204, st)
	st, body = e.do("POST", "/api/v1/notifications/read", map[string]string{"threadId": "T-x", "id": "ntf_x"})
	assert.Equal(t, 400, st, "id 与 threadId 都给")
	assert.Equal(t, "invalid_request", errCode(body))

	// 渠道：201、机密只写不读、错误码映射
	st, body = e.do("POST", "/api/v1/notification-channels", map[string]any{"kind": "webhook", "name": "w",
		"webhook": map[string]any{"url": "https://hooks.example.com/path/T0K3N-abcdef", "secret": "hmac-secret-value"}})
	require.Equal(t, 201, st, string(body))
	assert.NotContains(t, string(body), "hmac-secret-value")
	assert.NotContains(t, string(body), "T0K3N-abcdef")
	var ch apigen.NotificationChannel
	require.NoError(t, json.Unmarshal(body, &ch))
	assert.Equal(t, []apigen.NotificationKind{"done", "input", "error", "budget"}, ch.Events)
	assert.Equal(t, apigen.NotificationLocaleZhCN, ch.Locale)

	st, body = e.do("POST", "/api/v1/notification-channels", map[string]any{"kind": "webhook", "name": "w", "webhook": map[string]any{"url": "nope"}})
	assert.Equal(t, 400, st)
	assert.Equal(t, "invalid_channel", errCode(body))

	st, body = e.do("PATCH", "/api/v1/notification-channels/"+ch.ID, map[string]any{"name": "renamed", "events": []string{"error"}})
	require.Equal(t, 200, st, string(body))
	require.NoError(t, json.Unmarshal(body, &ch))
	assert.Equal(t, "renamed", ch.Name)
	assert.Equal(t, []apigen.NotificationKind{"error"}, ch.Events)

	st, body = e.do("GET", "/api/v1/notification-channels", nil)
	require.Equal(t, 200, st)
	assert.NotContains(t, string(body), "hmac-secret-value")

	st, body = e.do("POST", "/api/v1/notification-channels/"+ch.ID+"/telegram/link", nil)
	assert.Equal(t, 400, st)
	assert.Equal(t, "invalid_channel", errCode(body))

	st, _ = e.do("DELETE", "/api/v1/notification-channels/"+ch.ID, nil)
	assert.Equal(t, 204, st)
	st, body = e.do("DELETE", "/api/v1/notification-channels/"+ch.ID, nil)
	assert.Equal(t, 404, st)
	assert.Equal(t, "not_found", errCode(body))

	// 推送订阅：记下设备主体与 User-Agent
	st, body = e.do("GET", "/api/v1/push/vapid-key", nil)
	require.Equal(t, 200, st)
	var vk apigen.VapidKey
	require.NoError(t, json.Unmarshal(body, &vk))
	assert.Len(t, vk.PublicKey, 87)

	c, err := webpushtest.NewClient("https://push.example/sub/1")
	require.NoError(t, err)
	in := map[string]any{"endpoint": c.Sub.Endpoint, "keys": map[string]string{"p256dh": c.Sub.P256dh, "auth": c.Sub.Auth}}
	st, body = e.do("POST", "/api/v1/push/subscriptions", in)
	require.Equal(t, 201, st, string(body))
	var sub apigen.PushSubscription
	require.NoError(t, json.Unmarshal(body, &sub))
	assert.Equal(t, "notify-test/1", sub.UserAgent)
	row, err := e.st.Q.GetPushSubscriptionByEndpoint(context.Background(), c.Sub.Endpoint)
	require.NoError(t, err)
	require.NotNil(t, row.DeviceID)
	assert.Equal(t, e.devID, *row.DeviceID)
	assert.Nil(t, row.WebSessionHash)

	st, body = e.do("POST", "/api/v1/push/subscriptions", map[string]any{"endpoint": "http://push.example/x", "keys": in["keys"]})
	assert.Equal(t, 400, st)
	assert.Equal(t, "push_invalid", errCode(body))
	// 已删除的 kind fcm（M28 前的 App）：400 push_invalid
	st, body = e.do("POST", "/api/v1/push/subscriptions", map[string]any{"kind": "fcm", "token": "reg-token", "keys": in["keys"]})
	assert.Equal(t, 400, st)
	assert.Equal(t, "push_invalid", errCode(body))
	// 网关关闭：网关信息 404、登记 409，均为 gateway_disabled
	st, body = e.do("GET", "/api/v1/push/gateway", nil)
	assert.Equal(t, 404, st)
	assert.Equal(t, "gateway_disabled", errCode(body))
	st, body = e.do("POST", "/api/v1/push/subscriptions", map[string]any{"kind": "gateway", "gateway": "https://push.oryn.best",
		"grant": "AbCdEfGhIjKlMnOpQrSt_-", "keys": in["keys"]})
	assert.Equal(t, 409, st)
	assert.Equal(t, "gateway_disabled", errCode(body))

	st, body = e.do("GET", "/api/v1/push/subscriptions", nil)
	require.Equal(t, 200, st)
	assert.Contains(t, string(body), sub.ID)
	st, _ = e.do("DELETE", "/api/v1/push/subscriptions/"+sub.ID, nil)
	assert.Equal(t, 204, st)
}

// M28：启用网关时 GET push/gateway 给出 origin 与主机公钥；kind gateway 登记经网关 verify 后写入，订阅归属设备。
func TestPushGatewayAPI(t *testing.T) {
	var verified []pushproto.Signer
	var mu sync.Mutex
	var origin string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := pushproto.ReadBody(r)
		require.NoError(t, err)
		signer, err := pushproto.Verify(r, origin, body, time.Now())
		if err != nil || r.URL.Path != pushproto.PathVerify {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		verified = append(verified, signer)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(gw.Close)
	origin = gw.URL
	e := newNotifyEnvGateway(t, nil, notify.GatewayConfig{Origin: origin})

	st, body := e.do("GET", "/api/v1/push/gateway", nil)
	require.Equal(t, 200, st, string(body))
	var info apigen.PushGateway
	require.NoError(t, json.Unmarshal(body, &info))
	assert.Equal(t, 1, info.V)
	assert.Equal(t, origin, info.Origin)
	_, err := pushproto.ParseHostKey(info.HostKey)
	require.NoError(t, err)

	c, err := webpushtest.NewClient("gateway:")
	require.NoError(t, err)
	keys := map[string]string{"p256dh": c.Sub.P256dh, "auth": c.Sub.Auth}
	const grant = "AbCdEfGhIjKlMnOpQrSt_-"
	st, body = e.do("POST", "/api/v1/push/subscriptions", map[string]any{"kind": "gateway", "gateway": "https://push.oryn.best", "grant": grant, "keys": keys})
	assert.Equal(t, 409, st)
	assert.Equal(t, "gateway_changed", errCode(body))
	st, body = e.do("POST", "/api/v1/push/subscriptions", map[string]any{"kind": "gateway", "gateway": origin, "grant": grant, "keys": keys})
	require.Equal(t, 201, st, string(body))
	var sub apigen.PushSubscription
	require.NoError(t, json.Unmarshal(body, &sub))
	assert.Equal(t, apigen.PushSubscriptionKindGateway, sub.Kind)
	assert.Equal(t, origin+"/v1/grants/"+grant, sub.Endpoint)
	row, err := e.st.Q.GetPushSubscriptionByEndpoint(context.Background(), sub.Endpoint)
	require.NoError(t, err)
	require.NotNil(t, row.DeviceID)
	assert.Equal(t, e.devID, *row.DeviceID)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, verified, 1)
	assert.Equal(t, info.HostKey, verified[0].Key)
}

// App 补拉被 FCM 丢弃的推送：最近 50 条都已读时，较早仍待回答的 input 不能被挤出窗口。
// 不带 unread 的一页只有已读通知；unread=true 必须返回它，按 before 翻页也不能跳过它。
func TestListNotificationsUnreadOnly(t *testing.T) {
	e := newNotifyEnv(t)
	ctx := context.Background()
	for i := range 50 {
		_, err := e.st.Q.InsertNotification(ctx, db.InsertNotificationParams{
			ID: fmt.Sprintf("N-done-%02d", i), Kind: "done", Title: "t", CreatedAt: int64(1000 + i),
		})
		require.NoError(t, err)
	}
	_, err := e.st.Q.MarkAllNotificationsRead(ctx, 2000)
	require.NoError(t, err)
	_, err = e.st.Q.InsertNotification(ctx, db.InsertNotificationParams{
		ID: "N-input-old", Kind: "input", Title: "t", CreatedAt: 500,
	})
	require.NoError(t, err)

	list := func(q string) apigen.NotificationList {
		st, body := e.do("GET", "/api/v1/notifications?"+q, nil)
		require.Equal(t, 200, st, string(body))
		var l apigen.NotificationList
		require.NoError(t, json.Unmarshal(body, &l))
		return l
	}
	all := list("limit=50")
	require.Len(t, all.Notifications, 50)
	for _, n := range all.Notifications {
		assert.NotNil(t, n.ReadAt, "不带 unread 的第一页全是已读：%s", n.ID)
	}

	un := list("limit=50&unread=true")
	require.Len(t, un.Notifications, 1)
	assert.Equal(t, "N-input-old", un.Notifications[0].ID)
	assert.Equal(t, apigen.NotificationKindInput, un.Notifications[0].Kind)
	assert.Equal(t, 1, un.Unread)

	page := list("limit=1&unread=true&before=1000")
	require.Len(t, page.Notifications, 1, "按 before 翻页仍能拿到较早的未读")
	assert.Equal(t, "N-input-old", page.Notifications[0].ID)
	assert.Empty(t, list("limit=50&unread=true&before=500").Notifications)
}

// 预算通知没有线程、url 取 link；按 id 已读只影响这一条。
func TestNotificationsBudgetAndReadByID(t *testing.T) {
	e := newNotifyEnv(t)
	ctx := context.Background()
	link := "/stats/usage"
	for _, p := range []db.InsertNotificationParams{
		{ID: "ntf_budget", Kind: "budget", Title: "Daily budget exceeded", Link: &link, CreatedAt: 1000},
		{ID: "ntf_other", Kind: "error", Title: "x", Link: new("/settings/automations"), CreatedAt: 1001},
		{ID: "ntf_third", Kind: "budget", Title: "Monthly budget warning", Link: &link, CreatedAt: 1002},
	} {
		_, err := e.st.Q.InsertNotification(ctx, p)
		require.NoError(t, err)
	}
	list := func() apigen.NotificationList {
		st, body := e.do("GET", "/api/v1/notifications", nil)
		require.Equal(t, 200, st, string(body))
		var l apigen.NotificationList
		require.NoError(t, json.Unmarshal(body, &l))
		return l
	}
	l := list()
	assert.Equal(t, 3, l.Unread)
	byID := map[string]apigen.Notification{}
	for _, n := range l.Notifications {
		byID[n.ID] = n
	}
	b := byID["ntf_budget"]
	assert.Equal(t, apigen.NotificationKindBudget, b.Kind)
	assert.Nil(t, b.ThreadID)
	assert.Equal(t, "/stats/usage", b.URL)
	st, body := e.do("GET", "/api/v1/notifications", nil)
	require.Equal(t, 200, st)
	var raw struct {
		Notifications []map[string]any `json:"notifications"`
	}
	require.NoError(t, json.Unmarshal(body, &raw))
	for _, n := range raw.Notifications {
		assert.NotContains(t, n, "threadId", "系统通知省略 threadId")
	}

	// sec F8：字段给出但为空串 → 400，不能退化成「全部已读」
	for _, req := range []map[string]string{{"id": ""}, {"threadId": ""}, {"id": "", "threadId": ""}, {"id": "ntf_budget", "threadId": ""}} {
		st, body = e.do("POST", "/api/v1/notifications/read", req)
		assert.Equal(t, 400, st, "%v", req)
		assert.Equal(t, "invalid_request", errCode(body), "%v", req)
	}
	assert.Equal(t, 3, list().Unread, "空串请求不改未读")

	st, body = e.do("POST", "/api/v1/notifications/read", map[string]string{"id": "ntf_budget"})
	require.Equal(t, 204, st, string(body))
	l = list()
	assert.Equal(t, 2, l.Unread, "unread 减一")
	for _, n := range l.Notifications {
		if n.ID == "ntf_budget" {
			assert.NotNil(t, n.ReadAt)
		} else {
			assert.Nil(t, n.ReadAt, "按 id 已读只影响该行：%s", n.ID)
		}
	}
	st, _ = e.do("POST", "/api/v1/notifications/read", map[string]string{"id": "ntf_missing"})
	assert.Equal(t, 204, st, "不存在的 id 同样 204")
}

// answerThreads 是作答接口用到的线程服务替身：记录 UIResponse，err 非空时返回它。
type answerThreads struct {
	mu     sync.Mutex
	frames []string
	err    error
}

func (a *answerThreads) Get(context.Context, string) (apigen.Thread, error) {
	return apigen.Thread{}, nil
}

func (a *answerThreads) TelegramCommand(context.Context, string, string, json.RawMessage, func(json.RawMessage)) error {
	return nil
}

func (a *answerThreads) UIExpired(context.Context, string, string) bool { return false }

func (a *answerThreads) UIResponse(_ context.Context, _ string, frame json.RawMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.frames = append(a.frames, string(frame))
	return nil
}

func TestAnswerNotificationAPI(t *testing.T) {
	th := &answerThreads{}
	e := newNotifyEnvWith(t, th)
	ctx := context.Background()
	tid := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, Title: "t", TitleSource: "auto", State: "idle",
		SessionDir: "~/.oryn/threads/" + tid, CreatedAt: 1, UpdatedAt: 1}))
	insert := func(kind, reqID, frame string) string {
		id := ids.New("ntf")
		p := db.InsertNotificationParams{ID: id, ThreadID: &tid, Kind: kind, Title: "t", CreatedAt: 1}
		if frame != "" {
			p.RequestID, p.Request = &reqID, &frame
		}
		_, err := e.st.Q.InsertNotification(ctx, p)
		require.NoError(t, err)
		return id
	}
	sel := `{"type":"extension_ui_request","id":"r1","method":"select","title":"Allow tool: bash\nCommand: ls","options":["Approve","Deny"]}`
	n := insert("input", "r1", sel)
	answer := func(id string, body any) (int, string, []byte) {
		st, b := e.do("POST", "/api/v1/notifications/"+id+"/answer", body)
		return st, errCode(b), b
	}

	st, _, b := answer(n, map[string]int{"option": 1})
	require.Equal(t, 200, st, string(b))
	assert.JSONEq(t, `{"threadId":"`+tid+`"}`, string(b))
	require.Equal(t, []string{`{"type":"extension_ui_response","id":"r1","value":"Deny"}`}, th.frames)

	st, code, _ := answer(n, map[string]any{})
	assert.Equal(t, 400, st, "缺 option 不能当成选第一个")
	assert.Equal(t, "invalid_request", code)
	st, code, _ = answer(n, map[string]any{"option": 0, "text": "Approve"})
	assert.Equal(t, 400, st, "选项和文字只能给一个")
	assert.Equal(t, "invalid_request", code)
	st, code, _ = answer(n, map[string]any{"text": "Approve"})
	assert.Equal(t, 422, st, "审批不收文字")
	assert.Equal(t, "not_answerable", code)
	st, code, _ = answer(n, map[string]int{"option": 2})
	assert.Equal(t, 400, st)
	assert.Equal(t, "invalid_option", code)

	th.mu.Lock()
	th.err = threads.ErrUIResolved
	th.mu.Unlock()
	st, code, _ = answer(n, map[string]int{"option": 0})
	assert.Equal(t, 409, st)
	assert.Equal(t, "input_resolved", code)
	th.mu.Lock()
	th.err = nil
	th.mu.Unlock()

	_, err := e.st.Q.ResolveNotificationRequest(ctx, db.ResolveNotificationRequestParams{Now: 2, ThreadID: tid, RequestID: "r1"})
	require.NoError(t, err)
	st, code, _ = answer(n, map[string]int{"option": 0})
	assert.Equal(t, 409, st)
	assert.Equal(t, "input_resolved", code)

	for _, id := range []string{
		insert("done", "", ""),
		insert("input", "r2", `{"type":"extension_ui_request","id":"r2","method":"input","title":"名字？"}`),
		insert("input", "r3", `{"type":"plan_proposal","title":"计划"}`),
		insert("input", "r4", `{"type":"extension_ui_request","id":"r4","method":"select","title":"需要你操作桌面（登录）：登录 GitHub","options":["完成","跳过"]}`),
	} {
		st, code, _ = answer(id, map[string]int{"option": 0})
		assert.Equal(t, 422, st)
		assert.Equal(t, "not_answerable", code)
	}
	st, code, _ = answer(ids.New("ntf"), map[string]int{"option": 0})
	assert.Equal(t, 404, st)
	assert.Equal(t, "not_found", code)
	assert.Len(t, th.frames, 1)

	st, _, b = answer(insert("input", "r5", `{"type":"extension_ui_request","id":"r5","method":"input","title":"名字？"}`), map[string]any{"text": "酒狐"})
	require.Equal(t, 200, st, string(b))
	assert.Equal(t, `{"type":"extension_ui_response","id":"r5","value":"酒狐"}`, th.frames[1])
}
