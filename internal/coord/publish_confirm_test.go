package coord

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/portalhost"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// publishAPI 把 publishArtifact 接到真实的 artifact 服务（与 internal/api 的 PublishArtifact 同样的映射），并计数。
type publishAPI struct {
	arts  *artifacts.Service
	calls atomic.Int32
}

func (f *publishAPI) Do(ctx context.Context, _, _, target, _ string, body []byte, _ int) (int, http.Header, []byte, int) {
	f.calls.Add(1)
	var req apigen.ArtifactPublishRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return 400, nil, []byte(err.Error()), 0
	}
	id := strings.Split(target, "/")[4]
	p, err := f.arts.Publish(ctx, id, artifacts.PublishParams{Access: string(req.Access), Version: req.Version, Follow: req.Follow, Revision: req.Revision})
	status, v := 200, any(nil)
	if oe, ok := artifacts.AsOpError(err); ok {
		status, v = oe.Status(), map[string]string{"code": oe.Code, "message": oe.Message}
	} else if err != nil {
		status, v = 500, err.Error()
	} else {
		v = p.API()
	}
	out, _ := json.Marshal(v)
	return status, http.Header{"Content-Type": {"application/json"}}, out, len(out)
}

type publishRig struct {
	*confirmEnv
	arts *artifacts.Service
	api  *publishAPI
	conv apigen.Thread
	id   string
}

func newPublishRig(t *testing.T) *publishRig {
	ce := newConfirmEnv(t)
	r := &publishRig{confirmEnv: ce, arts: ce.withArtifacts(), conv: ce.assistant()}
	base, err := portalhost.NewBase("http://localhost:7600", "")
	require.NoError(t, err)
	r.arts.ConfigurePublishing(artifacts.PublishConfig{Base: base, GrantKey: artifacts.DeriveGrantKey([]byte("k"))})
	r.api = &publishAPI{arts: r.arts}
	r.c.SetAPI(r.api)
	a, err := r.arts.Create(r.ctx, artifacts.CreateParams{Title: "页", Files: []artifacts.FileChange{r.page("v1")}})
	require.NoError(t, err)
	r.id = a.ID
	return r
}

func (r *publishRig) page(s string) artifacts.FileChange {
	return artifacts.FileChange{Path: "index.html", Data: strings.NewReader("<h1>" + s + "</h1>")}
}

// save 存一个新版本。
func (r *publishRig) save(base int) {
	r.t.Helper()
	_, err := r.arts.Write(r.ctx, artifacts.WriteParams{ID: r.id, BaseVersion: base, Files: []artifacts.FileChange{r.page("v")}})
	require.NoError(r.t, err)
}

// ask 让助手请求发布，返回确认 id 与卡面上 publish 一项。
func (r *publishRig) ask(body map[string]any) (string, confirmFact) {
	r.t.Helper()
	res := r.call(r.conv, ToolOryn, orynArgs(opPublishArtifact, map[string]any{"id": r.id, "body": body}), true)
	require.False(r.t, res.IsError, res.Text)
	id := res.Details.(map[string]any)["confirmationId"].(string)
	row, err := r.st.Q.GetAssistantConfirmation(r.ctx, id)
	require.NoError(r.t, err)
	var p confirmParams
	require.NoError(r.t, json.Unmarshal([]byte(row.Params), &p))
	require.Equal(r.t, "publish", p.Card.Facts[0].Key)
	assert.True(r.t, strings.HasPrefix(row.Summary, p.Card.Facts[0].Value), "正文也写明：%s", row.Summary)
	return id, p.Card.Facts[0]
}

func (r *publishRig) approve(th *threads.Service, id string) string {
	r.t.Helper()
	require.NoError(r.t, th.UIResponse(r.ctx, r.conv.ID, answer(id, true)))
	return r.result()
}

// published 断言公开的是 version、跟随设置是 follow。
func (r *publishRig) published(version int, follow bool) {
	r.t.Helper()
	assert.Eventually(r.t, func() bool {
		p, err := r.arts.Publication(r.ctx, r.id)
		return err == nil && p != nil && p.Version == version && p.Follow == follow
	}, 5*time.Second, 10*time.Millisecond, "应公开第 %d 版、跟随 %v", version, follow)
}

// 卡面写的就是执行的：卡打开后又存了新版，不跟随的只公开卡上那一版，跟随的按卡上写的带上之后的新版。
func TestPublishCardMatchesExecution(t *testing.T) {
	for name, tc := range map[string]struct {
		body    map[string]any
		code    string
		nums    map[string]int
		version int
		follow  bool
	}{
		"指定最新版":   {map[string]any{"access": "public", "version": 2}, "fixed", map[string]int{"version": 2, "head": 2}, 2, false},
		"指定旧版":    {map[string]any{"access": "public", "version": 1}, "fixed", map[string]int{"version": 1, "head": 2}, 1, false},
		"没写版本不跟随": {map[string]any{"access": "public", "follow": false}, "fixed", map[string]int{"version": 2, "head": 2}, 2, false},
		"没写版本":    {map[string]any{"access": "code"}, "follow", map[string]int{"version": 2, "head": 2}, 3, true},
		"指定版本且跟随": {map[string]any{"access": "public", "version": 2, "follow": true}, "follow", map[string]int{"version": 2, "head": 2}, 3, true},
		"旧版且跟随":   {map[string]any{"access": "public", "version": 1, "follow": true}, "follow_behind", map[string]int{"version": 1, "head": 2}, 3, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPublishRig(t)
			r.save(1)
			id, f := r.ask(tc.body)
			assert.Equal(t, tc.code, f.Code)
			assert.Equal(t, tc.nums, f.Nums)
			assert.Zero(t, r.api.calls.Load(), "批准之前什么都不发布")
			r.save(2)
			assert.Contains(t, r.approve(r.th, id), "approved and done.")
			r.published(tc.version, tc.follow)
		})
	}
}

// 已在跟随的发布改成固定，卡面要写明会关闭自动更新；跟随自己推进到新版不算设置变了，卡仍有效。
func TestPublishCardStopsFollow(t *testing.T) {
	r := newPublishRig(t)
	_, err := r.arts.Publish(r.ctx, r.id, artifacts.PublishParams{Access: artifacts.AccessPublic})
	require.NoError(t, err)
	id, f := r.ask(map[string]any{"access": "public", "version": 1})
	assert.Equal(t, "fixed_stop", f.Code)
	r.save(1)
	r.published(2, true)
	assert.Contains(t, r.approve(r.th, id), "approved and done.")
	r.published(1, false)
}

// 卡打开期间发布设置改过：旧卡批准后什么都不改，并让助手重新出卡。
func TestPublishCardStaleSettings(t *testing.T) {
	pub := func(r *publishRig, p artifacts.PublishParams) {
		_, err := r.arts.Publish(r.ctx, r.id, p)
		require.NoError(t, err)
	}
	for name, tc := range map[string]struct{ before, during func(*publishRig) }{
		"另一台设备先发布了": {func(*publishRig) {}, func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessPrivate}) }},
		"改了访问方式": {func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessPrivate}) },
			func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode}) }},
		"关了跟随": {func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode}) },
			func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode, Follow: new(false)}) }},
		"固定的换了版本": {func(r *publishRig) {
			r.save(1)
			pub(r, artifacts.PublishParams{Access: artifacts.AccessCode, Version: new(1)})
		},
			func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode, Version: new(2)}) }},
		"换了访问码": {func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode}) },
			func(r *publishRig) { _, err := r.arts.RotateCode(r.ctx, r.id); require.NoError(t, err) }},
		"取消了发布": {func(r *publishRig) { pub(r, artifacts.PublishParams{Access: artifacts.AccessCode}) },
			func(r *publishRig) { require.NoError(t, r.arts.Unpublish(r.ctx, r.id)) }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPublishRig(t)
			tc.before(r)
			id, _ := r.ask(map[string]any{"access": "public"})
			tc.during(r)
			want, err := r.arts.Publication(r.ctx, r.id)
			require.NoError(t, err)
			res := r.approve(r.th, id)
			assert.Contains(t, res, "approved but failed: "+artifacts.CodePublicationChanged)
			assert.Contains(t, res, "Call publishArtifact again")
			assert.Equal(t, confirmFailed, r.state(id))
			got, err := r.arts.Publication(r.ctx, r.id)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// 助手改了参数重新请求：旧卡撤下、点了也不执行，只有新卡有效。
func TestPublishCardSuperseded(t *testing.T) {
	r := newPublishRig(t)
	old, _ := r.ask(map[string]any{"access": "public"})
	cur, _ := r.ask(map[string]any{"access": "public", "version": 1})
	assert.Equal(t, confirmExpired, r.state(old))
	require.Len(t, pending(t, r.th, r.conv.ID), 1, "只剩新卡")
	assert.Error(t, r.th.UIResponse(r.ctx, r.conv.ID, answer(old, true)))
	assert.Zero(t, r.api.calls.Load())
	assert.Contains(t, r.approve(r.th, cur), "approved and done.")
	r.published(1, false)
}

// 控制面重启后再确认，执行的仍是卡上那一份；重复点只执行一次。
func TestPublishCardAfterRestart(t *testing.T) {
	r := newPublishRig(t)
	id, _ := r.ask(map[string]any{"access": "public", "follow": false})
	r.save(1)
	th2, c2 := r.restart()
	require.Eventually(t, func() bool { return len(pending(t, th2, r.conv.ID)) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, r.approve(th2, id), "approved and done.")
	assert.Error(t, th2.UIResponse(r.ctx, r.conv.ID, answer(id, true)))
	c2.UIAnswered(r.ctx, r.conv.ID, id, answer(id, true))
	assert.EqualValues(t, 1, r.api.calls.Load())
	r.published(1, false)
}

// 升级前挂出的卡没有绑定：批准后不发布，要重新出卡。
func TestPublishCardFromBeforeUpgrade(t *testing.T) {
	r := newPublishRig(t)
	id, _ := r.ask(map[string]any{"access": "public"})
	row, err := r.st.Q.GetAssistantConfirmation(r.ctx, id)
	require.NoError(t, err)
	var p confirmParams
	require.NoError(t, json.Unmarshal([]byte(row.Params), &p))
	p.Args = json.RawMessage(jsonText(apiConfirmArgs{Op: opPublishArtifact, Args: json.RawMessage(`{"id":"` + r.id + `","body":{"access":"public","version":1}}`)}))
	_, err = r.st.DB.ExecContext(r.ctx, "UPDATE assistant_confirmations SET params = ? WHERE id = ?", jsonText(p), id)
	require.NoError(t, err)
	assert.Contains(t, r.approve(r.th, id), "approved but failed: "+artifacts.CodePublicationChanged)
	assert.Zero(t, r.api.calls.Load())
	got, err := r.arts.Publication(r.ctx, r.id)
	require.NoError(t, err)
	assert.Nil(t, got)
}

// restart 模拟控制面重启：同一个库上新起线程服务与协调服务，恢复待答卡。
func (r *publishRig) restart() (*threads.Service, *Service) {
	th := threads.New(threads.Config{DataDir: filepath.Join(r.t.TempDir(), "data")}, r.st, r.orbs)
	r.t.Cleanup(th.Close)
	c := New(Config{Now: r.clk.Now}, r.st, th, nil, hostStub{}, r.sched)
	c.SetArtifacts(r.arts)
	c.SetAPI(r.api)
	c.sentConfirm = func(_, text string) { r.results <- text }
	th.SetCoordinator(c)
	c.restoreConfirmations(r.ctx)
	return th, c
}
